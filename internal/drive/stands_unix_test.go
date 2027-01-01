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

// The id of a group that is gone may be given to another program, which is not the thread's.
func TestAnotherProgramsGroupIsNotTold(t *testing.T) {
	s := newSetup(t)
	th := &thread{id: id}
	cmd := exec.Command("sleep", "60")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	// The thread's own group had that id, and ended.
	th.left.groups = []int{cmd.Process.Pid}
	if text := s.m.stands(th, s.folder); text != "" {
		t.Errorf("told %q", text)
	}
}

// A group that ended is forgotten as a turn starts and ends, before its id can come back.
func TestAGroupThatEndedIsForgotten(t *testing.T) {
	s := newSetup(t)
	gone := exec.Command("true")
	detach(gone)
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	left := &s.m.threads[id].left
	note := func() {
		left.mu.Lock()
		defer left.mu.Unlock()
		left.groups = []int{gone.Process.Pid}
	}
	noted := func() int {
		left.mu.Lock()
		defer left.mu.Unlock()
		return len(left.groups)
	}
	note()
	s.m.SendOnce("", id, "sleep", "default", "ask")
	s.until("forgotten at the start", func() bool { return noted() == 0 })
	note()
	s.m.Stop(id)
	s.quiet(id)
	s.until("forgotten at the end", func() bool { return noted() == 0 })
}
