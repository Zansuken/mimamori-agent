//go:build windows

package drive

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Pi ends by itself when it is stopped, and leaves what Git Bash started, whose parent is gone: a command of its own or
// of a subagent (MIM-210). Stop ends that too.
func TestStoppingAPiTurnEndsWhatItLeftBehind(t *testing.T) {
	s := newPiSetup(t)
	pidFile := filepath.Join(t.TempDir(), "sleeper.pid")
	t.Setenv("MIMA_FAKE_PID", pidFile)
	s.startPi("orphan", "ask")
	var pid int
	waitFor(t, func() bool {
		raw, _ := os.ReadFile(pidFile)
		n, _ := fmt.Sscan(string(raw), &pid)
		return n == 1
	})
	s.m.Stop(id)
	if e := lastOf(s.waitTurns(id, 1)); e.Status != StatusStopped {
		t.Errorf("turn %+v", e)
	}
	waitFor(t, func() bool { return !alive(pid) })
}
