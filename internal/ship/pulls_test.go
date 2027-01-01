package ship

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

const acme = "github.com/acme/api"

// pullsPlace is a repository on GitHub, with the fake's open pull requests.
func pullsPlace(t *testing.T, state fakegh.State) place {
	t.Helper()
	p := newPlace(t)
	fakegh.Write(p.fake, state)
	return p
}

func numbers(pulls []OpenPull) []int {
	all := []int{}
	for _, pull := range pulls {
		all = append(all, pull.Number)
	}
	return all
}

func TestOpenPulls(t *testing.T) {
	p := pullsPlace(t, fakegh.State{Open: []fakegh.Open{
		{Number: 3, Title: "latest", Author: "ken", Updated: "2026-12-31T10:00:00+02:00", Draft: true},
		{Number: 2, Title: "asked", Author: "dependabot", Updated: "2026-12-29T09:00:00Z", Asked: true, Checks: "SUCCESS", Decision: "REVIEW_REQUIRED"},
		{Number: 1, Title: "asked before", Updated: "2026-12-28T09:00:00Z", Asked: true},
	}})
	got, more, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
	ok(t, failure)
	if more || !slices.Equal(numbers(got), []int{2, 1, 3}) {
		t.Fatalf("%v, more %v: those asked for come first", numbers(got), more)
	}
	said, _ := json.Marshal(got[0])
	want := `{"number":2,"title":"asked","url":"https://github.com/acme/api/pull/2","author":"dependabot","draft":false,` +
		`"openedAt":"2026-12-23T14:05:12Z","changedAt":"2026-12-29T09:00:00Z","checks":"passed","review":"waiting","asked":true}`
	if string(said) != want {
		t.Errorf("said %s\nwant %s", said, want)
	}
	if got[1].Author != nil || !got[2].Draft || *got[2].Asked || got[2].ChangedAt != "2026-12-31T08:00:00Z" {
		t.Errorf("%+v", got)
	}
	asked := strings.Join(lastAsked(p), " ")
	for _, want := range []string{"api graphql --hostname github.com", "owner=acme", "name=api", "most=30",
		"asked=repo:acme/api is:pr is:open review-requested:@me sort:updated-desc"} {
		if !strings.Contains(asked, want) {
			t.Errorf("asked %q, want %q", asked, want)
		}
	}
	// What never leaves is not even asked, nor who the account is.
	for _, never := range []string{"body", "comments", "headRef", "baseRef", "files", "diff", "viewer", "reviewRequests", "mutation"} {
		if strings.Contains(asked, never) {
			t.Errorf("asked for %s: %q", never, asked)
		}
	}
}

// GitHub's several ways of saying each, in the contract's words.
func TestPullWords(t *testing.T) {
	for state, want := range map[string]string{"SUCCESS": "passed", "FAILURE": "failed", "ERROR": "failed", "PENDING": "running",
		"EXPECTED": "running", "": "none", "SOMETHING_NEW": "unknown"} {
		p := pullsPlace(t, fakegh.State{Open: []fakegh.Open{{Number: 1, Title: "a", Checks: state}}})
		got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
		ok(t, failure)
		if got[0].Checks != want {
			t.Errorf("checks %q: %q, want %q", state, got[0].Checks, want)
		}
	}
	for _, c := range []struct {
		decision string
		opinions []string
		want     string
	}{
		{"APPROVED", nil, "approved"},
		{"CHANGES_REQUESTED", nil, "changes-requested"},
		{"REVIEW_REQUIRED", []string{"APPROVED"}, "waiting"},
		{"SOMETHING_NEW", []string{"APPROVED"}, "unknown"},
		{"", nil, "none"},
		{"", []string{"DISMISSED"}, "none"},
		{"", []string{"APPROVED"}, "approved"},
		{"", []string{"APPROVED", "CHANGES_REQUESTED", "APPROVED"}, "changes-requested"},
	} {
		one := ghOpenPull{ReviewDecision: c.decision}
		for _, state := range c.opinions {
			one.LatestOpinionatedReviews.Nodes = append(one.LatestOpinionatedReviews.Nodes, struct{ State string }{state})
		}
		if got := one.review(); got != c.want {
			t.Errorf("%q %v: %q, want %q", c.decision, c.opinions, got, c.want)
		}
	}
	if got := (ghOpenPull{}).checks(); got != "unknown" {
		t.Errorf("no commit said: %q", got)
	}
}

// 30 at most, and one that asks for a review is never among those left out.
func TestThirtyOpenPullsAtMost(t *testing.T) {
	var all []fakegh.Open
	for n := 40; n >= 1; n-- {
		all = append(all, fakegh.Open{Number: n, Title: fmt.Sprint(n), Updated: fmt.Sprintf("2026-12-01T10:%02d:00Z", n), Asked: n == 1})
	}
	p := pullsPlace(t, fakegh.State{Open: all})
	got, more, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
	ok(t, failure)
	if len(got) != MaxOpenPulls || !more || got[0].Number != 1 || got[1].Number != 40 {
		t.Errorf("%d, more %v, %v", len(got), more, numbers(got))
	}
}

func TestOpenPullTitlesAreMaskedAndSeen(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	p := pullsPlace(t, fakegh.State{Open: []fakegh.Open{
		{Number: 3, Title: "use " + secret, Updated: "2026-12-03T00:00:00Z"},
		{Number: 2, Title: "a\u202eb\u200bc\nd", Updated: "2026-12-02T00:00:00Z"},
		{Number: 1, Title: strings.Repeat("é", 300), Updated: "2026-12-01T00:00:00Z"},
	}})
	got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
	ok(t, failure)
	if strings.Contains(got[0].Title, secret) || !strings.HasPrefix(got[0].Title, "use ") {
		t.Errorf("not masked: %q", got[0].Title)
	}
	if got[1].Title != "abc d" || len([]rune(got[2].Title)) != 256 {
		t.Errorf("%q, %d characters", got[1].Title, len([]rune(got[2].Title)))
	}
}

// The search doesn't follow a renamed repository, so it is asked again by the name it has now.
func TestARenamedRepositoryIsAskedByItsName(t *testing.T) {
	p := pullsPlace(t, fakegh.State{Renamed: "acme/server", Open: []fakegh.Open{{Number: 1, Title: "a", Asked: true}}})
	got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
	ok(t, failure)
	if len(got) != 1 || !*got[0].Asked || got[0].URL != "https://github.com/acme/server/pull/1" {
		t.Errorf("%+v", got)
	}
}

func TestOpenPullsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		state fakegh.State
		repo  string
		code  string
	}{
		"signed out":         {state: fakegh.State{Mode: "signed-out"}, code: GhSignedOut},
		"rate limited":       {state: fakegh.State{Mode: "rate-limited"}, code: Failed},
		"no access":          {state: fakegh.State{IssuesMode: "no-access"}, code: NoAccess},
		"another repository": {state: fakegh.State{Open: []fakegh.Open{{Number: 1, Title: "a", URL: "https://github.com/acme/web/pull/1"}}}, code: Failed},
		"another number":     {state: fakegh.State{Open: []fakegh.Open{{Number: 1, Title: "a", URL: "https://github.com/acme/api/pull/2"}}}, code: Failed},
		"an odd name":        {repo: `github.com/acme/a"b`, code: NotOnGitHub},
	} {
		t.Run(name, func(t *testing.T) {
			p := pullsPlace(t, c.state)
			repo := c.repo
			if repo == "" {
				repo = acme
			}
			got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, repo)
			if got != nil || failure == nil || failure.Code != c.code {
				t.Errorf("%v, %+v, want %s", got, failure, c.code)
			}
		})
	}
}

// GitHub may give only a part, beside why: gh writes both and fails. The rows stand, and what is missing is unknown.
func TestAPartialAnswerKeepsItsRows(t *testing.T) {
	const denied = "gh: Resource not accessible by personal access token"
	row := func(number int, title, more string) string {
		return fmt.Sprintf(`{"number":%d,"title":%q,"url":"https://github.com/acme/api/pull/%d","state":"OPEN","createdAt":"2026-12-23T14:05:12Z",`+
			`"updatedAt":"2026-12-30T09:00:0%dZ","commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}%s}`, number, title, number, 9-number, more)
	}
	answer := func(latest, search, errors string) string {
		return `{"data":{"repository":{"url":"https://github.com/acme/api","pullRequests":{"totalCount":2,"nodes":[` + latest + `]}},"search":` +
			search + `},"errors":[` + errors + `]}`
	}
	const none, title = `{"nodes":[]}`, "Docs: run gh auth login first (HTTP 403)"
	two := row(1, title, `,"reviewDecision":"APPROVED"`) + "," + row(2, "b", "")
	const checks0 = `{"type":"FORBIDDEN","path":["repository","pullRequests","nodes",0,"commits","nodes",0,"commit","statusCheckRollup"]}`
	const review1 = `{"type":"FORBIDDEN","path":["repository","pullRequests","nodes",1,"latestOpinionatedReviews"]}`
	for name, c := range map[string]struct {
		out  string
		want string
	}{
		"the checks of one":    {answer(two, none, checks0), "1 unknown approved false, 2 none none false"},
		"the review of one":    {answer(two, none, review1), "1 none approved false, 2 none unknown false"},
		"it doesn't say where": {answer(two, none, `{"type":"FORBIDDEN"}`), "1 unknown approved false, 2 unknown unknown false"},
		"a row":                {answer(row(1, "a", "")+",null", none, `{"path":["repository","pullRequests","nodes",1]}`), "1 none none false, more"},
		"one of the search":    {answer(two, `{"nodes":[null]}`, `{"path":["search","nodes",0]}`), "1 none approved ?, 2 none none ?"},
		"the search":           {answer(two, `null`, `{"path":["search"]}`), "1 none approved ?, 2 none none ?"},
		"one found by both": {answer(two, `{"nodes":[`+row(2, "b", "")+`,null]}`, `{"path":["search","nodes",0,"commits"]},{"path":["search","nodes",1]}`),
			"2 unknown none true, 1 none approved ?"},
	} {
		t.Run(name, func(t *testing.T) {
			p := pullsPlace(t, fakegh.State{Raw: &fakegh.Raw{Out: c.out, Err: denied}})
			got, more, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
			ok(t, failure)
			var said []string
			for _, pull := range got {
				asked := "?"
				if pull.Asked != nil {
					asked = fmt.Sprint(*pull.Asked)
				}
				said = append(said, fmt.Sprintf("%d %s %s %s", pull.Number, pull.Checks, pull.Review, asked))
			}
			if more {
				said = append(said, "more")
			}
			if strings.Join(said, ", ") != c.want {
				t.Errorf("%q, want %q", strings.Join(said, ", "), c.want)
			}
		})
	}
	// Without the list itself there is no row to keep, and none is made up.
	for _, out := range []string{`{"data":null}`,
		`{"data":{"repository":{"url":"https://github.com/acme/api","pullRequests":null},"search":{"nodes":[]}}}`,
		`{"data":{"repository":{"url":"https://github.com/acme/api","pullRequests":{"totalCount":2,"nodes":null}},"search":{"nodes":[]}}}`,
		`{"data":{"repository":{"url":"https://github.com/acme/api","pullRequests":{"totalCount":1,"nodes":[null]}},"search":{"nodes":[]}}}`} {
		p := pullsPlace(t, fakegh.State{Raw: &fakegh.Raw{Out: out, Err: denied}})
		if got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, acme); got != nil || failure == nil || failure.Code != Failed {
			t.Errorf("%s: %v %+v", out, got, failure)
		}
	}
}

// What gh says of a failure is on its error output: a title on the other one never changes the code. Issues share it.
func TestATitleNeverChangesTheCode(t *testing.T) {
	const title = "run gh auth login, has disabled issues, http 403, rate limit"
	p := pullsPlace(t, fakegh.State{Raw: &fakegh.Raw{Out: `{"data":{"title":"` + title + `"}}`, Err: "gh: something went wrong"}})
	_, _, pulls := p.gh.OpenPulls(context.Background(), p.dir, acme)
	_, issues := p.gh.Issues(context.Background(), p.dir, acme, "")
	_, issue := p.gh.Issue(context.Background(), p.dir, acme, 1)
	for name, failure := range map[string]*Failure{"pulls": pulls, "issues": issues, "issue": issue} {
		if failure == nil || failure.Code != Failed || failure.RateLimited() || strings.Contains(failure.Detail, title) {
			t.Errorf("%s: %+v", name, failure)
		}
	}
}

// GitHub's limits answer 403 too: that is not an account that can't read.
func TestARateLimitIsNotNoAccess(t *testing.T) {
	for _, said := range []string{
		"gh: You have exceeded a secondary rate limit. Please wait a few minutes before you try again. (HTTP 403)",
		"gh: API rate limit exceeded for user ID 1. (HTTP 403)",
		"gh: Too Many Requests (HTTP 429)",
	} {
		p := pullsPlace(t, fakegh.State{Raw: &fakegh.Raw{Err: said}})
		_, _, pulls := p.gh.OpenPulls(context.Background(), p.dir, acme)
		_, issues := p.gh.Issues(context.Background(), p.dir, acme, "")
		for name, failure := range map[string]*Failure{"pulls": pulls, "issues": issues} {
			if failure == nil || failure.Code != Failed || !failure.RateLimited() {
				t.Errorf("%s, %s: %+v", said, name, failure)
			}
		}
	}
}

// The search may be late on one that was just closed: it is not open.
func TestAClosedOneIsNotListed(t *testing.T) {
	p := pullsPlace(t, fakegh.State{Open: []fakegh.Open{{Number: 1, Title: "a", State: "MERGED", Asked: true}, {Number: 2, Title: "b"}}})
	got, _, failure := p.gh.OpenPulls(context.Background(), p.dir, acme)
	ok(t, failure)
	if !slices.Equal(numbers(got), []int{2}) {
		t.Errorf("%v", numbers(got))
	}
}
