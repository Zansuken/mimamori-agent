//go:build windows

package drive

import (
	"os/exec"
	"strconv"
	"sync"
	"syscall"
)

// createNoWindow keeps a console program started by the background service from opening a window.
const createNoWindow = 0x08000000

// detach starts the process without a console window.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	createJobObject          = kernel32.NewProc("CreateJobObjectW")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	terminateJobObject       = kernel32.NewProc("TerminateJobObject")

	// jobs holds each running turn's job object by its process id.
	jobs sync.Map
)

const (
	processSetQuota  = 0x0100
	processTerminate = 0x0001
)

// afterStart puts the turn's process in a job object of its own. Whatever it starts afterwards joins the job, even
// through Git Bash's own processes, whose parents taskkill /T cannot follow (found in the running app: a `sleep`
// outlived its stopped turn). Best effort: without a job, killTree falls back to taskkill.
func afterStart(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	job, _, _ := createJobObject.Call(0, 0)
	if job == 0 {
		return
	}
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return
	}
	defer func() { _ = syscall.CloseHandle(process) }()
	if ok, _, _ := assignProcessToJobObject.Call(job, uintptr(process)); ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return
	}
	jobs.Store(cmd.Process.Pid, syscall.Handle(job))
}

// groupAlive can't tell here: a turn's job is let go with its process, and nothing is said of what it left.
func groupAlive(int) bool { return false }

// release lets go of the turn's job once its process has ended. What it left running keeps running, as it would have
// without a job: only Stop ends it.
func release(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if job, ok := jobs.LoadAndDelete(cmd.Process.Pid); ok {
		_ = syscall.CloseHandle(job.(syscall.Handle))
	}
}

// hold keeps the turn's job past the end of its process. What it returns lets it go, once what the turn left running is
// ended if asked: a Pi that ends by itself when stopped leaves Git Bash's own processes behind.
func hold(cmd *exec.Cmd) func(end bool) {
	job, ok := jobs.Load(cmd.Process.Pid)
	self, err := syscall.GetCurrentProcess()
	if !ok || err != nil {
		return func(bool) {}
	}
	var held syscall.Handle
	if syscall.DuplicateHandle(self, job.(syscall.Handle), self, &held, 0, false, syscall.DUPLICATE_SAME_ACCESS) != nil {
		return func(bool) {}
	}
	return func(end bool) {
		if end {
			_, _, _ = terminateJobObject.Call(uintptr(held), 1)
		}
		_ = syscall.CloseHandle(held)
	}
}

// killTree ends the process and everything it started: its job object, then taskkill /T /F for anything outside it.
func killTree(cmd *exec.Cmd, _ <-chan struct{}) {
	if cmd.Process == nil {
		return
	}
	if job, ok := jobs.Load(cmd.Process.Pid); ok {
		_, _, _ = terminateJobObject.Call(uintptr(job.(syscall.Handle)), 1)
	}
	taskkill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	detach(taskkill)
	if taskkill.Run() != nil {
		_ = cmd.Process.Kill()
	}
}
