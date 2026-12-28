package drive

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Where the helpers' socket goes (MIM-218, decisions 0113 and 0121). A Unix socket's path may not pass 104 bytes on macOS
// and 108 on Linux, and under a deep home folder ~/.mimamori/helpers.sock does. Then it goes in a folder of the system
// that only its user can open, if the system has one: $XDG_RUNTIME_DIR on Linux (set by the login, owned by the user,
// mode 0700), the user's own temporary folder on macOS ($TMPDIR, in /var/folders, the same). Windows has none that
// `mima` can tell is the user's alone, and the other systems no more: helpers can't start there.

// maxSocketPath is the longest path used for the socket: under what both systems take, with room for the end.
const maxSocketPath = 100

// errNoSocketPlace: the home folder is too deep for a socket in it, and the system has no short folder of the user's own.
var errNoSocketPlace = errors.New("no place for the socket")

// runtimeDirs are the system's candidates for a short folder of the user's own; tests change it.
var runtimeDirs = systemRuntimeDirs

func systemRuntimeDirs() []string {
	switch runtime.GOOS {
	case "linux":
		if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
			return []string{dir}
		}
	case "darwin":
		// Its own, in /var/folders: never /tmp, which is everyone's, where os.TempDir() goes when TMPDIR is not set.
		if dir := os.Getenv("TMPDIR"); dir != "" {
			return []string{dir}
		}
	}
	return nil
}

// socketNames are the names a folder may go by where the system has two for it: on macOS /var, /tmp and /etc are links
// into /private. A rule that names it by text, as a profile of Codex or a rule of Claude Code does, names both.
func socketNames(folder, goos string) []string {
	names := []string{folder}
	if goos != "darwin" || folder == "" {
		return names
	}
	for _, top := range []string{"/var", "/tmp", "/etc"} {
		switch {
		case folder == top || strings.HasPrefix(folder, top+"/"):
			names = append(names, "/private"+folder)
		case folder == "/private"+top || strings.HasPrefix(folder, "/private"+top+"/"):
			names = append(names, strings.TrimPrefix(folder, "/private"))
		}
	}
	return names
}

// sockNames are those of the closure's socket folder, none when it has none.
func (c closure) sockNames() []string {
	if c.Sock == "" {
		return nil
	}
	return socketNames(c.Sock, runtime.GOOS)
}

// socketPlace says where the socket of the machine with this home goes: folder is the one made for it outside
// ~/.mimamori, empty when the socket stays in it; ok is false when there is no place.
func socketPlace(home string) (folder, path string, ok bool) {
	inside := filepath.Join(credentials.Dir(home), "helpers.sock")
	if len(inside) <= maxSocketPath {
		return "", inside, true
	}
	// One folder for each home, so that two daemons of one user (a trial in a throwaway home) never meet.
	sum := sha256.Sum256([]byte(home))
	name := "mima-" + hex.EncodeToString(sum[:4])
	for _, base := range runtimeDirs() {
		if !filepath.IsAbs(base) || !onlyItsUser(base) {
			continue
		}
		folder = filepath.Join(base, name)
		path = filepath.Join(folder, "h.sock")
		if len(path) <= maxSocketPath {
			return folder, path, true
		}
	}
	return "", "", false
}

// socketPlace is it for this machine.
func (m *Manager) socketPlace() (folder, path string, ok bool) { return socketPlace(m.opts.Home) }

// HelpersCan says whether this machine has a place for the helpers' socket: a lead's agent can ask for helpers only
// then. The page says so when it doesn't (MIM-218).
func (m *Manager) HelpersCan() bool {
	_, _, ok := m.socketPlace()
	return ok
}

// makeSocketFolder makes the folder of the socket outside ~/.mimamori, or finds it as it was left: it must be a folder
// of the user's own, that only the user can open.
func makeSocketFolder(folder string) error {
	if err := os.Mkdir(folder, 0o700); err != nil && !os.IsExist(err) {
		return pathless.Bare(err)
	}
	if !onlyItsUser(folder) {
		return errNotOurs
	}
	return nil
}
