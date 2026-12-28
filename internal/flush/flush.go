// Package flush is `mima flush`: the background sender that `mima hook` starts. It holds the spool's lock, sends
// what the hooks queued in batches, waits out network failures, and exits once the spool is empty.
package flush

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/send"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/update"
	"github.com/Zansuken/mimamori-agent/internal/usage"
)

const (
	// MaxAge: an older event is dropped, never sent. The server ignores them too.
	MaxAge = 10 * time.Minute
	// BatchSize is the most events one request carries (packages/protocol, MAX_BATCH).
	BatchSize = 100
	// MaxBackoff bounds the wait between two attempts while the server cannot be reached.
	MaxBackoff = 30 * time.Second
	// RefreshAfter: with nothing queued and no answer from the server for this long, flush posts an empty batch, to learn
	// the team's choices and report the folder count (MIM-38). The hook starts flush for it only on a machine that sends
	// nothing because the team wants declared folders.
	RefreshAfter = 10 * time.Minute
	// UpdateTimeout bounds a self-update, below the spool lock's StaleAfter so no other sender takes over meanwhile.
	UpdateTimeout = 45 * time.Second
	// RefreshRetry: after a failed plugin refresh, flush tries again this long after (MIM-52).
	RefreshRetry = time.Hour
	// RefreshTimeout bounds a plugin refresh: `claude plugin update` and the editor's install can take a while.
	RefreshTimeout = 3 * time.Minute
)

// Clock is the time flush runs on. Tests pass a fake one.
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// RealClock is the machine's clock.
type RealClock struct{}

// Now is the current time.
func (RealClock) Now() time.Time { return time.Now() }

// Sleep waits d, or less if ctx ends.
func (RealClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Options are what `mima flush` runs with.
type Options struct {
	Home   string
	Client *http.Client
	Clock  Clock
	// Current is the running mima's version (MIM-51).
	Current string
	// Update, when set, replaces mima with its latest release (update.Run). Flush calls it once update.Due says so: at
	// most once a day, at once below the server's minimum version. Nil for a development build or when the machine
	// turned self-update off (MIMA_NO_AUTO_UPDATE).
	Update func(ctx context.Context) (update.Result, error)
	// UpdateEvery is how often Update is due; update.CheckEvery when zero, update.CloudCheckEvery in a Claude Code cloud
	// session (MIM-59).
	UpdateEvery time.Duration
	// Refresh, when set, brings the plugins already installed up to date with this mima (install.Refresh, MIM-52).
	// Flush calls it once per version, after the spool lock is released. Nil for a development build.
	Refresh func(ctx context.Context) ([]string, error)
}

var errUnlinked = errors.New("unlinked")

// Run sends the spool until it is empty. It returns at once when another sender holds the lock.
func Run(ctx context.Context, opts Options) error {
	dir := spool.Dir(opts.Home)
	for {
		lock, ok, err := spool.TryLock(dir, opts.Clock.Now())
		if err != nil || !ok {
			return err
		}
		err = drain(ctx, opts, dir, lock)
		if err == nil {
			sendChat(ctx, opts)
			sendUsage(ctx, opts)
			selfUpdate(ctx, opts, lock)
		}
		_ = lock.Release()
		if err != nil {
			return err
		}
		// A hook that queued its event after the spool was found empty, but before the release, saw the lock held and
		// started no sender: look once more.
		if spool.Count(dir) == 0 {
			refreshPlugins(ctx, opts)
			return nil
		}
	}
}

type sender struct {
	opts  Options
	dir   string
	lock  *spool.Lock
	creds credentials.Credentials
}

func drain(ctx context.Context, opts Options, dir string, lock *spool.Lock) error {
	creds, err := credentials.Load(opts.Home)
	if err != nil || state.Load(opts.Home).Unlinked(*creds) {
		// Not linked, or the server said the machine is unlinked: nothing queued can be sent.
		return spool.Drop(dir)
	}
	s := sender{opts: opts, dir: dir, lock: lock, creds: *creds}
	for first := true; ; first = false {
		files, err := spool.Take(dir)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			if first {
				s.refresh(ctx)
			}
			return nil
		}
		for _, path := range files {
			err := s.sendFile(ctx, path)
			if errors.Is(err, errUnlinked) {
				return spool.Drop(dir)
			}
			if err != nil {
				return err
			}
		}
	}
}

// sendFile sends a file taken from the queue, then removes it. A line a hook wrote after the file was taken is read
// on the way.
func (s *sender) sendFile(ctx context.Context, path string) error {
	var offset int64
	for {
		lines, next, err := spool.ReadFrom(path, offset)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return spool.Remove(path)
		}
		offset = next
		events := parse(lines)
		for start := 0; start < len(events); start += BatchSize {
			if err := s.sendBatch(ctx, events[start:min(start+BatchSize, len(events))]); err != nil {
				return err
			}
		}
	}
}

func (s *sender) sendBatch(ctx context.Context, batch []event.Event) error {
	backoff := time.Second
	for {
		now := s.opts.Clock.Now()
		batch = fresh(batch, now)
		if len(batch) == 0 {
			return nil
		}
		if err := s.lock.Refresh(now); err != nil {
			return err
		}
		result, reply := send.BatchReply(ctx, s.opts.Client, s.creds, batch, len(folders.Load(s.opts.Home)))
		s.record(now, result, len(batch), reply)
		switch result {
		case send.Accepted, send.Invalid:
			return nil
		case send.Unlinked:
			return errUnlinked
		}
		if err := s.opts.Clock.Sleep(ctx, backoff); err != nil {
			return err
		}
		backoff = min(2*backoff, MaxBackoff)
	}
}

// refresh posts an empty batch when the server has not answered for RefreshAfter: a machine that queues nothing still
// learns the team's choices. One attempt: the next hook tries again.
func (s *sender) refresh(ctx context.Context) {
	now := s.opts.Clock.Now()
	if last := state.Load(s.opts.Home).LastSend; last != nil && now.Sub(last.At) < RefreshAfter {
		return
	}
	result, reply := send.BatchReply(ctx, s.opts.Client, s.creds, nil, len(folders.Load(s.opts.Home)))
	s.record(now, result, 0, reply)
}

func (s *sender) record(now time.Time, result send.Result, events int, reply send.Reply) {
	st := state.Load(s.opts.Home)
	st.LastSend = &state.Send{At: now.UTC(), Result: result.Code(), Events: events}
	if reply.Chat != nil {
		st.Chat = *reply.Chat
		if !st.Chat {
			chat.Forget(s.opts.Home)
		}
	}
	if reply.Agent != nil {
		st.MinVersion = reply.Agent.MinVersion
		st.LatestVersion = reply.Agent.LatestVersion
	}
	if reply.Scope != nil {
		st.Scope = reply.Scope
		if !st.UsageAllowed() {
			usage.Forget(s.opts.Home)
		}
	}
	if result == send.Unlinked {
		id := s.creds.MachineID
		st.UnlinkedMachine = &id
	}
	_ = state.Save(s.opts.Home, st)
}

// sendChat posts what is new in the shared chat's transcripts, once the events are sent (decision 0027). It runs while
// flush holds the lock, so one sender reads the notes at a time.
func sendChat(ctx context.Context, opts Options) {
	st := state.Load(opts.Home)
	if !st.Chat {
		return
	}
	creds, err := credentials.Load(opts.Home)
	if err != nil || st.Unlinked(*creds) {
		return
	}
	switch chat.Send(ctx, opts.Client, opts.Home, *creds, opts.Clock.Now()) {
	case chat.Off:
		st = state.Load(opts.Home)
		st.Chat = false
		_ = state.Save(opts.Home, st)
	case chat.Unlinked:
		st = state.Load(opts.Home)
		id := creds.MachineID
		st.UnlinkedMachine = &id
		_ = state.Save(opts.Home, st)
	}
}

// sendUsage posts what is new in the noted transcripts' usage, once the events are sent (decision 0042, MIM-40). It
// reads nothing unless the server said the team's Usage is on.
func sendUsage(ctx context.Context, opts Options) {
	st := state.Load(opts.Home)
	if !st.UsageAllowed() {
		return
	}
	creds, err := credentials.Load(opts.Home)
	if err != nil || st.Unlinked(*creds) {
		return
	}
	switch usage.Send(ctx, opts.Client, opts.Home, *creds, opts.Clock.Now()) {
	case usage.Off:
		st = state.Load(opts.Home)
		if st.Scope != nil {
			st.Scope.Usage = false
		}
		_ = state.Save(opts.Home, st)
	case usage.Unlinked:
		st = state.Load(opts.Home)
		id := creds.MachineID
		st.UnlinkedMachine = &id
		_ = state.Save(opts.Home, st)
	}
}

// selfUpdate replaces mima with its latest release when update.Due says it is time (MIM-51, decision 0051), and notes
// the attempt in state.json for `mima status` and the next check.
func selfUpdate(ctx context.Context, opts Options, lock *spool.Lock) {
	if opts.Update == nil {
		return
	}
	st := state.Load(opts.Home)
	var checkedAt time.Time
	failed := false
	if st.Update != nil {
		checkedAt, failed = st.Update.CheckedAt, st.Update.Error != ""
	}
	now := opts.Clock.Now()
	every := opts.UpdateEvery
	if every == 0 {
		every = update.CheckEvery
	}
	if !update.Due(now, checkedAt, failed, opts.Current, st.MinVersion, st.LatestVersion, every) || lock.Refresh(now) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, UpdateTimeout)
	defer cancel()
	res, err := opts.Update(ctx)
	if errors.Is(err, update.ErrBusy) {
		// `mima serve` or `mima update` is swapping the file (MIM-219, decision 0124): nothing was checked, so the next
		// flush looks again.
		return
	}
	st = state.Load(opts.Home)
	st.Update = &state.Update{CheckedAt: now.UTC(), From: res.From, To: res.To, Updated: res.Updated}
	switch {
	case err != nil:
		st.Update.Error = err.Error()
	case !res.Updated && update.Older(opts.Current, st.MinVersion):
		// The server raised its minimum before that release was published (MIM-68): wait update.RetryForced, as after
		// a failure, rather than ask GitHub on every flush.
		st.Update.Error = st.MinVersion + " is not published yet"
	}
	_ = state.Save(opts.Home, st)
}

// refreshPlugins brings the installed plugins up to date with this mima, once per version (MIM-52): after a self-update,
// `mima update` or the install line, the hooks and the editor extension follow the binary. A failure is retried after
// RefreshRetry. It runs without the spool lock, which a slow `claude plugin update` would outlast; the "running" note
// keeps a second sender from starting it meanwhile.
func refreshPlugins(ctx context.Context, opts Options) {
	if opts.Refresh == nil {
		return
	}
	now := opts.Clock.Now()
	st := state.Load(opts.Home)
	if p := st.Plugins; p != nil && p.Version == opts.Current && (p.Error == "" || now.Sub(p.At) < RefreshRetry) {
		return
	}
	st.Plugins = &state.Plugins{Version: opts.Current, At: now.UTC(), Error: "running"}
	if state.Save(opts.Home, st) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, RefreshTimeout)
	defer cancel()
	refreshed, err := opts.Refresh(ctx)
	st = state.Load(opts.Home)
	st.Plugins = &state.Plugins{Version: opts.Current, At: now.UTC(), Refreshed: refreshed}
	if err != nil {
		st.Plugins.Error = err.Error()
	}
	_ = state.Save(opts.Home, st)
}

// parse reads the queued events. A line that is not an event is skipped: the server would refuse the whole batch.
func parse(lines [][]byte) []event.Event {
	events := make([]event.Event, 0, len(lines))
	for _, line := range lines {
		var ev event.Event
		if json.Unmarshal(line, &ev) == nil {
			events = append(events, ev)
		}
	}
	return events
}

// fresh keeps the events at most MaxAge old.
func fresh(events []event.Event, now time.Time) []event.Event {
	kept := events[:0:0]
	for _, ev := range events {
		at, err := time.Parse(time.RFC3339Nano, ev.At)
		if err == nil && now.Sub(at) <= MaxAge {
			kept = append(kept, ev)
		}
	}
	return kept
}
