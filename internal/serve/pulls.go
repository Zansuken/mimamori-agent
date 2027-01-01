package serve

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// The open pull requests of linked projects, for the page a member opens (MIM-168, decision 0138, packages/protocol
// pulls.ts): one question for several projects, one answer for each, with nothing kept.

// maxPullProjects is the most projects of one question, and pullsAtOnce how many are read at the same time, whoever
// asks: each one may run gh twice.
const (
	maxPullProjects = 20
	pullsAtOnce     = 4
)

// pullsEach is how long one project is given, and pullsWithin the whole question: less than the server waits (the room's
// PULLS_WITHIN). Tests shorten them.
var (
	pullsEach   = 12 * time.Second
	pullsWithin = 30 * time.Second
)

// PullsListed answers a pulls-list for one of its projects: the list, or why not.
type PullsListed struct {
	Type    string           `json:"type"`
	Command string           `json:"command"`
	Project string           `json:"project"`
	Pulls   *[]ship.OpenPull `json:"pulls,omitempty"`
	More    *bool            `json:"more,omitempty"`
	Failure string           `json:"failure,omitempty"`
}

func parsePullsCommand(text string) (Command, error) {
	var ask struct {
		Type     string   `json:"type"`
		Command  string   `json:"command"`
		Projects []string `json:"projects"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(ask.Command) || len(ask.Projects) == 0 || len(ask.Projects) > maxPullProjects {
		return Command{}, errors.New("not a command id and 1 to 20 projects")
	}
	seen := map[string]bool{}
	for _, project := range ask.Projects {
		if project == "" || len(project) > maxProjectID || seen[project] {
			return Command{}, errors.New("not a list of projects, each once")
		}
		seen[project] = true
	}
	return Command{Type: ask.Type, ID: ask.Command, Projects: ask.Projects}, nil
}

// pullReads reads for one question at a time: the machine is one member's, and the room waits for their last one only.
type pullReads struct {
	turns chan struct{}
	// stop ends the question being read.
	stop context.CancelFunc
}

func newPullReads() *pullReads {
	return &pullReads{turns: make(chan struct{}, pullsAtOnce), stop: func() {}}
}

// ask replaces the question before, whose git and gh are stopped and which says no more, and returns at once. What it
// returns is closed when nothing of this question runs anymore.
func (r *pullReads) ask(ctx context.Context, opts Options, command Command, say func(PullsListed)) <-chan struct{} {
	r.stop()
	ctx, stop := context.WithCancel(ctx)
	r.stop = stop
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stop()
		answerPulls(ctx, opts, command, r.turns, say)
	}()
	return done
}

// answerPulls reads each project on a turn of its own and hands its answer to say as soon as it has it. It returns once
// all are said, or once asked ended, which says nothing. What gh said stays on the machine, and only the codes are logged.
func answerPulls(asked context.Context, opts Options, command Command, turns chan struct{}, say func(PullsListed)) {
	ctx, cancel := context.WithTimeout(asked, pullsWithin)
	defer cancel()
	var all sync.WaitGroup
	for _, project := range command.Projects {
		all.Go(func() {
			answer := PullsListed{Type: "pulls", Command: command.ID, Project: project}
			select {
			case turns <- struct{}{}:
				pulls, more, code := readPulls(ctx, opts, project)
				<-turns
				if code == "" {
					answer.Pulls, answer.More = &pulls, &more
				}
				answer.Failure = code
			case <-ctx.Done():
				answer.Failure = ship.TooSlow
			}
			if asked.Err() != nil {
				return
			}
			if answer.Failure != "" {
				opts.Log("pulls: %s", answer.Failure)
			}
			say(answer)
		})
	}
	all.Wait()
}

// readPulls is one project's list, or the code that says why not.
func readPulls(ctx context.Context, opts Options, project string) (pulls []ship.OpenPull, more bool, code string) {
	ctx, cancel := context.WithTimeout(ctx, pullsEach)
	defer cancel()
	folder, linked := linkedFolder(opts.Home, project)
	if !linked {
		return nil, false, "not-linked"
	}
	path, err := opts.Gh()
	if err != nil {
		return nil, false, ship.GhMissing
	}
	gh := ship.Gh{Path: path}
	repo, failure := gh.IssuesRepo(ctx, folder)
	if failure == nil {
		pulls, more, failure = gh.OpenPulls(ctx, folder, repo)
	}
	switch {
	case failure == nil:
		return pulls, more, ""
	case ctx.Err() != nil:
		// Git or gh was stopped: whatever it seemed to say is not why.
		return nil, false, ship.TooSlow
	case failure.RateLimited():
		return nil, false, "rate-limited"
	}
	switch failure.Code {
	case ship.NotOnGitHub, ship.GhSignedOut, ship.NoAccess:
		return nil, false, failure.Code
	}
	return nil, false, ship.Failed
}
