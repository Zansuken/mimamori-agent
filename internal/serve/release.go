package serve

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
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
	// after runs fn once d has passed (time.AfterFunc); a test replaces it.
	after func(d time.Duration, fn func())
	// ctx is the daemon's, not a connection's: an update must not end with a channel that was lost.
	ctx     context.Context
	current string

	mu      sync.Mutex
	running bool
	last    time.Time
	// told is the release the room named last, which a retry goes after; retrying says one is already waiting.
	told     string
	retrying bool
}

// offer is called when the room names a release. It starts an update, off the channel's loop, unless this mima is at that
// release or past it, one runs, or one was tried less than update.RetryForced ago, failed or not.
func (f *follower) offer(version string) {
	if f.update == nil {
		return
	}
	f.mu.Lock()
	f.told = version
	f.mu.Unlock()
	f.try(version)
}

func (f *follower) try(version string) {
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
	} else if err == nil && res.To != "" && !update.Older(res.To, f.told) {
		// Another process had installed it already: nothing to wait for.
		f.current = f.told
	}
	busy := errors.Is(err, update.ErrBusy)
	if busy {
		// Another process is swapping the file: nothing was tried, the next message looks again.
		f.last = time.Time{}
	}
	again := update.Older(f.current, f.told) && !f.retrying && f.ctx.Err() == nil
	if again {
		f.retrying = true
	}
	f.mu.Unlock()
	// The release may be named before its files are published, or the file busy: the daemon goes on by itself, not at the
	// room's next message, which is half an hour away.
	if again {
		f.after(update.RetryForced, f.retry)
	}
	if busy {
		f.log("update: another update is running")
		return
	}
	st := state.Load(f.home)
	st.Update = &state.Update{CheckedAt: at.UTC(), From: res.From, To: res.To, Updated: res.Updated}
	if err != nil {
		st.Update.Error = pathless.Bare(err).Error()
		if res.To != "" {
			f.log("update to %s failed: %v", res.To, pathless.Bare(err))
		} else {
			f.log("update failed: %v", pathless.Bare(err))
		}
	} else if res.Updated {
		f.log("updated from %s to %s: starting again between turns", res.From, res.To)
	}
	_ = state.Save(f.home, st)
}

// retry is the daemon's own second look at the release it was last told.
func (f *follower) retry() {
	f.mu.Lock()
	f.retrying = false
	version := f.told
	f.mu.Unlock()
	f.try(version)
}

func afterFunc(d time.Duration, fn func()) { time.AfterFunc(d, fn) }
