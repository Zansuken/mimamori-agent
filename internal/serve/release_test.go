package serve

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// MIM-219, decision 0124: the room names the latest release, and the daemon updates itself to it.

func TestAReleaseMessageIsRead(t *testing.T) {
	c, err := ParseCommand(`{"type":"release","version":"0.1.35"}`)
	if err != nil || c.Type != "release" || c.Release != "0.1.35" {
		t.Fatalf("command = %+v, %v", c, err)
	}
	for _, bad := range []string{
		`{"type":"release"}`,
		`{"type":"release","version":"dev"}`,
		`{"type":"release","version":"latest"}`,
		`{"type":"release","version":"0.1.35","url":"https://example.test"}`,
		`{"type":"release","version":7}`,
	} {
		if _, err := ParseCommand(bad); err == nil || errors.Is(err, ErrUnknownCommand) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

// What a daemon of 0.1.34 or older does with the message: it knows no such type, and ignores it, as for any message of
// a newer server. The old ParseCommand is stood for by a type this one does not know.
func TestAnOlderDaemonIgnoresAMessageTypeItDoesNotKnow(t *testing.T) {
	if _, err := ParseCommand(`{"type":"from-a-newer-server","version":"0.9.9"}`); !errors.Is(err, ErrUnknownCommand) {
		t.Fatalf("err = %v", err)
	}
}

func releaseHarness(t *testing.T, version string, update func(context.Context) (update.Result, error)) (*harness, *fakeConn) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.version = version
	h.update = update
	conn := newFakeConn()
	h.next = func(int) (Conn, int, error) { return conn, 0, nil }
	return h, conn
}

func TestADaemonBelowTheLatestReleaseUpdatesOnce(t *testing.T) {
	var calls atomic.Int32
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		calls.Add(1)
		return update.Result{From: "0.1.30", To: "0.1.35", Updated: true}, nil
	})
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { return calls.Load() == 1 && state.Load(h.home).Update != nil })
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d updates for two messages of the same release", n)
	}
	st := state.Load(h.home)
	if st.Update == nil || !st.Update.Updated || st.Update.To != "0.1.35" || st.Update.Error != "" {
		t.Errorf("state = %+v", st.Update)
	}
}

func TestADaemonAtTheLatestReleaseOrAheadDoesNotUpdate(t *testing.T) {
	for _, version := range []string{"0.1.35", "0.1.36", "dev"} {
		t.Run(version, func(t *testing.T) {
			var calls atomic.Int32
			h, conn := releaseHarness(t, version, func(context.Context) (update.Result, error) {
				calls.Add(1)
				return update.Result{}, nil
			})
			go func() {
				h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
				conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
				// A ping after it is answered once the message is read.
				h.waitFor(func() bool { return countPrefix(conn.wrote(), "ping") >= 2 })
				conn.reads <- readResult{err: errors.New("network gone")}
			}()
			if err := h.run(); err != nil {
				t.Fatal(err)
			}
			if n := calls.Load(); n != 0 {
				t.Errorf("%d updates", n)
			}
		})
	}
}

func TestADaemonWithNoUpdateOptionNeverUpdates(t *testing.T) {
	// A development build or MIMA_NO_AUTO_UPDATE: main gives it no Update.
	h, conn := releaseHarness(t, "0.1.30", nil)
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { return countPrefix(conn.wrote(), "ping") >= 2 })
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if st := state.Load(h.home); st.Update != nil {
		t.Errorf("state = %+v", st.Update)
	}
}

func TestAFailedUpdateIsNotedAndTriedAgainAtTheNextMessage(t *testing.T) {
	var calls atomic.Int32
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		if calls.Add(1) == 1 {
			return update.Result{From: "0.1.30", To: "0.1.35"}, errors.New("checksums.txt is not signed by Mimamori")
		}
		return update.Result{From: "0.1.30", To: "0.1.35", Updated: true}, nil
	})
	now := time.Now()
	h.now = func() time.Time { return now }
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { u := state.Load(h.home).Update; return u != nil && u.Error != "" })
		// Within the retry delay: not again. Past it: again.
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { return countPrefix(conn.wrote(), "ping") >= 3 })
		if n := calls.Load(); n != 1 {
			t.Errorf("tried again after %d calls, too soon", n)
		}
		now = now.Add(update.RetryForced + time.Second)
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { u := state.Load(h.home).Update; return calls.Load() == 2 && u != nil && u.Updated })
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}

func TestAnUpdateHeldByAnotherProcessLeavesNoNoteAndIsTriedAgain(t *testing.T) {
	var calls atomic.Int32
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		if calls.Add(1) == 1 {
			return update.Result{From: "0.1.30"}, update.ErrBusy
		}
		return update.Result{From: "0.1.30", To: "0.1.35", Updated: true}, nil
	})
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { return calls.Load() == 1 })
		// Busy is no attempt: the next message tries at once.
		time.Sleep(50 * time.Millisecond)
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { u := state.Load(h.home).Update; return calls.Load() == 2 && u != nil && u.Updated })
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}

// The room's next message is half an hour away: a try that failed, or found the release not published yet, is made again
// by the daemon after update.RetryForced, with the release it was last told, until it works.
func TestTheDaemonTriesAgainByItselfUntilTheReleaseIsInstalled(t *testing.T) {
	var calls atomic.Int32
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		switch calls.Add(1) {
		case 1:
			// GitHub's latest still points at the old tag: nothing newer found.
			return update.Result{From: "0.1.30", To: "0.1.30"}, nil
		case 2:
			return update.Result{From: "0.1.30"}, errors.New("checksums.txt: 404")
		}
		return update.Result{From: "0.1.30", To: "0.1.35", Updated: true}, nil
	})
	now := time.Now()
	h.now = func() time.Time { return now }
	var mu sync.Mutex
	var waits []time.Duration
	var next []func()
	h.after = func(d time.Duration, fn func()) {
		mu.Lock()
		defer mu.Unlock()
		waits = append(waits, d)
		next = append(next, fn)
	}
	scheduled := func(n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return len(next) == n }
	}
	fire := func() {
		mu.Lock()
		fn := next[len(next)-1]
		mu.Unlock()
		now = now.Add(update.RetryForced)
		fn()
	}
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(scheduled(1))
		fire()
		h.waitFor(func() bool { return calls.Load() == 2 })
		h.waitFor(scheduled(2))
		fire()
		h.waitFor(func() bool { u := state.Load(h.home).Update; return calls.Load() == 3 && u != nil && u.Updated })
		// Installed: nothing waits for it anymore.
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		if len(next) != 2 {
			t.Errorf("%d retries scheduled, want 2", len(next))
		}
		for _, d := range waits {
			if d != update.RetryForced {
				t.Errorf("retry after %v", d)
			}
		}
		mu.Unlock()
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}

func TestAFailedUpdateWithNoReleaseNumberLogsNoEmptyVersion(t *testing.T) {
	var lines []string
	var mu sync.Mutex
	var calls atomic.Int32
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		calls.Add(1)
		return update.Result{From: "0.1.30"}, errors.New("no latest release (404)")
	})
	h.after = func(time.Duration, func()) {}
	h.log = func(line string) { mu.Lock(); lines = append(lines, line); mu.Unlock() }
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { u := state.Load(h.home).Update; return calls.Load() == 1 && u != nil && u.Error != "" })
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, line := range lines {
		if strings.Contains(line, "update to  failed") || strings.Contains(line, "  ") {
			t.Errorf("log line %q", line)
		}
	}
	if !slices.Contains(lines, "update failed: no latest release (404)") {
		t.Errorf("lines = %q", lines)
	}
}
