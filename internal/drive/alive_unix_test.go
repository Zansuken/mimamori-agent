//go:build !windows

package drive

import "syscall"

// alive tells whether the process still runs.
func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
