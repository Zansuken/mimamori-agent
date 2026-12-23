// Package floor notes, for a session `mima serve` copied from a terminal's (decision 0099), the moment of the copy.
// Its transcript holds everything said before: none of it is shared as a chat or counted as usage.
package floor

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

func path(home, session string) string {
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(credentials.Dir(home), "floors", hex.EncodeToString(sum[:12]))
}

// Set notes that the session's transcript holds what was said before at. It is kept for good: the copy can be resumed
// for as long as its thread, and longer from a terminal.
func Set(home, session string, at time.Time) error {
	file := path(home, session)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(at.UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano)), 0o600)
}

// At is the moment noted for the session, if any.
func At(home, session string) (time.Time, bool) {
	raw, err := os.ReadFile(path(home, session))
	if err != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
	return at, err == nil
}

// Keeps tells which lines of the session's transcript may leave the machine, by their time: every one, unless the
// session was copied from another, then those written since. A line of a copy without a time is kept back.
func Keeps(home, session string) func(at string) bool {
	since, copied := At(home, session)
	if !copied {
		return func(string) bool { return true }
	}
	return func(at string) bool {
		written, err := time.Parse(time.RFC3339Nano, at)
		return err == nil && !written.Before(since)
	}
}
