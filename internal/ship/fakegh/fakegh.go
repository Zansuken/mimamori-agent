// Package fakegh stands for `gh` in the tests: it keeps one branch's pull request in a file. Only tests import it.
package fakegh

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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
	// Asked are the arguments of every run that reads issues.
	Asked [][]string
	// Calls are the arguments of every run that changes something.
	Calls [][]string
	// Comments are the pull request's: on the code, or a review's when Review is set. gh's user is "me".
	Comments []Comment
}

// Comment is one of them, published At (RFC 3339).
type Comment struct {
	Author, At, Body string
	Review           bool
}

// comments answers the query that counts them.
func comments(s State) int {
	threads, reviews := []any{}, []any{}
	for _, c := range s.Comments {
		author := map[string]any{"login": c.Author}
		if c.Review {
			reviews = append(reviews, map[string]any{"submittedAt": c.At, "bodyText": c.Body, "author": author})
			continue
		}
		threads = append(threads, map[string]any{"comments": map[string]any{"nodes": []any{map[string]any{"publishedAt": c.At, "author": author}}}})
	}
	out, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "me"}, "repository": map[string]any{
		"pullRequest": map[string]any{"reviewThreads": map[string]any{"nodes": threads}, "reviews": map[string]any{"nodes": reviews}}}}})
	fmt.Println(string(out))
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

// graphql answers the two calls mima makes: reading what a merge needs, and adding to the merge queue.
func graphql(dir string, s State, args []string, say func(int, string) int) int {
	fields := map[string]string{}
	for i := 2; i+1 < len(args); i++ {
		if args[i] == "-f" || args[i] == "-F" {
			name, value, _ := strings.Cut(args[i+1], "=")
			fields[name] = value
		}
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
	if strings.Contains(fields["query"], "reviewThreads") {
		return comments(s)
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
