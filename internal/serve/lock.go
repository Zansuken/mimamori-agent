package serve

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// ErrRunning is Lock's answer when another daemon holds the lock: one channel per machine.
var ErrRunning = errors.New("mima serve is already running on this machine")

// Lock takes ~/.mimamori/serve.lock for this process. The operating system lets go of it when the process ends, even
// a crash, so a stale lock never keeps the daemon from starting. Release it with the returned function.
func Lock(home string) (release func(), err error) {
	dir := credentials.Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return lockFile(filepath.Join(dir, "serve.lock"))
}

// Running tells whether a daemon holds the lock.
func Running(home string) bool {
	release, err := Lock(home)
	if err != nil {
		return errors.Is(err, ErrRunning)
	}
	release()
	return false
}
