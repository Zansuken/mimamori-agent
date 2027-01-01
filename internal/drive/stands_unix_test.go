//go:build !windows

package drive

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// A server an agent left running is told of while it is there, and no longer once it is gone.
func TestWhatATurnLeftRunningIsTold(t *testing.T) {
	s := newSetup(t)
	th := &thread{id: id}
	leave := func(line string) int {
		cmd := exec.Command("sh", "-c", line)
		detach(cmd)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		th.left.processEnded(cmd.Process.Pid)
		return cmd.Process.Pid
	}
	leave("true")
	if text := s.m.stands(th, s.folder); text != "" {
		t.Errorf("nothing was left, told %q", text)
	}
	group := leave("sleep 60 >/dev/null 2>&1 &")
	if text := s.m.stands(th, s.folder); !strings.Contains(text, "is still running on this computer") {
		t.Errorf("told %q", text)
	}
	_ = syscall.Kill(-group, syscall.SIGKILL)
	s.until("gone", func() bool { return !groupAlive(group) })
	if text := s.m.stands(th, s.folder); text != "" {
		t.Errorf("it is gone, told %q", text)
	}
}
