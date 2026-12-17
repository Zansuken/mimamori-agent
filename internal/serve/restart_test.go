package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The daemon's binary was replaced (MIM-91): it ends to start again on the new one.
func TestAReplacedBinaryEndsTheDaemon(t *testing.T) {
	h := newHarness(t, "mimr_one")
	var replaced atomic.Bool
	h.replaced = replaced.Load
	conn := newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			t.Error("reconnected on the old binary")
		}
		go func() {
			waitFor(t, func() bool { return countPrefix(conn.wrote(), ping) > 0 })
			replaced.Store(true)
		}()
		return conn, 0, nil
	}
	if err := h.run(); !errors.Is(err, ErrReplaced) {
		t.Fatalf("err = %v, want ErrReplaced", err)
	}
	if h.runner() != "mimr_one" {
		t.Error("the runner token is gone: the next daemon could not connect")
	}
}

// While Mimamori can't be reached too: a fix for the connection itself must be able to start.
func TestAReplacedBinaryEndsTheDaemonOffline(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.replaced = func() bool { return len(h.dials) > 0 }
	h.next = func(int) (Conn, int, error) { return nil, 0, errors.New("down") }
	if err := h.run(); !errors.Is(err, ErrReplaced) {
		t.Fatalf("err = %v, want ErrReplaced", err)
	}
	if len(h.dials) != 1 {
		t.Errorf("dials = %d", len(h.dials))
	}
}

// A wait before a reconnect lasts up to five minutes: an update does not wait for its end, offline or team locked.
func TestAReplacedBinaryEndsALongWait(t *testing.T) {
	for name, status := range map[string]int{"offline": 0, "locked": 403} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "mimr_one")
			var replaced atomic.Bool
			h.replaced = replaced.Load
			h.next = func(int) (Conn, int, error) { return nil, status, errors.New("down") }
			h.sleep = func(ctx context.Context, _ time.Duration) bool {
				replaced.Store(true)
				<-ctx.Done()
				return false
			}
			start := time.Now()
			if err := h.run(); !errors.Is(err, ErrReplaced) {
				t.Fatalf("err = %v, want ErrReplaced", err)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
		})
	}
}

func TestARunningTurnIsNotCutByAnUpdate(t *testing.T) {
	h := newHarness(t, "mimr_one")
	if err := os.MkdirAll(filepath.Join(h.home, "code", "api", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The turn lasts until the test lets it look for claude, which it does not find.
	started, finish := make(chan struct{}), make(chan struct{})
	h.claude = func() (string, error) {
		close(started)
		<-finish
		return "", errors.New("no claude in the tests")
	}
	var replaced, finished atomic.Bool
	h.replaced = replaced.Load
	conn := newFakeConn()
	h.next = func(int) (Conn, int, error) {
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"p1","path":"~/code/api"}]}`}
			conn.reads <- readResult{text: `{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","worktree":false,"prompt":"Fix it","model":"default","mode":"plan"}`}
			<-started
			replaced.Store(true)
			before := countPrefix(conn.wrote(), ping)
			waitFor(t, func() bool { return countPrefix(conn.wrote(), ping) >= before+3 })
			finished.Store(true)
			close(finish)
		}()
		return conn, 0, nil
	}
	if err := h.run(); !errors.Is(err, ErrReplaced) {
		t.Fatalf("err = %v, want ErrReplaced", err)
	}
	if !finished.Load() {
		t.Error("the daemon ended while a turn ran")
	}
	if n := countPrefix(conn.wrote(), `{"type":"thread-entry"`); n != 2 {
		t.Errorf("%d entries sent, want the prompt and the turn's end", n)
	}
}

func TestReplacedSeesANewFile(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "mima")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(exe, "one")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(exe, old, old); err != nil {
		t.Fatal(err)
	}
	replaced := Replaced(exe)
	if replaced() {
		t.Error("replaced at the start")
	}
	// As update.Swap does: the old one aside, then the new one in its place.
	if err := os.Rename(exe, exe+".bak"); err != nil {
		t.Fatal(err)
	}
	if replaced() {
		t.Error("replaced while there is no binary to start")
	}
	write(exe, "two")
	if !replaced() {
		t.Error("a new binary was not seen")
	}
	// A new version that does not start: the old one is put back.
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe+".bak", exe); err != nil {
		t.Fatal(err)
	}
	if replaced() {
		t.Error("the old binary, put back, counts as a new one")
	}
}

// Windows starts a task again only when asked to, and ignores that while the last run is not over.
func TestResumeRunsTheTaskOnceTheOldDaemonIsGone(t *testing.T) {
	var r ran
	s := service(t, "windows", &r, nil)
	// Two looks at the old daemon, one at nothing (the task is asked to run), then the new daemon.
	looks := []bool{true, true, false, true}
	running := func() bool {
		now := looks[0]
		if len(looks) > 1 {
			looks = looks[1:]
		}
		return now
	}
	if err := s.Resume(context.Background(), running, func(context.Context, time.Duration) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.calls, "\n"); got != "schtasks /Run /TN Mimamori serve" {
		t.Errorf("ran %q", got)
	}
}

func TestResumeAsksAgainThenGivesUp(t *testing.T) {
	var r ran
	s := service(t, "windows", &r, nil)
	err := s.Resume(context.Background(), func() bool { return false }, func(context.Context, time.Duration) bool { return true })
	if err == nil {
		t.Error("no error, with no daemon started")
	}
	if len(r.calls) != resumeTries {
		t.Errorf("asked %d times, want %d", len(r.calls), resumeTries)
	}
}
