//go:build !windows

package drive

import (
	"os"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// keepPrivate keeps a folder for the member only.
func keepPrivate(dir string) error { return pathless.Bare(os.Chmod(dir, 0o700)) }

// otherDisks: all of them are under the root here.
func otherDisks(string) []string { return nil }
