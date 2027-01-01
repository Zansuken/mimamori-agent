package ship

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The open pull requests of a linked repository, read with the member's own gh and passed to the page that asked
// (MIM-168, decision 0138). Nothing of them is kept or logged. The shapes, words and limits are packages/protocol's
// pulls.ts.

// The most of each, in UTF-16 units as the server counts them.
const (
	MaxOpenPulls     = 30
	maxOpenPullTitle = 256
	maxOpenPullURL   = 400
)

// TooSlow is why a project that took too long has no list.
const TooSlow = "too-slow"

// OpenPull is one of them: never its text, its branch or its files.
type OpenPull struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	// Author is nil when GitHub names nobody.
	Author    *string `json:"author"`
	Draft     bool    `json:"draft"`
	OpenedAt  string  `json:"openedAt"`
	ChangedAt string  `json:"changedAt"`
	Checks    string  `json:"checks"`
	Review    string  `json:"review"`
	// Asked says that the review of whoever is signed in to gh is asked for, directly or through a team; nil when GitHub
	// didn't say.
	Asked *bool `json:"asked"`
}

// openPullsQuery reads the latest ones, and those GitHub finds for review-requested:@me: no reviewer is named, and no
// question says who @me is.
const openPullsQuery = `query($owner:String!,$name:String!,$asked:String!,$most:Int!){` +
	`repository(owner:$owner,name:$name){url pullRequests(states:OPEN,first:$most,orderBy:{field:UPDATED_AT,direction:DESC}){totalCount nodes{...row}}}` +
	`search(query:$asked,type:ISSUE,first:$most){nodes{...row}}}` +
	`fragment row on PullRequest{number title url state isDraft createdAt updatedAt author{login} reviewDecision ` +
	`latestOpinionatedReviews(first:100,writersOnly:true){nodes{state}} commits(last:1){nodes{commit{statusCheckRollup{state}}}}}`

type ghOpenPull struct {
	Number               int
	Title, URL, State    string
	IsDraft              bool
	CreatedAt, UpdatedAt time.Time
	Author               *struct{ Login string }
	ReviewDecision       string

	// GitHub said it couldn't give them: what is missing is not "none".
	checksLost, reviewLost bool

	LatestOpinionatedReviews struct{ Nodes []struct{ State string } }
	Commits                  struct {
		Nodes []struct {
			Commit struct{ StatusCheckRollup *struct{ State string } }
		}
	}
}

// checks is the last commit's rollup in one word. GitHub gives none where nothing checks it.
func (p ghOpenPull) checks() string {
	if len(p.Commits.Nodes) == 0 {
		return "unknown"
	}
	rollup := p.Commits.Nodes[0].Commit.StatusCheckRollup
	switch {
	case rollup == nil && p.checksLost:
		return "unknown"
	case rollup == nil:
		return "none"
	}
	switch rollup.State {
	case "SUCCESS":
		return "passed"
	case "FAILURE", "ERROR":
		return "failed"
	case "PENDING", "EXPECTED":
		return "running"
	}
	return "unknown"
}

// review is GitHub's decision in one word. It gives none where no review is required: then the last opinion of each
// person who can write there says it.
func (p ghOpenPull) review() string {
	switch p.ReviewDecision {
	case "APPROVED":
		return "approved"
	case "CHANGES_REQUESTED":
		return "changes-requested"
	case "REVIEW_REQUIRED":
		return "waiting"
	case "":
		if p.reviewLost {
			return "unknown"
		}
	default:
		return "unknown"
	}
	word := "none"
	for _, opinion := range p.LatestOpinionatedReviews.Nodes {
		switch opinion.State {
		case "CHANGES_REQUESTED":
			return "changes-requested"
		case "APPROVED":
			word = "approved"
		}
	}
	return word
}

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	repoURL  = regexp.MustCompile(`^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	login    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,93}(\[bot\])?$`)
)

// ghOpenPulls is what one question brings. A row GitHub couldn't give is null, among the others.
type ghOpenPulls struct {
	Repository *struct {
		URL          string
		PullRequests *struct {
			TotalCount int
			Nodes      []*ghOpenPull
		}
	}
	Search struct{ Nodes []*ghOpenPull }
}

// lose marks the rows an error of GitHub's bears on, by its path: all of them when it names none.
func (a *ghOpenPulls) lose(path []any) {
	word := func(at int) string {
		if at >= len(path) {
			return ""
		}
		name, _ := path[at].(string)
		return name
	}
	rows := slices.Concat(a.Repository.PullRequests.Nodes, a.Search.Nodes)
	switch word(0) {
	case "repository":
		rows = a.Repository.PullRequests.Nodes
	case "search":
		rows = a.Search.Nodes
	}
	checks, review := true, true
	for at := range path {
		if word(at) != "nodes" || at+1 >= len(path) {
			continue
		}
		if row, ok := path[at+1].(float64); ok && row >= 0 && int(row) < len(rows) {
			rows = rows[int(row) : int(row)+1]
		}
		if field := word(at + 2); field != "" {
			checks, review = field == "commits", field == "latestOpinionatedReviews" || field == "reviewDecision"
		}
		break
	}
	for _, row := range rows {
		if row != nil {
			row.checksLost, row.reviewLost = row.checksLost || checks, row.reviewLost || review
		}
	}
}

func (g Gh) askOpenPulls(ctx context.Context, dir, repo string) (*ghOpenPulls, *Failure) {
	parts := strings.Split(repo, "/")
	if len(parts) != 3 || !repoName.MatchString(parts[1]) || !repoName.MatchString(parts[2]) {
		return nil, &Failure{NotOnGitHub, ""}
	}
	out, said, err := g.look(ctx, dir, "api", "graphql", "--hostname", parts[0], "-f", "owner="+parts[1], "-f", "name="+parts[2],
		"-f", "asked=repo:"+parts[1]+"/"+parts[2]+" is:pr is:open review-requested:@me sort:updated-desc",
		"-F", "most="+strconv.Itoa(MaxOpenPulls), "-f", "query="+openPullsQuery)
	var answer struct {
		Data   ghOpenPulls
		Errors []struct{ Path []any }
	}
	unread := json.Unmarshal([]byte(out), &answer)
	found := answer.Data.Repository
	listed := unread == nil && found != nil && repoURL.MatchString(found.URL) && found.PullRequests != nil && found.PullRequests.Nodes != nil
	switch {
	case err != nil && (!listed || ctx.Err() != nil):
		return nil, issuesFailure(ghFailure(ctx, said, err))
	case !listed:
		return nil, &Failure{Failed, "gh's answer can't be read"}
	}
	// gh fails when GitHub gives only a part, and writes that part: a token that can't read the checks still lists the rest.
	for _, one := range answer.Errors {
		answer.Data.lose(one.Path)
	}
	return &answer.Data, nil
}

// OpenPulls lists the open pull requests of repo, as host/owner/name: those that ask for the review of gh's user first,
// then the others, the last changed first. It also says whether more are open.
func (g Gh) OpenPulls(ctx context.Context, dir, repo string) ([]OpenPull, bool, *Failure) {
	unreadable := &Failure{Failed, "gh's answer can't be read"}
	found, failure := g.askOpenPulls(ctx, dir, repo)
	if failure != nil {
		return nil, false, failure
	}
	// GitHub follows a repository that was renamed, its search doesn't: asked again by the name it has now.
	if now := strings.TrimPrefix(found.Repository.URL, "https://"); !strings.EqualFold(now, repo) {
		if found, failure = g.askOpenPulls(ctx, dir, now); failure != nil {
			return nil, false, failure
		}
		if !strings.EqualFold(strings.TrimPrefix(found.Repository.URL, "https://"), now) {
			return nil, false, unreadable
		}
	}

	repository := found.Repository
	var masker mask.Masker
	pulls := []OpenPull{}
	missing := func(row *ghOpenPull) bool { return row == nil }
	add := func(rows []*ghOpenPull, asked *bool) bool {
		rows = slices.DeleteFunc(slices.Clone(rows), missing)
		slices.SortStableFunc(rows, func(a, b *ghOpenPull) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
		for _, p := range rows {
			url := repository.URL + "/pull/" + strconv.Itoa(p.Number)
			if p.Number < 1 || p.Number > 1<<31-1 || p.URL != url || len(url) > maxOpenPullURL || p.CreatedAt.IsZero() || p.UpdatedAt.IsZero() {
				return false
			}
			// The search may be late on one that was just closed.
			if p.State != "OPEN" || slices.ContainsFunc(pulls, func(other OpenPull) bool { return other.Number == p.Number }) {
				continue
			}
			var author *string
			if p.Author != nil && login.MatchString(p.Author.Login) {
				author = &p.Author.Login
			}
			pulls = append(pulls, OpenPull{Number: p.Number, Title: titleOf(p.Title, &masker), URL: url, Author: author, Draft: p.IsDraft,
				OpenedAt: p.CreatedAt.UTC().Format(time.RFC3339), ChangedAt: p.UpdatedAt.UTC().Format(time.RFC3339),
				Checks: p.checks(), Review: p.review(), Asked: asked})
		}
		return true
	}
	yes, no := true, false
	others := &no
	if found.Search.Nodes == nil || slices.ContainsFunc(found.Search.Nodes, missing) {
		// One it couldn't give may be any of the others.
		others = nil
	}
	if !add(found.Search.Nodes, &yes) || !add(repository.PullRequests.Nodes, others) {
		return nil, false, unreadable
	}
	if len(pulls) == 0 && slices.ContainsFunc(found.Repository.PullRequests.Nodes, missing) {
		// Some are open and GitHub gave none of them: that is not an empty list.
		return nil, false, unreadable
	}
	pulls = pulls[:min(len(pulls), MaxOpenPulls)]
	return pulls, repository.PullRequests.TotalCount > len(pulls), nil
}
