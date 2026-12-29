// Package sandbox is what a `mimasandbox` build of mima does otherwise (MIM-233, decision 0128): the build
// `pnpm mima:sandbox` makes to run a freshly built mima in a throwaway home, against a local Mimamori. Such a build
// reaches no service manager, takes its update key from a value set at link time, and writes the daemon's log where
// MIMA_SANDBOX_LOG says. A release build is made without the tag: On is false, UpdateKey and LogPath are empty, and no
// value set at link time can change that, as the variable that holds the key is compiled only with the tag.
package sandbox

import "errors"

// ErrNoService is what a sandbox build answers each command that would install, start, stop or remove the background
// service: its service manager is the person's own (`systemctl --user`, launchd, the Task Scheduler), whatever HOME says.
var ErrNoService = errors.New("a sandbox build of mima installs no service: run `mima serve run` in the foreground")

// LogEnv names the file a sandbox build's daemon logs to, outside the throwaway home's own folder.
const LogEnv = "MIMA_SANDBOX_LOG"
