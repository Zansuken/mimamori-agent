package changes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// turns lets one at a time through, by name.
type turns struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// removals are the worktrees being removed, by repository.
var removals turns

// take waits for the name's turn until ctx ends. done gives it to the next.
func (t *turns) take(ctx context.Context, name string) (done func(), err error) {
	t.mu.Lock()
	if t.held == nil {
		t.held = map[string]chan struct{}{}
	}
	turn, ok := t.held[name]
	if !ok {
		turn = make(chan struct{}, 1)
		t.held[name] = turn
	}
	t.mu.Unlock()
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// commonDir is the repository's own folder, the same for all its worktrees.
func commonDir(ctx context.Context, dir string) (string, error) {
	common, err := output(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSpace(common), err
}

// RemoveWorktree removes the worktree at dir, never by force; its branch stays, and so does what its links lead to: Git's
// own removal empties it, so they go first, each alone. That own, mima's own folder, is behind one is no change. Those of
// one repository go one after the other: Git fails a removal that meets another's half-removed one. ctx bounds the wait for
// its turn; within bounds the last look and then Git's removal, each, which ctx never cuts short: half removed, it would
// look like unsaved work.
func RemoveWorktree(ctx context.Context, dir, own string, within time.Duration) error {
	common, err := commonDir(ctx, dir)
	if err != nil {
		return err
	}
	done, err := removals.take(ctx, common)
	if err != nil {
		return err
	}
	defer done()
	links, err := linksIn(dir)
	if err != nil {
		return err
	}
	if len(links) > 0 {
		// It may have changed while it waited.
		looking, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
		defer cancel()
		if err := removable(looking, dir, own, links); err != nil {
			return err
		}
		if err := unlink(dir, links); err != nil {
			return err
		}
	}
	// Its time starts here: the links of a large node_modules take some.
	removing, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
	defer cancel()
	// Nobody clicked for it, and Git looks at the files first: it runs no program that the repository's settings name
	// (decision 0113). A file under a filter that is then off and that Git sees touched keeps the worktree, as a change.
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g, err := Unasked(removing, dir, filepath.Join(tmp, "no-hooks"), nil)
	if err != nil {
		return err
	}
	// From the repository: a folder that is some process's own can't be removed on Windows.
	_, err = output(removing, common, g.Env(), "worktree", "remove", dir)
	return err
}
