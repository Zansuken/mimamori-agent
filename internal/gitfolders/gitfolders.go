// Package gitfolders is what a driving machine says about its Git folders (MIM-78, decision 0068 amended): each
// folder's path relative to the home folder and its normalized remote, over the runner channel only (decision 0066),
// never on events.
//
// The server (packages/protocol, git-folders.ts) checks the same shape and normalizes remotes the same way. Both sides
// test against testdata/contract/git-folders/.
package gitfolders

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Version is the report's protocol version.
const Version = 1

// MaxFolders is the most folders one report carries.
const MaxFolders = 500

// MaxPath and MaxRemote bound a folder's path and its normalized remote, in UTF-16 units as the server counts them.
const (
	MaxPath   = 400
	MaxRemote = 300
)

// Folder is one Git folder: its path relative to home (`~/code/api`) and its remote, nil when it has none. Latest
// marks the one used last (decision 0095).
type Folder struct {
	Path   string  `json:"path"`
	Remote *string `json:"remote"`
	Latest Flag    `json:"latest,omitempty"`
}

// Flag is a field the contract carries only as `true`: false is left out, and refused when written.
type Flag bool

// UnmarshalJSON takes `true` and nothing else.
func (f *Flag) UnmarshalJSON(raw []byte) error {
	if string(raw) != "true" {
		return errors.New("a flag is true or absent")
	}
	*f = true
	return nil
}

// Report is the machine's whole list of Git folders.
type Report struct {
	V       int      `json:"v"`
	Folders []Folder `json:"folders"`
}

var (
	schemeRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*)://`)
	scpRe     = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.*)$`)
	driveRe   = regexp.MustCompile(`^[a-zA-Z]:`)
	portRe    = regexp.MustCompile(`:\d*$`)
	hostRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	segmentRe = regexp.MustCompile(`^[^\s/\\@:?#]+$`)
	dotGitRe  = regexp.MustCompile(`(?i)\.git$`)
	controlRe = regexp.MustCompile(`\p{Cc}`)
)

// NormalizeRemote turns a remote URL into `host/owner/repo`: no scheme, user, credentials or port, the host
// lowercased, no trailing `/` or `.git`. It returns "" when the remote is a local path or cannot be read as a host
// and a path. Credentials never survive it.
func NormalizeRemote(raw string) string {
	rest := strings.TrimSpace(raw)
	if rest == "" || strings.Contains(rest, `\`) || driveRe.MatchString(rest) {
		return ""
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	var host, path string
	if m := schemeRe.FindStringSubmatch(rest); m != nil {
		if strings.EqualFold(m[1], "file") {
			return ""
		}
		after := rest[len(m[0]):]
		authority := after
		if slash := strings.Index(after, "/"); slash >= 0 {
			authority, path = after[:slash], after[slash+1:]
		}
		host = portRe.ReplaceAllString(authority[strings.LastIndex(authority, "@")+1:], "")
	} else if m := scpRe.FindStringSubmatch(rest); m != nil {
		host, path = m[1], m[2]
	} else {
		if strings.ContainsAny(rest[:1], "./~") {
			return ""
		}
		slash := strings.Index(rest, "/")
		if slash < 0 {
			return ""
		}
		host, path = rest[:slash], rest[slash+1:]
		// A bare `host/path` is what this function returns; without a dot it is a relative folder.
		if !strings.Contains(host, ".") {
			return ""
		}
	}
	host = strings.ToLower(host)
	if !hostRe.MatchString(host) {
		return ""
	}
	var segments []string
	for _, segment := range strings.Split(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if len(segments) > 0 {
		last := len(segments) - 1
		segments[last] = dotGitRe.ReplaceAllString(segments[last], "")
		if segments[last] == "" {
			segments = segments[:last]
		}
	}
	if len(segments) == 0 {
		return ""
	}
	for _, segment := range segments {
		if segment == "." || segment == ".." || !segmentRe.MatchString(segment) {
			return ""
		}
	}
	remote := host + "/" + strings.Join(segments, "/")
	if jsLength(remote) > MaxRemote {
		return ""
	}
	return remote
}

// HomePath is dir relative to home, as a report carries it (`~/code/api`, forward slashes). False when dir is not
// home or below it: such a folder is not reported.
func HomePath(dir, home string) (string, bool) {
	if dir == "" || home == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(dir))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if rel == "." {
		return "~", true
	}
	path := "~/" + filepath.ToSlash(rel)
	return path, ValidPath(path)
}

// jsLength is s's length as JavaScript counts it (UTF-16 units), so both sides bound a string alike.
func jsLength(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// ValidPath tells whether path is a home-relative folder as a report carries it: `~` or `~/` and segments.
func ValidPath(path string) bool {
	if path == "~" {
		return true
	}
	if jsLength(path) > MaxPath || !strings.HasPrefix(path, "~/") || strings.Contains(path, `\`) || controlRe.MatchString(path) {
		return false
	}
	for _, segment := range strings.Split(path[2:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// Validate checks a report as the server does: the version, the count, each path relative to home and once, each
// remote already normalized.
func (r Report) Validate() error {
	if r.V != Version {
		return fmt.Errorf("version %d", r.V)
	}
	if r.Folders == nil {
		return errors.New("no folder list")
	}
	if len(r.Folders) > MaxFolders {
		return fmt.Errorf("%d folders", len(r.Folders))
	}
	seen := make(map[string]bool, len(r.Folders))
	latest := 0
	for _, folder := range r.Folders {
		if folder.Latest {
			if latest++; latest > 1 {
				return errors.New("two latest folders")
			}
		}
		if !ValidPath(folder.Path) {
			return fmt.Errorf("path %q", folder.Path)
		}
		if seen[folder.Path] {
			return fmt.Errorf("path %q twice", folder.Path)
		}
		seen[folder.Path] = true
		// No remote is nil: an empty string is what NormalizeRemote returns for a remote it refuses.
		if folder.Remote != nil && (*folder.Remote == "" || NormalizeRemote(*folder.Remote) != *folder.Remote) {
			return errors.New("remote not normalized")
		}
	}
	return nil
}
