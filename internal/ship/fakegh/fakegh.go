// Package fakegh stands for `gh` in the tests: it keeps one branch's pull request in a file. Only tests import it.
package fakegh

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// State is what it knows, and how it behaves: Mode is "", signed-out, base-missing, refused or rate-limited. MergeMode is how a merge
// goes: "" merges, "refused" is GitHub saying no ("refused-long": at more than a thousand characters), "auto" turns auto-merge on instead (a queue turned on meanwhile),
// "silent" says nothing and leaves it open.
type State struct {
	Mode                     string
	Number                   int
	Title, Body, Base, Head  string
	State, Mergeable, Checks string
	// Parent is the owner/name every repository is a fork of. Repo and Label are where `pr create` was told to open it,
	// and for which branch.
	Parent, Repo, Label string
	// What a merge reads. Allowed are the repository's methods (nil: all three), Last the viewer's last used.
	MergeMode, Last                 string
	Allowed                         []string
	Draft, Queue, Queued, AutoMerge bool
	// Issues are the repository's, the newest first, pull requests among them. IssuesMode is "", off or no-access.
	Issues     []Issue
	IssuesMode string
	// Open are the repository's open pull requests, and OpenTotal how many it says there are, 0 for as many. Renamed is
	// the owner/name it has now. Slow is how many milliseconds an answer about them takes.
	Open      []Open
	OpenTotal int
	Renamed   string
	Slow      int
	// Raw is what every run writes before it fails, whatever it was asked.
	Raw *Raw
	// Asked are the arguments of every run that reads issues, or open pull requests.
	Asked [][]string
	// Calls are the arguments of every run that changes something.
	Calls [][]string
	// Comments are the pull request's: on the code, or a review's when Review is set. gh's user is "me".
	Comments []Comment
}

// Raw is what goes to each of its two outputs.
type Raw struct{ Out, Err string }

// Comment is one of them, written At (RFC 3339). Edited is when it was changed since, and Sent when the review it was
// drafted in was published. A review without At is pending.
type Comment struct {
	Author, At, Body string
	Review           bool
	Edited, Sent     string
}

// rest answers the lists mima counts comments from, as gh writes them through mima's --jq: one line each, by pages.
// Every comment on the code belongs to a review of its own, as a reply does.
func rest(s State, args []string, say func(int, string) int) int {
	if len(args) != 6 || args[1] != "--hostname" || args[2] != "github.com" || args[4] != "--jq" {
		return say(1, "unexpected: "+strings.Join(args, " "))
	}
	if args[3] == "user" {
		fmt.Println("me")
		return 0
	}
	asked, err := url.Parse(args[3])
	if err != nil {
		return say(1, "unexpected: "+args[3])
	}
	query := asked.Query()
	type row struct {
		at   time.Time
		line string
	}
	var rows []row
	for i, c := range s.Comments {
		written, _ := time.Parse(time.RFC3339, c.At)
		switch asked.Path {
		case fmt.Sprintf("repos/acme/api/pulls/%d/reviews", s.Number):
			sent := cmp.Or(c.Sent, c.At)
			line := fmt.Sprintf("%d\t%s\t%s\t%t", i+1, sent, c.Author, c.Review && strings.TrimSpace(c.Body) != "")
			rows = append(rows, row{written, line})
		case fmt.Sprintf("repos/acme/api/pulls/%d/comments", s.Number):
			since, _ := time.Parse(time.RFC3339, query.Get("since"))
			updated, _ := time.Parse(time.RFC3339, cmp.Or(c.Edited, c.Sent, c.At))
			if !c.Review && !updated.Before(since) {
				rows = append(rows, row{written, fmt.Sprintf("%s\t%d\t%s", c.At, i+1, c.Author)})
			}
		default:
			return say(1, "gh: Not Found (HTTP 404)")
		}
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		if query.Get("direction") == "desc" {
			a, b = b, a
		}
		return a.at.Compare(b.at)
	})
	per, _ := strconv.Atoi(query.Get("per_page"))
	page, _ := strconv.Atoi(query.Get("page"))
	from := min((page-1)*per, len(rows))
	for _, one := range rows[from:min(from+per, len(rows))] {
		fmt.Println(one.line)
	}
	return 0
}

// Issue is one of them. URL is made from the repository it is asked of, unless set.
type Issue struct {
	Number      int
	Title, Body string
	// State is OPEN or CLOSED.
	State, Created, URL string
	Labels              []string
	Pull                bool
}

// asJSON is the issue as `gh --json` writes it, with every field it can be asked.
func (i Issue) asJSON(repo string) map[string]any {
	url := i.URL
	if url == "" {
		kind := "issues"
		if i.Pull {
			kind = "pull"
		}
		url = fmt.Sprintf("https://%s/%s/%d", repo, kind, i.Number)
	}
	labels := []map[string]any{}
	for _, name := range i.Labels {
		labels = append(labels, map[string]any{"id": "LA_1", "name": name, "description": "", "color": "d73a4a"})
	}
	return map[string]any{"number": i.Number, "title": i.Title, "body": i.Body, "state": i.State, "createdAt": i.Created,
		"url": url, "labels": labels}
}

func only(all map[string]any, args []string) map[string]any {
	for _, arg := range args {
		if fields, ok := strings.CutPrefix(arg, "--json="); ok {
			out := map[string]any{}
			for _, field := range strings.Split(fields, ",") {
				out[field] = all[field]
			}
			return out
		}
	}
	return nil
}

func flag(args []string, name string) string {
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--"+name+"="); ok {
			return value
		}
	}
	return ""
}

var quoted = regexp.MustCompile(`"([^"]*)"`)

// issues answers `gh issue list` and `gh issue view`, with the real one's words when it can't.
func issues(dir string, s State, args []string, say func(int, string) int) int {
	s.Asked = append(s.Asked, args)
	Write(dir, s)
	repo := flag(args, "repo")
	_, name, _ := strings.Cut(repo, "/")
	switch s.IssuesMode {
	case "off":
		return say(1, "the '"+name+"' repository has disabled issues")
	case "no-access":
		return say(1, "GraphQL: Could not resolve to a Repository with the name '"+name+"'. (repository)")
	}
	if args[1] == "view" {
		for _, issue := range s.Issues {
			// As the real one: a pull request's number is answered too.
			if fmt.Sprint(issue.Number) == args[2] {
				out, _ := json.Marshal(only(issue.asJSON(repo), args))
				fmt.Println(string(out))
				return 0
			}
		}
		return say(1, "GraphQL: Could not resolve to an issue or pull request with the number of "+args[2]+". (repository.issue)")
	}
	found := []map[string]any{}
	limit, _ := strconv.Atoi(flag(args, "limit"))
	words := quoted.FindAllStringSubmatch(flag(args, "search"), -1)
next:
	for _, issue := range s.Issues {
		if issue.Pull || issue.State != "OPEN" || len(found) == limit {
			continue
		}
		for _, word := range words {
			if !strings.Contains(strings.ToLower(issue.Title+" "+issue.Body), strings.ToLower(word[1])) {
				continue next
			}
		}
		found = append(found, only(issue.asJSON(repo), args))
	}
	out, _ := json.Marshal(found)
	fmt.Println(string(out))
	return 0
}

func file(dir string) string { return filepath.Join(dir, "gh.json") }

// Read is its state, empty before the first Write.
func Read(dir string) State {
	var s State
	raw, _ := os.ReadFile(file(dir))
	_ = json.Unmarshal(raw, &s)
	return s
}

// Write sets its state.
func Write(dir string, s State) {
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(file(dir), raw, 0o600); err != nil {
		panic(err)
	}
}

// Open is an open pull request, as GitHub's GraphQL says it. Asked: gh's user is asked for a review.
type Open struct {
	Number                   int
	Title, URL, State        string
	Author, Created, Updated string
	Draft, Asked             bool
	// Decision is GitHub's, Opinions each writer's last one, Checks the rollup's state, "" for none.
	Decision, Checks string
	Opinions         []string
}

func (o Open) asJSON(repo string) map[string]any {
	var author, rollup, decision any
	if o.Author != "" {
		author = map[string]any{"login": o.Author}
	}
	if o.Checks != "" {
		rollup = map[string]any{"state": o.Checks}
	}
	if o.Decision != "" {
		decision = o.Decision
	}
	opinions := []map[string]any{}
	for _, state := range o.Opinions {
		opinions = append(opinions, map[string]any{"state": state})
	}
	return map[string]any{"number": o.Number, "title": o.Title, "state": cmp.Or(o.State, "OPEN"), "isDraft": o.Draft,
		"url": cmp.Or(o.URL, fmt.Sprintf("https://%s/pull/%d", repo, o.Number)), "author": author, "reviewDecision": decision,
		"createdAt": cmp.Or(o.Created, "2026-12-23T14:05:12Z"), "updatedAt": cmp.Or(o.Updated, "2026-12-30T09:00:00Z"),
		"latestOpinionatedReviews": map[string]any{"nodes": opinions},
		"commits":                  map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}}}
}

// openPulls answers the question about a repository's open pull requests. As GitHub does, it follows a renamed
// repository, and its search doesn't.
func openPulls(dir string, s State, args []string, fields map[string]string, say func(int, string) int) int {
	if s.Slow > 0 {
		// Several may run at once, so none writes the state. One that was stopped never says it was done.
		mark := func(what string) {
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s-%d", what, os.Getpid())), nil, 0o600)
		}
		mark("began")
		time.Sleep(time.Duration(s.Slow) * time.Millisecond)
		mark("done")
	} else {
		s.Asked = append(s.Asked, args)
		Write(dir, s)
	}
	asked := fields["owner"] + "/" + fields["name"]
	if s.IssuesMode == "no-access" {
		fmt.Println(`{"data":{"repository":null}}`)
		return say(1, "gh: Could not resolve to a Repository with the name '"+asked+"'.")
	}
	name := cmp.Or(s.Renamed, asked)
	most, _ := strconv.Atoi(fields["most"])
	latest, mine := []any{}, []any{}
	for _, one := range s.Open {
		if len(latest) < most && one.State == "" {
			latest = append(latest, one.asJSON("github.com/"+name))
		}
		if len(mine) < most && one.Asked && strings.HasPrefix(fields["asked"], "repo:"+name+" ") {
			mine = append(mine, one.asJSON("github.com/"+name))
		}
	}
	out, _ := json.Marshal(map[string]any{"data": map[string]any{
		"repository": map[string]any{"url": "https://github.com/" + name,
			"pullRequests": map[string]any{"totalCount": cmp.Or(s.OpenTotal, len(s.Open)), "nodes": latest}},
		"search": map[string]any{"nodes": mine}}})
	fmt.Println(string(out))
	return 0
}

// graphql answers the calls mima makes: the open pull requests, what a merge needs, and adding to the merge queue.
func graphql(dir string, s State, args []string, say func(int, string) int) int {
	fields := map[string]string{}
	for i := 2; i+1 < len(args); i++ {
		if args[i] == "-f" || args[i] == "-F" {
			name, value, _ := strings.Cut(args[i+1], "=")
			fields[name] = value
		}
	}
	if fields["asked"] != "" {
		return openPulls(dir, s, args, fields, say)
	}
	if strings.HasPrefix(fields["query"], "mutation") {
		s.Calls = append(s.Calls, args)
		if fields["head"] != s.Head || s.MergeMode == "refused" {
			Write(dir, s)
			return say(1, "gh: Pull request is not in a mergeable state: 2 of 2 required status checks are expected.")
		}
		s.Queued = s.MergeMode != "silent"
		Write(dir, s)
		fmt.Println(`{"data":{"enqueuePullRequest":{"clientMutationId":null}}}`)
		return 0
	}
	if fields["owner"] != "acme" || fields["name"] != "api" || fields["number"] != fmt.Sprint(s.Number) {
		return say(1, "GraphQL: Could not resolve to a PullRequest")
	}
	allowed := s.Allowed
	if allowed == nil {
		allowed = []string{"merge", "squash", "rebase"}
	}
	var auto any
	if s.AutoMerge {
		auto = map[string]any{"enabledAt": "2026-12-23T10:00:00Z"}
	}
	out, _ := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{
		"mergeCommitAllowed": slices.Contains(allowed, "merge"), "squashMergeAllowed": slices.Contains(allowed, "squash"),
		"rebaseMergeAllowed": slices.Contains(allowed, "rebase"), "viewerDefaultMergeMethod": strings.ToUpper(s.Last),
		"pullRequest": map[string]any{"id": "PR_1", "state": s.State, "isDraft": s.Draft, "mergeable": s.Mergeable,
			"baseRefName": s.Base, "headRefOid": s.Head, "isInMergeQueue": s.Queued, "isMergeQueueEnabled": s.Queue,
			"autoMergeRequest": auto}}}})
	fmt.Println(string(out))
	return 0
}

// Play runs `gh` with the process's arguments and returns its exit code.
func Play(dir string) int {
	s := Read(dir)
	args := os.Args[1:]
	say := func(code int, text string) int {
		_, _ = fmt.Fprintln(os.Stderr, text)
		return code
	}
	if s.Raw != nil {
		fmt.Println(s.Raw.Out)
		return say(1, s.Raw.Err)
	}
	if s.Mode == "signed-out" {
		return say(4, "To get started with GitHub CLI, please run:  gh auth login")
	}
	if s.Mode == "rate-limited" {
		return say(1, "GraphQL: API rate limit exceeded for user ID 1.")
	}
	if len(args) > 1 && args[0] == "issue" && (args[1] == "list" || args[1] == "view") {
		return issues(dir, s, args, say)
	}
	if len(args) > 2 && args[0] == "repo" && args[1] == "view" {
		out := `{"parent":null}`
		if owner, name, found := strings.Cut(s.Parent, "/"); found {
			out = fmt.Sprintf(`{"parent":{"id":"R_1","name":%q,"owner":{"id":"O_1","login":%q}}}`, name, owner)
		}
		fmt.Println(out)
		return 0
	}
	if len(args) > 1 && args[0] == "api" && args[1] == "graphql" {
		return graphql(dir, s, args, say)
	}
	if len(args) > 1 && args[0] == "api" {
		return rest(s, args, say)
	}
	if len(args) < 2 || args[0] != "pr" || os.Getenv("GH_PROMPT_DISABLED") == "" {
		return say(1, "unexpected: "+strings.Join(args, " "))
	}
	switch args[1] {
	case "view":
		// As the real one: a fork's branch is found by its owner's name only.
		if s.Number == 0 || s.Label != "" && s.Label != args[2] && args[2] != fmt.Sprint(s.Number) {
			return say(1, `no pull requests found for branch "`+args[2]+`"`)
		}
		checks := json.RawMessage(s.Checks)
		if s.Checks == "" {
			checks = json.RawMessage("[]")
		}
		out, _ := json.Marshal(map[string]any{"number": s.Number, "title": s.Title, "url": fmt.Sprintf("https://github.com/acme/api/pull/%d", s.Number),
			"state": s.State, "mergeable": s.Mergeable, "baseRefName": s.Base, "headRefOid": s.Head, "statusCheckRollup": checks})
		fmt.Println(string(out))
		return 0
	case "merge":
		s.Calls = append(s.Calls, args)
		if slices.Contains(args, "--disable-auto") {
			s.AutoMerge = false
			Write(dir, s)
			return 0
		}
		// As the real one, which sends the commit as expectedHeadOid.
		if !slices.Contains(args, "--match-head-commit="+s.Head) {
			Write(dir, s)
			return say(1, "GraphQL: Head branch was modified. Review and try the merge again. (mergePullRequest)")
		}
		switch s.MergeMode {
		case "refused":
			Write(dir, s)
			return say(1, "X Pull request acme/api#1 is not mergeable: the base branch policy prohibits the merge.\nTo use administrator privileges to immediately merge the pull request, add the `--admin` flag.")
		case "refused-long":
			// A ruleset says why first, then lists what it wants, at length.
			Write(dir, s)
			return say(1, "GraphQL: Repository rule violations found.\n"+strings.Repeat("Required status check \"build\" is expected.\n", 60))
		case "auto":
			s.AutoMerge = true
		case "silent":
		default:
			s.State = "MERGED"
		}
		Write(dir, s)
		return 0
	case "create":
		switch s.Mode {
		case "base-missing":
			return say(1, "pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, No commits between dev and mimamori/1, Base ref must be a branch (createPullRequest)")
		case "refused":
			return say(1, "pull request create failed: GraphQL: No commits between dev and mimamori/1 (createPullRequest)")
		}
		body, _ := io.ReadAll(os.Stdin)
		next := State{Number: s.Number + 1, Body: string(body), State: "OPEN", Mergeable: "MERGEABLE", Parent: s.Parent}
		for _, arg := range args[2:] {
			if value, ok := strings.CutPrefix(arg, "--title="); ok {
				next.Title = value
			}
			if value, ok := strings.CutPrefix(arg, "--base="); ok {
				next.Base = value
			}
			if value, ok := strings.CutPrefix(arg, "--head="); ok {
				next.Label = value
			}
			if value, ok := strings.CutPrefix(arg, "--repo="); ok {
				next.Repo = value
			}
		}
		head, _ := exec.Command("git", "rev-parse", "HEAD").Output()
		next.Head = strings.TrimSpace(string(head))
		Write(dir, next)
		return 0
	}
	return say(1, "unexpected: "+args[1])
}
