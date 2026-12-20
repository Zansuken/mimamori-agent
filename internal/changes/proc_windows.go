package changes

import (
	"os/exec"
	"syscall"
)

// quiet keeps git from opening a console window.
func quiet(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
