//go:build !windows

package detach

import "syscall"

// A new session: the child leaves the hook's process group, so a tool that ends the group after the hook leaves it be.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
