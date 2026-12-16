//go:build windows

package drive

import "syscall"

// alive tells whether the process still runs.
func alive(pid int) bool {
	const synchronize = 0x00100000
	handle, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	event, _ := syscall.WaitForSingleObject(handle, 0)
	return event == syscall.WAIT_TIMEOUT
}
