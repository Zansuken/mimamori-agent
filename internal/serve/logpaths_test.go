package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// MIM-218: no error `mima serve` logs holds a full path.

func TestAFailedUpdateLogsItsReasonWithNoPath(t *testing.T) {
	const where = "/very/private/place/mima-new"
	var lines []string
	var mu sync.Mutex
	done := make(chan struct{}, 1)
	h, conn := releaseHarness(t, "0.1.30", func(context.Context) (update.Result, error) {
		return update.Result{From: "0.1.30", To: "0.1.35"}, &os.LinkError{Op: "rename", Old: where, New: where + ".bak", Err: syscall.EACCES}
	})
	h.after = func(time.Duration, func()) {}
	h.log = func(line string) { mu.Lock(); lines = append(lines, line); mu.Unlock() }
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"release","version":"0.1.35"}`}
		h.waitFor(func() bool { u := state.Load(h.home).Update; return u != nil && u.Error != "" })
		done <- struct{}{}
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	<-done
	mu.Lock()
	defer mu.Unlock()
	failed := false
	for _, line := range lines {
		if strings.Contains(line, "private") || strings.Contains(line, "mima-new") {
			t.Errorf("a path is logged: %q", line)
		}
		failed = failed || strings.HasPrefix(line, "update to 0.1.35 failed: rename: ")
	}
	if !failed {
		t.Errorf("no line says why: %q", lines)
	}
	if u := state.Load(h.home).Update; u == nil || strings.Contains(u.Error, "private") {
		t.Errorf("the state keeps a path: %+v", u)
	}
}

func TestLinksThatCannotBeKeptAreLoggedWithNoPath(t *testing.T) {
	var lines []string
	var mu sync.Mutex
	h, conn := releaseHarness(t, "0.1.30", nil)
	h.log = func(line string) { mu.Lock(); lines = append(lines, line); mu.Unlock() }
	// A folder where the file goes: the rename fails, and the system's error names both paths.
	blocker := LinksPath(h.home)
	if err := os.MkdirAll(filepath.Join(blocker, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	go func() {
		h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"hello"`) == 1 })
		conn.reads <- readResult{text: `{"type":"links","links":[{"project":"p1","path":"~/code/api"}]}`}
		h.waitFor(func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, line := range lines {
				if strings.HasPrefix(line, "could not keep the links") {
					return true
				}
			}
			return false
		})
		conn.reads <- readResult{err: errors.New("network gone")}
	}()
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, line := range lines {
		if strings.HasPrefix(line, "could not keep the links") {
			if strings.Contains(line, h.home) || strings.ContainsAny(line, `/\`) {
				t.Errorf("a path is logged: %q", line)
			}
			return
		}
	}
	t.Errorf("no line: %q", lines)
}
