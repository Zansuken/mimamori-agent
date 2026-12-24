package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// A linked project's issues (MIM-111, decision 0103): two questions, each answered once, with nothing kept.

// issuesWithin is how long gh is given: less than the server waits (packages/protocol, the room's ISSUES_WITHIN).
const issuesWithin = 25 * time.Second

// IssuesListed answers an issues-list: the list, or why not.
type IssuesListed struct {
	Type    string        `json:"type"`
	Command string        `json:"command"`
	Issues  *[]ship.Issue `json:"issues,omitempty"`
	Failure string        `json:"failure,omitempty"`
}

// IssuePicked answers an issue-read: the issue, or why not.
type IssuePicked struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Issue   *ship.PickedIssue `json:"issue,omitempty"`
	Failure string            `json:"failure,omitempty"`
}

func parseIssueAsk(kind, text string) (Command, error) {
	var ask struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Project string `json:"project"`
		Search  string `json:"search"`
		Number  int    `json:"number"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	read := kind == "issue-read"
	switch {
	case !drive.ValidID(ask.Command) || ask.Project == "" || len(ask.Project) > maxProjectID:
		return Command{}, errors.New("not a command id and a project")
	case read && (ask.Number < 1 || ask.Number > 1<<31-1 || ask.Search != ""):
		return Command{}, errors.New("not an issue's number")
	case !read && (ask.Number != 0 || len([]rune(ask.Search)) > ship.MaxIssueSearch):
		return Command{}, errors.New("not a search")
	}
	return Command{Type: kind, ID: ask.Command, Project: ask.Project, Search: ask.Search, Number: ask.Number}, nil
}

// linkedFolder is where a project is linked on this machine, when that folder is there.
func linkedFolder(home, project string) (string, bool) {
	folder, _, ok := linkedFolderPath(home, project)
	return folder, ok
}

// linkedFolderPath is linkedFolder with the path as it was linked.
func linkedFolderPath(home, project string) (folder, path string, ok bool) {
	for _, link := range LoadLinks(home) {
		if link.Project != project {
			continue
		}
		folder = home
		if link.Path != "~" {
			folder = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(link.Path, "~/")))
		}
		info, err := os.Stat(folder)
		return folder, link.Path, err == nil && info.IsDir()
	}
	return "", "", false
}

// answerIssues reads what was asked with the member's own gh. A failure is a code: what gh said stays on the machine.
func answerIssues(ctx context.Context, opts Options, command Command) any {
	ctx, cancel := context.WithTimeout(ctx, issuesWithin)
	defer cancel()
	list := IssuesListed{Type: "issues", Command: command.ID}
	one := IssuePicked{Type: "issue", Command: command.ID}
	refused := func(code string) any {
		opts.Log("issues: %s", code)
		if command.Type == "issue-read" {
			one.Failure = code
			return one
		}
		list.Failure = code
		return list
	}
	folder, linked := linkedFolder(opts.Home, command.Project)
	if !linked {
		return refused("not-linked")
	}
	path, err := opts.Gh()
	if err != nil {
		return refused(ship.GhMissing)
	}
	gh := ship.Gh{Path: path}
	repo, failure := gh.IssuesRepo(ctx, folder)
	if failure != nil {
		return refused(failure.Code)
	}
	if command.Type == "issue-read" {
		if one.Issue, failure = gh.Issue(ctx, folder, repo, command.Number); failure != nil {
			return refused(failure.Code)
		}
		return one
	}
	issues, failure := gh.Issues(ctx, folder, repo, command.Search)
	if failure != nil {
		return refused(failure.Code)
	}
	list.Issues = &issues
	return list
}
