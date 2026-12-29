//go:build !mimasandbox

package sandbox

// On: this is a sandbox build. Never in a release.
const On = false

// UpdateKey is always "" in a release build: it has no variable a link-time value could set.
func UpdateKey() string { return "" }

// LogPath is always "" in a release build: the daemon logs in mima's own folder.
func LogPath() string { return "" }
