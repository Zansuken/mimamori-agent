//go:build !windows

package drive

import "os"

// keepPrivate keeps a folder for the member only.
func keepPrivate(dir string) error { return bare(os.Chmod(dir, 0o700)) }
