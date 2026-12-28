//go:build !windows

package changes

import "path/filepath"

// walksLinks says whether Git walks into a link: here it keeps a symbolic link as a link.
const walksLinks = false

func walkedInto(string) (bool, error) { return false, nil }

func realPath(file string) (string, error) { return filepath.EvalSymlinks(file) }
