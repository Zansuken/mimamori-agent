package drive

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Where Claude Code keeps the notes it writes for itself about a project (MIM-254, decision 0133), found as it was seen
// to find it. A wrong answer would send notes of another project, one its member never linked: whatever can't be told for
// sure is no folder at all.

// maxClaudeName is the longest name Claude Code gives a project's folder as it is: it ends a longer one with a digest
// it doesn't document.
const maxClaudeName = 200

// The bounds of a look: a settings file's size, and the entries read to find another folder of the same name.
const (
	maxClaudeSettings = 1 << 20
	maxTwinEntries    = 50_000
)

// notesPlace is a project's notes folder: at, reached from base through the names of within, none of which may be a link.
type notesPlace struct {
	base   string
	within []string
	// root is the folder Claude Code takes for the project: the main checkout's root, or the folder itself.
	root string
}

func (p notesPlace) at() string { return filepath.Join(append([]string{p.base}, p.within...)...) }

// claudeManaged is where an organization's settings are on this system.
var claudeManaged = func() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "windows":
		return `C:\Program Files\ClaudeCode`
	}
	return "/etc/claude-code"
}

// notesPlaceOf is the folder of the notes Claude Code keeps for the project in dir.
func (m *Manager) notesPlaceOf(ctx context.Context, dir string) (notesPlace, bool) {
	config := m.opts.ClaudeConfig()
	// A fixed project name can give every project one folder.
	if os.Getenv("CLAUDE_CODE_PROJECT_DIR_NAME") != "" {
		return notesPlace{}, false
	}
	dir = resolve(dir)
	root, top, ok := claudeRoot(ctx, dir)
	// A repository of the whole home folder holds the notes of every folder in it.
	if !ok || samePath(root, resolve(m.opts.Home)) && !samePath(root, dir) {
		return notesPlace{}, false
	}
	projects := filepath.Join(config, "projects")

	managed := claudeManaged()
	above := []string{filepath.Join(managed, "managed-settings.json")}
	more, err := os.ReadDir(filepath.Join(managed, "managed-settings.d"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return notesPlace{}, false
	}
	for _, one := range more {
		if strings.HasSuffix(one.Name(), ".json") {
			above = append(above, filepath.Join(managed, "managed-settings.d", one.Name()))
		}
	}
	for _, file := range above {
		if moved, ok := movedNotes(file); !ok || moved.any() {
			return notesPlace{}, false
		}
	}
	local := filepath.Join(root, ".claude", "settings.local.json")
	own, ok := movedNotes(local)
	if !ok || own.config {
		return notesPlace{}, false
	}
	// What an earlier version left in the folder a session starts in is read too.
	for _, from := range []string{dir, top} {
		if samePath(from, root) {
			continue
		}
		if moved, ok := movedNotes(filepath.Join(from, ".claude", "settings.local.json")); !ok || moved.any() {
			return notesPlace{}, false
		}
	}

	below := []string{filepath.Join(config, "settings.json")}
	for _, from := range []string{dir, top, root} {
		below = append(below, filepath.Join(from, ".claude", "settings.json"))
	}
	for _, file := range below {
		// The member's own moves the notes of all projects to one folder: whose each is can't be told. The repository's would
		// choose what is read on this machine.
		if moved, ok := movedNotes(file); !ok || moved.any() {
			return notesPlace{}, false
		}
	}
	if own.to != "" {
		return m.movedPlace(ctx, root, local, own.to, projects)
	}
	name, ok := claudeName(root)
	if !ok || hasTwin(ctx, root, name) {
		return notesPlace{}, false
	}
	return notesPlace{base: projects, within: []string{name, "memory"}, root: root}, true
}

// movedPlace is the folder a project's own local settings name, when they are the member's: not in the repository, and
// not another project's folder.
func (m *Manager) movedPlace(ctx context.Context, root, file, to, projects string) (notesPlace, bool) {
	if rest, ok := strings.CutPrefix(to, "~/"); ok {
		to = filepath.Join(m.opts.Home, filepath.FromSlash(rest))
	}
	if !filepath.IsAbs(to) {
		return notesPlace{}, false
	}
	to = filepath.Clean(to)
	folder, err := os.Lstat(filepath.Dir(file))
	if err != nil || !folder.IsDir() {
		return notesPlace{}, false
	}
	// Git must say that the file is not the repository's, under any case of its name, nor a submodule's. Without Git, who
	// wrote it can't be told: it may have come with the folder.
	if top, err := gitSays(ctx, "-C", filepath.Dir(file), "rev-parse", "--path-format=absolute", "--show-toplevel"); err != nil ||
		len(top) != 1 || !samePath(resolve(top[0]), root) {
		return notesPlace{}, false
	}
	if tracked, err := gitSays(ctx, "-C", root, "ls-files", "--", ":(top,icase).claude/settings.local.json"); err != nil || len(tracked) > 0 {
		return notesPlace{}, false
	}
	if real, kept := resolve(to), resolve(projects); under(kept, real) || under(real, kept) || filepath.Dir(to) == to {
		return notesPlace{}, false
	}
	return notesPlace{base: filepath.Dir(to), within: []string{filepath.Base(to)}, root: root}, true
}

// notesMoved is what a settings file says of where notes are.
type notesMoved struct {
	// to is its autoMemoryDirectory.
	to string
	// config says it moves the whole configuration.
	config bool
}

func (m notesMoved) any() bool { return m.to != "" || m.config }

// movedNotes reads a settings file. ok is false for one that is there and can't be read: it may say anything.
func movedNotes(file string) (found notesMoved, ok bool) {
	// Start from the resolved project root so a linked .claude cannot choose the settings.
	dir := filepath.Dir(file)
	base, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return notesMoved{}, errors.Is(err, fs.ErrNotExist)
	}
	defer func() { _ = base.Close() }()
	parent, err := enter(base, filepath.Base(dir))
	if err != nil {
		return notesMoved{}, errors.Is(err, fs.ErrNotExist)
	}
	defer func() { _ = parent.Close() }()
	raw, err := readPlain(parent, filepath.Base(file), maxClaudeSettings)
	if err != nil {
		return notesMoved{}, errors.Is(err, fs.ErrNotExist)
	}
	var said struct {
		To  *string                    `json:"autoMemoryDirectory"`
		Env map[string]json.RawMessage `json:"env"`
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return notesMoved{}, true
	}
	if json.Unmarshal(raw, &said) != nil {
		return notesMoved{}, false
	}
	if said.To != nil {
		found.to = *said.To
	}
	_, config := said.Env["CLAUDE_CONFIG_DIR"]
	_, project := said.Env["CLAUDE_CODE_PROJECT_DIR_NAME"]
	found.config = config || project
	return found, true
}

// claudeRoot is the folder Claude Code takes for the project of dir, whose links are followed: the root of its
// repository's main checkout, a repository with no checkout itself, or dir when it is in none. top is the root of the
// worktree dir is in.
func claudeRoot(ctx context.Context, dir string) (root, top string, ok bool) {
	said, err := gitSays(ctx, "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--absolute-git-dir")
	if err != nil || len(said) != 3 {
		// No repository, or one Git can't or won't read: that one is not a folder on its own.
		for at := dir; ; at = filepath.Dir(at) {
			if _, err := os.Lstat(filepath.Join(at, ".git")); !errors.Is(err, fs.ErrNotExist) {
				return "", "", false
			}
			if filepath.Dir(at) == at {
				return dir, dir, true
			}
		}
	}
	top, common, own := resolve(said[0]), resolve(said[1]), resolve(said[2])
	if samePath(common, own) {
		// The main checkout, or a submodule's: a repository of its own.
		return top, top, true
	}
	bare, err := gitSays(ctx, "--git-dir="+common, "rev-parse", "--is-bare-repository")
	switch {
	case err != nil || len(bare) != 1:
		return "", "", false
	case bare[0] == "true" && filepath.Base(common) != ".git":
		return common, top, true
	case bare[0] == "false" && filepath.Base(common) == ".git":
		return filepath.Dir(common), top, true
	}
	return "", "", false
}

func gitSays(ctx context.Context, args ...string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	detach(cmd)
	out, err := cmd.Output()
	var lines []string
	for line := range strings.Lines(string(out)) {
		lines = append(lines, strings.TrimRight(line, "\r\n"))
	}
	return lines, err
}

// claudeEncoded is how Claude Code names a project's folder: each unit of its path but letters and digits is a dash. It
// counts as JavaScript does, where some characters are two.
func claudeEncoded(path string) string {
	var b strings.Builder
	for _, r := range path {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			continue
		}
		b.WriteString(strings.Repeat("-", max(1, utf16.RuneLen(r))))
	}
	return b.String()
}

// claudeName is that name, when it is sure.
func claudeName(root string) (string, bool) {
	// macOS may give a letter and its accent apart, where Claude Code has them as one.
	if runtime.GOOS == "darwin" && strings.ContainsFunc(root, func(r rune) bool { return unicode.Is(unicode.Mn, r) }) {
		return "", false
	}
	name := claudeEncoded(root)
	return name, len(name) <= maxClaudeName
}

var twinEntries = os.ReadDir

// hasTwin says whether another folder of this machine has the same name for Claude Code, as `my-app` and `my.app` do:
// both keep their notes in one folder. Only the names of folders that could lead there are read. True when it can't be
// told.
func hasTwin(ctx context.Context, root, name string) bool {
	same := func(a, b string) bool { return a == b || folded && strings.EqualFold(a, b) }
	leads := func(name, start string) bool { return len(name) > len(start) && same(name[:len(start)], start) }
	read := 0
	var look func(dir string) bool
	look = func(dir string) bool {
		entries, err := twinEntries(dir)
		if err != nil {
			return true
		}
		if read += len(entries); read > maxTwinEntries || ctx.Err() != nil {
			return true
		}
		return slices.ContainsFunc(entries, func(entry fs.DirEntry) bool {
			if !entry.IsDir() {
				return false
			}
			path := filepath.Join(dir, entry.Name())
			encoded := claudeEncoded(path)
			return same(encoded, name) && !same(path, root) || leads(name, encoded+"-") && look(path)
		})
	}
	return look(filepath.VolumeName(root) + string(filepath.Separator))
}
