package changes

import (
	"context"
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

// RemoveWorktree removes the worktree at dir, never by force; its branch stays, and so does what its links lead to. The
// caller found it Settled, or Clean. Those of one repository go one after the other: Git fails a removal that meets
// another's half-removed one. ctx bounds the wait for its turn, within the removal itself, which ctx never cuts short:
// half removed, it would look like unsaved work.
func RemoveWorktree(ctx context.Context, dir string, within time.Duration) error {
	common, err := commonDir(ctx, dir)
	if err != nil {
		return err
	}
	done, err := removals.take(ctx, common)
	if err != nil {
		return err
	}
	defer done()
	removing, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
	defer cancel()
	if err := unlink(dir); err != nil {
		return err
	}
	// From the repository: a folder that is some process's own can't be removed on Windows.
	_, err = output(removing, common, nil, "worktree", "remove", dir)
	return err
}
