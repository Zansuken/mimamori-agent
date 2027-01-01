package ship

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The issues of a linked repository, read with the member's own gh and passed to the page that asked (MIM-111, decision
// 0103). Nothing of them is kept or logged. The shapes and limits are packages/protocol's issues.ts.

// Why there is no list or no issue, beside GhMissing, GhSignedOut and Failed: packages/protocol IssuesFailure.
const (
	NotOnGitHub   = "not-on-github"
	NoAccess      = "no-access"
	IssuesOff     = "issues-off"
	IssueClosed   = "closed"
	IssueNotFound = "not-found"
)

// The most of each, in UTF-16 units as the server counts them.
const (
	MaxIssues      = 30
	MaxIssueTitle  = 256
	MaxIssueLabels = 10
	MaxIssueLabel  = 50
	MaxIssueSearch = 200
	MaxIssueBody   = 10_000
)

// Issue is a line of the list: never the text.
type Issue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	Labels    []string `json:"labels"`
	CreatedAt string   `json:"createdAt"`
}

// PickedIssue is the one picked.
type PickedIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Body   string `json:"body"`
	Cut    bool   `json:"cut"`
}

// IssuesRepo is the repository on GitHub whose issues are the folder's: the one its branch is pushed to, else the only
// one; a fork's parent when the folder has it too (decision 0103).
func (g Gh) IssuesRepo(ctx context.Context, dir string) (string, *Failure) {
	repos := changes.GitHubRepos(ctx, dir)
	if len(repos) == 1 {
		return repos[0], nil
	}
	remote := changes.Remote(ctx, dir, changes.Branch(ctx, dir))
	pushed := changes.GitHubRepo(ctx, dir, remote)
	if len(repos) == 0 || pushed == "" {
		return "", &Failure{NotOnGitHub, ""}
	}
	at, failure := g.At(ctx, dir, remote)
	if failure != nil {
		return "", issuesFailure(failure)
	}
	return at.repo, nil
}

var (
	issuesOff    = regexp.MustCompile(`has disabled issues`)
	noRepository = regexp.MustCompile(`(?i)could not resolve to a repository|http 403|resource protected by organization`)
	rateLimit    = regexp.MustCompile(`(?i)rate limit|http 429`)
	noIssue      = regexp.MustCompile(`(?i)could not resolve to an issue`)
)

// RateLimited says that GitHub asks to wait: its limits answer 403 as a refusal does, or 429.
func (f *Failure) RateLimited() bool { return f.Code == Failed && rateLimit.MatchString(f.Detail) }

// issuesFailure names what gh said of a failed look at issues.
func issuesFailure(failure *Failure) *Failure {
	switch {
	case failure.Code == GhSignedOut, failure.RateLimited():
	case issuesOff.MatchString(failure.Detail):
		return &Failure{IssuesOff, failure.Detail}
	case noRepository.MatchString(failure.Detail):
		return &Failure{NoAccess, failure.Detail}
	case noIssue.MatchString(failure.Detail):
		return &Failure{IssueNotFound, failure.Detail}
	}
	return failure
}

func (g Gh) issue(ctx context.Context, dir, repo string, v any, args ...string) *Failure {
	out, said, err := g.look(ctx, dir, append(append([]string{"issue"}, args...), "--repo="+repo)...)
	if err != nil {
		return issuesFailure(ghFailure(ctx, said, err))
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return &Failure{Failed, "gh's answer can't be read"}
	}
	return nil
}

type ghIssue struct {
	Number                             int
	Title, Body, URL, State, CreatedAt string
	Labels                             []struct{ Name string }
}

var byNumber = regexp.MustCompile(`^\s*#?([0-9]{1,10})\s*$`)

// view reads one issue by its number, never a pull request's: GitHub counts those as issues too.
func (g Gh) view(ctx context.Context, dir, repo string, number int, fields string) (*ghIssue, *Failure) {
	var v ghIssue
	if failure := g.issue(ctx, dir, repo, &v, "view", strconv.Itoa(number), "--json="+fields+",state,url"); failure != nil {
		return nil, failure
	}
	switch {
	case v.Number != number || !strings.HasSuffix(v.URL, "/issues/"+strconv.Itoa(number)):
		return nil, &Failure{IssueNotFound, ""}
	case v.State != "OPEN":
		return nil, &Failure{IssueClosed, ""}
	}
	return &v, nil
}

// words is what is typed, as quoted words: none of it can be a flag, or a qualifier that leaves the repository or the
// open issues.
func words(typed string) []string {
	var all []string
	for _, word := range strings.Fields(shown(typed)) {
		if word = strings.NewReplacer(`"`, "", `\`, "").Replace(word); word != "" {
			all = append(all, `"`+word+`"`)
		}
	}
	return all
}

// Issues lists the latest open issues of repo, or those search finds: by its words, or the one of the number it is.
func (g Gh) Issues(ctx context.Context, dir, repo, search string) ([]Issue, *Failure) {
	var found []ghIssue
	const fields = "number,title,labels,createdAt"
	if m := byNumber.FindStringSubmatch(search); m != nil {
		if number, err := strconv.ParseInt(m[1], 10, 32); err == nil && number > 0 {
			one, failure := g.view(ctx, dir, repo, int(number), fields)
			if failure != nil {
				return nil, failure
			}
			found = []ghIssue{*one}
		}
	}
	if found == nil {
		args := []string{"list", "--state=open", "--limit=" + strconv.Itoa(MaxIssues), "--json=" + fields}
		if quoted := words(search); len(quoted) > 0 {
			args = append(args, "--search="+strings.Join(append(quoted, "is:open", "sort:created-desc"), " "))
		}
		if failure := g.issue(ctx, dir, repo, &found, args...); failure != nil {
			return nil, failure
		}
	}
	var masker mask.Masker
	issues := make([]Issue, 0, min(len(found), MaxIssues))
	for _, v := range found[:min(len(found), MaxIssues)] {
		labels := []string{}
		for _, label := range v.Labels {
			if name := oneLine(label.Name, MaxIssueLabel, &masker); name != "" && len(labels) < MaxIssueLabels {
				labels = append(labels, name)
			}
		}
		issues = append(issues, Issue{Number: v.Number, Title: titleOf(v.Title, &masker), Labels: labels, CreatedAt: v.CreatedAt})
	}
	return issues, nil
}

// Issue is the text of one open issue of repo, what a reader doesn't see removed, masked, then cut.
func (g Gh) Issue(ctx context.Context, dir, repo string, number int) (*PickedIssue, *Failure) {
	v, failure := g.view(ctx, dir, repo, number, "number,title,body")
	if failure != nil {
		return nil, failure
	}
	var masker mask.Masker
	// The text first: a secret it names is then masked in the title too.
	body, cut := cutTo(masker.Text(shown(v.Body)), MaxIssueBody)
	return &PickedIssue{Number: v.Number, Title: titleOf(v.Title, &masker), URL: v.URL, Body: body, Cut: cut}, nil
}

func oneLine(text string, most int, masker *mask.Masker) string {
	line, _ := cutTo(masker.Text(strings.Join(strings.Fields(shown(text)), " ")), most)
	return line
}

func titleOf(title string, masker *mask.Masker) string {
	if line := oneLine(title, MaxIssueTitle, masker); line != "" {
		return line
	}
	return "(no title)"
}

// cutTo keeps the first characters of text that fit in most UTF-16 units, and says whether some are left out.
func cutTo(text string, most int) (string, bool) {
	units := 0
	for at, r := range text {
		if units += utf16.RuneLen(r); units > most {
			return strings.TrimRight(text[:at], "\u200d"), true
		}
	}
	return text, false
}

// shown is text as a reader of the issue's page sees it: no invisible character, no HTML comment outside code, no
// comment written as a link definition.
func shown(text string) string {
	return strings.TrimSpace(uncommented(visible(strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n").Replace(text))))
}

func pictured(r rune) bool { return unicode.Is(unicode.So, r) || r >= 0x1F000 && r <= 0x1FAFF }

// invisible are the characters a page shows nothing for.
func invisible(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
		return true
	}
	return r >= 0xE0000 && r <= 0xE0FFF || r >= 0xFFF0 && r <= 0xFFF8
}

func visible(text string) string {
	runes := []rune(text)
	kept := make([]rune, 0, len(runes))
	for i, r := range runes {
		if invisible(r) {
			before := rune(0)
			if len(kept) > 0 {
				before = kept[len(kept)-1]
			}
			// What makes one emoji of several, or draws a sign as one, stays with it.
			joins := r == '\u200d' && (pictured(before) || before == '\ufe0f' || before >= 0x1F3FB && before <= 0x1F3FF) &&
				i+1 < len(runes) && pictured(runes[i+1])
			draws := r == '\ufe0f' && (pictured(before) || slices.Contains([]rune("#*0123456789©®‼⁉"), before))
			if !joins && !draws {
				continue
			}
		}
		kept = append(kept, r)
	}
	return string(kept)
}

var (
	fence       = regexp.MustCompile("^ {0,3}(`{3,}[^`]*$|~{3,}.*$)")
	linkComment = regexp.MustCompile(`^ {0,3}\[(?:(?://|comment)\]:|[^\]]*\]:\s*(?:<>|#(?:\s|$)))`)
)

// closes says whether the line ends the block the fence opened.
func closes(line, open string) bool {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 {
		return false
	}
	after := strings.TrimLeft(rest, open[:1])
	return len(rest)-len(after) >= len(open) && strings.TrimSpace(after) == ""
}

// uncommented removes the HTML comments GitHub doesn't show: those in a fenced block or a code span are shown.
func uncommented(text string) string {
	var out strings.Builder
	open := ""
	for i := 0; i < len(text); {
		end := len(text)
		if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
			end = i + n + 1
		}
		if i == 0 || text[i-1] == '\n' {
			line := strings.TrimSuffix(text[i:end], "\n")
			if open == "" && linkComment.MatchString(line) {
				i = end
				continue
			}
			found := fence.FindStringSubmatch(line)
			if open != "" || found != nil {
				switch {
				case open == "":
					open = found[1][:len(found[1])-len(strings.TrimLeft(found[1], found[1][:1]))]
				case closes(line, open):
					open = ""
				}
				out.WriteString(text[i:end])
				i = end
				continue
			}
		}
		switch {
		case text[i] == '\\' && i+1 < len(text) && text[i+1] != '\n':
			out.WriteString(text[i : i+2])
			i += 2
		case text[i] == '`':
			run := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
			n := codeSpan(text[i:end], run)
			out.WriteString(text[i : i+n])
			i += n
		case strings.HasPrefix(text[i:], "<!--"):
			if after := strings.Index(text[i+2:], "-->"); after >= 0 {
				i += 2 + after + 3
				continue
			}
			// Never closed: GitHub hides the rest when it starts a line, and shows it as typed within one.
			if start := strings.LastIndexByte(text[:i], '\n') + 1; strings.TrimLeft(text[start:i], " ") == "" {
				return out.String()
			}
			out.WriteString("<!--")
			i += 4
		default:
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String()
}

// codeSpan is how far the code span opened by run backquotes at the start of line goes, or the backquotes alone.
func codeSpan(line string, run int) int {
	for at := run; at < len(line); {
		if line[at] != '`' {
			at++
			continue
		}
		next := len(line[at:]) - len(strings.TrimLeft(line[at:], "`"))
		if next == run {
			return at + next
		}
		at += next
	}
	return run
}
