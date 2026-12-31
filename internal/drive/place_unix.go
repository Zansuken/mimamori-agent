//go:build !windows

package drive

import (
	"errors"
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

// withoutWaiting opens a pipe at once, where reading one would wait for a writer.
const withoutWaiting = syscall.O_NONBLOCK

// isNotFolder says whether a path goes through what is no folder: nothing is there.
func isNotFolder(err error) bool { return errors.Is(err, syscall.ENOTDIR) }
