//go:build !windows

package drive

import (
	"os/exec"
	"syscall"
	"time"
)

// detach puts the process in a group of its own, so Stop reaches everything it started.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree interrupts the process group, then kills it if it has not ended within the grace.
func killTree(cmd *exec.Cmd, done <-chan struct{}) {
	if cmd.Process == nil {
		return
	}
	pgid := -cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGINT)
	select {
	case <-done:
	case <-time.After(stopGrace):
	}
	_ = syscall.Kill(pgid, syscall.SIGKILL)
}

// groupAlive says whether the group that a turn's process led still has a process, once that one has ended and was waited
// for. While a group has one, its id is given to no new process (POSIX): a process with that id means that the group
// ended, and that this one is another program's. Signal 0 reaches nothing: it only asks.
func groupAlive(pid int) bool {
	return syscall.Kill(pid, 0) == syscall.ESRCH && syscall.Kill(-pid, 0) == nil
}

// afterStart has nothing to do: the process group already holds what the process starts.
func afterStart(*exec.Cmd) {}

// hold has nothing to keep: a stopped Pi ends what it started.
func hold(*exec.Cmd) func(end bool) { return func(bool) {} }

// release has nothing to let go of.
func release(*exec.Cmd) {}
