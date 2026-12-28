//go:build !windows

package drive

import (
	"os"
	"syscall"
)

// onlyItsUser says whether path is a folder, not a link, that belongs to the user running this and that no one else can
// open.
func onlyItsUser(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(owner.Uid) == os.Getuid()
}
