//go:build windows

package cmdline

import (
	"os/exec"
	"syscall"
)

func alive(pid int) bool {
	process, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(process) }()
	state, _ := syscall.WaitForSingleObject(process, 0)
	return state == syscall.WAIT_TIMEOUT
}

func deaf() {}

// leave has a program ask to leave its parent's job and group.
func leave(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
