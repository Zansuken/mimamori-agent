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

// groupAlive says whether a process of the group that a turn's process led is still there, that one aside once it ended.
func groupAlive(pid int) bool { return syscall.Kill(-pid, 0) == nil }

// afterStart has nothing to do: the process group already holds what the process starts.
func afterStart(*exec.Cmd) {}

// hold has nothing to keep: a stopped Pi ends what it started.
func hold(*exec.Cmd) func(end bool) { return func(bool) {} }

// release has nothing to let go of.
func release(*exec.Cmd) {}
