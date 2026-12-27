package drive

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// keepPrivate keeps a folder for the member on Windows too, where a mode says nothing: what it inherits is copied, then
// the groups that stand for other people are taken out (Everyone, Users, Authenticated Users, Guests, Anonymous). The
// member, the system, the administrators and what a member's own agent added for itself (Codex's sandbox) stay.
func keepPrivate(dir string) error {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	icacls := filepath.Join(root, "System32", "icacls.exe")
	// By their ids, the same in every language.
	for _, args := range [][]string{
		{dir, "/inheritance:d"},
		{dir, "/remove:g", "*S-1-1-0", "*S-1-5-32-545", "*S-1-5-11", "*S-1-5-32-546", "*S-1-5-7"},
	} {
		cmd := exec.Command(icacls, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}
