//go:build !windows

package cmdline

import (
	"os/exec"
	"os/signal"
	"slices"
	"syscall"
	"testing"
)

func alive(pid int) bool {
	_, ok := startOf(pid)
	return ok
}

func deaf() { signal.Ignore(syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP) }

// leave has a program start in a session of its own.
func leave(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func TestWhoIsTheCommands(t *testing.T) {
	all := []proc{
		{pid: 1, ppid: 0, group: 1, session: 1, start: "0"},
		{pid: 10, ppid: 1, group: 10, session: 10, start: "a"},
		{pid: 11, ppid: 10, group: 11, session: 10, start: "b"},
		// Its parent ended, in the session of one that is known.
		{pid: 12, ppid: 1, group: 12, session: 10, start: "c"},
		// It left with a session of its own, and has a child.
		{pid: 13, ppid: 11, group: 13, session: 13, start: "d"},
		{pid: 14, ppid: 13, group: 14, session: 13, start: "e"},
		// Another program's.
		{pid: 20, ppid: 1, group: 20, session: 20, start: "f"},
		{pid: 21, ppid: 20, group: 20, session: 20, start: "g"},
	}
	who := func(known map[int]string, root int) []int {
		var pids []int
		for pid := range belong(all, known, root) {
			pids = append(pids, pid)
		}
		slices.Sort(pids)
		return pids
	}
	if got := who(map[int]string{10: "a"}, 0); !slices.Equal(got, []int{10, 11, 12, 13, 14}) {
		t.Errorf("from its first process: %v", got)
	}
	if got := who(map[int]string{13: "d"}, 0); !slices.Equal(got, []int{13, 14}) {
		t.Errorf("from the one that left: %v", got)
	}
	if got := who(map[int]string{20: "an earlier one"}, 0); len(got) != 0 {
		t.Errorf("a number that is another's now: %v", got)
	}
	if got := who(map[int]string{}, 10); !slices.Equal(got, []int{10, 11, 12, 13, 14}) {
		t.Errorf("from its session: %v", got)
	}
}
