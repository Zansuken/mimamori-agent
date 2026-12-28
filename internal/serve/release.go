package serve

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// The room names the latest release (MIM-219, decision 0124, packages/protocol commands.ts RunnerRelease): after each
// hello, then every half hour. A machine used only through Mimamori threads has no flush to learn it from.

// UpdateTimeout bounds an update the daemon starts, below update.LockStale so no other process takes the lock meanwhile.
const UpdateTimeout = 90 * time.Second

var releaseVersion = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}$`)

func parseRelease(text string) (Command, error) {
	var v struct {
		Type    string `json:"type"`
		Version string `json:"version"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !releaseVersion.MatchString(v.Version) {
		return Command{}, errors.New("not a release number")
	}
	return Command{Type: "release", Release: v.Version}, nil
}

// follower updates mima to the release the room names, one update at a time. The binary it swaps is found by the daemon's
// restart (decision 0074), which waits for no turn to run.
type follower struct {
	update func(ctx context.Context) (update.Result, error)
	home   string
	now    func() time.Time
	log    func(format string, args ...any)
	// ctx is the daemon's, not a connection's: an update must not end with a channel that was lost.
	ctx     context.Context
	current string

	mu      sync.Mutex
	running bool
	last    time.Time
}

// offer is called when the room names a release. It starts an update, off the channel's loop, unless this mima is at that
// release or past it, one runs, or one was tried less than update.RetryForced ago, failed or not.
func (f *follower) offer(version string) {
	if f.update == nil {
		return
	}
	f.mu.Lock()
	if !update.Older(f.current, version) {
		f.mu.Unlock()
		return
	}
	now := f.now()
	if f.running || now.Sub(f.last) < update.RetryForced {
		f.mu.Unlock()
		return
	}
	f.running, f.last = true, now
	f.mu.Unlock()
	go f.run(now)
}

func (f *follower) run(at time.Time) {
	ctx, cancel := context.WithTimeout(f.ctx, UpdateTimeout)
	defer cancel()
	res, err := f.update(ctx)
	f.mu.Lock()
	f.running = false
	if res.Updated {
		// This process still runs the old file until it starts again: it asks for no more.
		f.current = res.To
	}
	if errors.Is(err, update.ErrBusy) {
		// Another process is swapping the file: nothing was tried, the next message looks again.
		f.last = time.Time{}
	}
	f.mu.Unlock()
	if errors.Is(err, update.ErrBusy) {
		f.log("update: another update is running")
		return
	}
	st := state.Load(f.home)
	st.Update = &state.Update{CheckedAt: at.UTC(), From: res.From, To: res.To, Updated: res.Updated}
	if err != nil {
		st.Update.Error = err.Error()
		f.log("update to %s failed: %v", res.To, err)
	} else if res.Updated {
		f.log("updated from %s to %s: starting again between turns", res.From, res.To)
	}
	_ = state.Save(f.home, st)
}
