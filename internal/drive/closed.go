package drive

import (
	"cmp"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// A driven agent is kept out of `mima`'s own folder, but for what is its thread's (MIM-202, decision 0121). This is the
// judge every agent's gate asks: closed.go says where a path goes, closed_command.go reads commands and calls.

// closedWhy is what the agent is told in place of its call.
const closedWhy = "Mimamori keeps its own folder (.mimamori in the home folder) closed to agents, so this doesn't run. " +
	"Your worktree and the files attached to this thread stay open. To search, start from a folder of the project."

// notClosed ends a turn whose agent could not be given what keeps it out.
const notClosed = "Mimamori couldn't prepare what keeps agents out of its own files, so your message didn't run. Send it again."

// closure is what one thread's agent may not reach: all of Home's `.mimamori` but Own.
type closure struct {
	Home string `json:"home"`
	// Dir is the folder the turn runs in, which a path without one starts from.
	Dir string `json:"dir"`
	// Own are the thread's folders in there.
	Own []string `json:"own"`
	// pwd is where a command went since, if it did.
	pwd string
}

func (m *Manager) closure(t *thread, dir string) closure {
	return closure{Home: m.opts.Home, Dir: dir, Own: []string{m.treeOf(t.id), m.filesDir(t.id)}}
}

// zone is where a path is, from the folder's side.
type zone int

const (
	elsewhere zone = iota
	// above: the folder is somewhere under it.
	above
	inside
)

var (
	windows = runtime.GOOS == "windows"
	// folded: names that differ by their case only are one there.
	folded = windows || runtime.GOOS == "darwin"
)

const maxHops = 40

// path says whether a file's name, as an agent gives it, leads into the closed part.
func (c closure) path(name, cwd string) bool { return c.judge(name, cwd) == inside }

// search says whether a search or a listing from there would read the closed part.
func (c closure) search(name, cwd string) bool {
	if name == "" {
		name = "."
	}
	return c.judge(name, cwd) != elsewhere
}

// judge is the worst place any reading of name leads to: tools differ in what they expand.
func (c closure) judge(name, cwd string) zone {
	worst := elsewhere
	if name == "" || strings.ContainsRune(name, 0) || agyAddress.MatchString(name) && !strings.HasPrefix(strings.ToLower(name), "file:") {
		return worst
	}
	for _, form := range c.forms(name) {
		at, ok := absolute(form, cwd)
		if !ok {
			return inside
		}
		worst = max(worst, c.whole(at))
	}
	return worst
}

// variable is an environment variable as sh, PowerShell and cmd write it.
var variable = regexp.MustCompile(`(?i)\$\{env:(\w+)\}|\$env:(\w+)|\$\{(\w+)\}|\$(\w+)|%(\w+)%`)

func (c closure) expand(text string) string {
	return variable.ReplaceAllStringFunc(text, func(found string) string {
		name := strings.Trim(strings.TrimPrefix(strings.ToLower(strings.Trim(found, "${}%")), "env:"), "{}")
		if name == "home" || name == "userprofile" {
			return c.Home
		}
		if name == "pwd" {
			return cmp.Or(c.pwd, c.Dir)
		}
		return os.Getenv(strings.Trim(found[max(strings.LastIndexAny(found, "$:{"), 0):], "$:{}%"))
	})
}

// forms are the names a tool may take name for.
func (c closure) forms(name string) []string {
	forms := []string{name}
	add := func(form string) {
		if form != "" && !slices.Contains(forms, form) {
			forms = append(forms, form)
		}
	}
	add(strings.TrimSpace(name))
	add(strings.TrimPrefix(strings.TrimSpace(name), "@"))
	for _, form := range slices.Clone(forms) {
		add(c.expand(form))
	}
	for _, form := range slices.Clone(forms) {
		if len(form) > 5 && strings.EqualFold(form[:5], "file:") {
			rest := form[5:]
			if unescaped, err := url.PathUnescape(rest); err == nil {
				rest = unescaped
			}
			rest = strings.TrimPrefix(rest, "//localhost")
			rest = "/" + strings.TrimLeft(rest, "/")
			if len(rest) > 2 && rest[2] == ':' {
				rest = rest[1:]
			}
			add(rest)
		}
	}
	for _, form := range slices.Clone(forms) {
		if !strings.HasPrefix(form, "~") {
			continue
		}
		user, rest := form[1:], ""
		if at := strings.IndexAny(form, `/\`); at > 0 {
			user, rest = form[1:at], form[at:]
		}
		if user == "" {
			add(c.Home + rest)
		} else {
			add(filepath.Join(filepath.Dir(c.Home), user) + rest)
		}
	}
	return forms
}

var (
	// unixDrive is a Windows drive as Git Bash, Cygwin and WSL write it.
	unixDrive = regexp.MustCompile(`(?i)^(?:/proc)?(?:/cygdrive|/mnt)?/([a-z])(/.*)?$`)
	device    = regexp.MustCompile(`^[\\/]{1,2}[?.][?]?[\\/]`)
	drive     = regexp.MustCompile(`^[a-zA-Z]:`)
	share     = regexp.MustCompile(`^\\\\([^\\]+)\\([^\\]+)(.*)$`)
)

// absolute is name from the root of its disk, its ".." still in it. False for a Windows name that can't be read.
func absolute(name, cwd string) (string, bool) {
	if !windows {
		if !strings.HasPrefix(name, "/") {
			name = cwd + "/" + name
		}
		return name, true
	}
	if found := unixDrive.FindStringSubmatch(filepath.ToSlash(name)); found != nil {
		name = found[1] + ":" + found[2] + `\`
	}
	if prefix := device.FindString(name); prefix != "" {
		name = name[len(prefix):]
		if len(name) > 4 && strings.EqualFold(name[:3], "UNC") && (name[3] == '\\' || name[3] == '/') {
			name = `\\` + name[4:]
		} else if !drive.MatchString(name) {
			// A volume or a device by another of its names.
			return "", false
		}
	}
	name = strings.ReplaceAll(name, "/", `\`)
	if found := share.FindStringSubmatch(name); found != nil {
		if letter := found[2]; ourselves(found[1]) && len(letter) == 2 && letter[1] == '$' {
			return letter[:1] + `:\` + found[3], true
		}
		return name, true
	}
	switch {
	case drive.MatchString(name):
		if len(name) == 2 || name[2] != '\\' {
			// From where that drive's own folder is: the turn's, as far as can be told.
			return cwd + `\` + name[2:], true
		}
		return name, true
	case strings.HasPrefix(name, `\`):
		return filepath.VolumeName(cwd) + name, true
	}
	return cwd + `\` + name, true
}

// ourselves says whether a share's host is this machine.
func ourselves(host string) bool {
	host = strings.ToLower(host)
	name, _ := os.Hostname()
	return host == "localhost" || host == "." || strings.HasPrefix(host, "127.") || host == "::1" ||
		host == "0--1.ipv6-literal.net" || host == strings.ToLower(name)
}

// parts splits an absolute name after its volume. Windows reads a name without its stream and its last dots.
func parts(name string) (top string, rest []string) {
	volume := filepath.VolumeName(name)
	for _, part := range strings.FieldsFunc(name[len(volume):], func(r rune) bool { return r < 128 && os.IsPathSeparator(byte(r)) }) {
		if windows && part != "." && part != ".." {
			part, _, _ = strings.Cut(part, ":")
			part = strings.TrimRight(part, ". ")
		}
		if part != "" && part != "." {
			rest = append(rest, part)
		}
	}
	return volume + string(filepath.Separator), rest
}

// textual is a name read by its text alone.
func textual(name string) string {
	top, rest := parts(name)
	return filepath.Join(append([]string{top}, rest...)...)
}

// lands is where a name really goes, each link and junction followed, whether or not its target is there. A ".." after
// a link goes up from its target, as Unix has it.
func lands(name string) (string, bool) {
	at, left := parts(name)
	for hops := 0; len(left) > 0; {
		part := left[0]
		left = left[1:]
		if part == ".." {
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, part)
		if info, err := os.Lstat(next); err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			// What is no link, a file OneDrive holds or a mounted disk, stays as it is named.
			if target, err := os.Readlink(next); err == nil {
				if hops++; hops > maxHops {
					return "", false
				}
				target, ok := absolute(target, at)
				if !ok {
					at = next
					continue
				}
				top, first := parts(target)
				at, left = top, append(first, left...)
				continue
			}
		}
		at = next
	}
	return at, true
}

func sameName(a, b string) bool {
	if folded {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// spot is a folder by its names and by what it is on the disk.
type spot struct {
	names []string
	info  fs.FileInfo
}

func spotOf(name string) spot {
	s := spot{names: []string{textual(name)}}
	if real, ok := lands(name); ok && !sameName(real, s.names[0]) {
		s.names = append(s.names, real)
	}
	s.info, _ = os.Stat(name)
	return s
}

func (s spot) is(name string, info fs.FileInfo) bool {
	return slices.ContainsFunc(s.names, func(one string) bool { return sameName(one, name) }) ||
		s.info != nil && info != nil && os.SameFile(s.info, info)
}

func lineage(name string) []string {
	line := []string{name}
	for parent := filepath.Dir(name); parent != name; parent = filepath.Dir(name) {
		name = parent
		line = append(line, name)
	}
	return line
}

// far says a name is on another machine: nothing is asked of a network to judge a name.
func (c closure) far(name string) bool {
	volume := filepath.VolumeName(name)
	return strings.HasPrefix(volume, `\\`) && !strings.EqualFold(volume, filepath.VolumeName(c.Home)) &&
		!strings.EqualFold(volume, filepath.VolumeName(c.Dir))
}

// whole judges an absolute name by its text and by where it goes, its patterns too.
func (c closure) whole(name string) zone { return c.wholeIn(name, c.knows()) }

// known is what is on the disk of the folder: itself, the thread's own in it, and the files at its top.
type known struct {
	root  spot
	own   []spot
	files []fs.FileInfo
}

// knows looks at the folder once, for as many names as there are.
func (c closure) knows() known {
	folder := known{root: spotOf(credentials.Dir(c.Home))}
	for _, dir := range c.Own {
		// Something else put in its place is not the thread's.
		if info, err := os.Lstat(dir); err == nil && info.Mode().Type() != fs.ModeDir {
			continue
		}
		folder.own = append(folder.own, spotOf(dir))
	}
	entries, _ := os.ReadDir(credentials.Dir(c.Home))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			folder.files = append(folder.files, info)
		}
	}
	return folder
}

func (c closure) wholeIn(name string, folder known) zone {
	if c.far(name) {
		_, rest := parts(name)
		if slices.ContainsFunc(rest, func(part string) bool { return strings.EqualFold(part, ".mimamori") }) {
			return inside
		}
		return elsewhere
	}
	worst := elsewhere
	text := textual(name)
	for _, at := range []string{text, name} {
		if real, ok := lands(at); !ok {
			return inside
		} else if real != text {
			worst = max(worst, folder.at(real))
		}
	}
	return max(worst, folder.at(text))
}

func (k known) at(name string) zone {
	top, rest := parts(name)
	pattern := slices.IndexFunc(rest, func(part string) bool { return strings.ContainsAny(part, "*?[{") })
	if pattern >= 0 {
		// A file may have such a name.
		if _, err := os.Lstat(name); err == nil {
			pattern = -1
		}
	}
	if pattern >= 0 {
		name = filepath.Join(append([]string{top}, rest[:pattern]...)...)
	}
	info, _ := os.Stat(name)
	if info != nil && info.Mode().IsRegular() && k.linked(info) {
		return inside
	}
	for _, at := range lineage(name) {
		info, _ := os.Stat(at)
		if slices.ContainsFunc(k.own, func(one spot) bool { return one.is(at, info) }) {
			return elsewhere
		}
		if k.root.is(at, info) {
			return inside
		}
	}
	here := spot{names: []string{name}, info: info}
	for _, way := range k.root.names {
		line := lineage(way)
		for at, folder := range line {
			info, _ := os.Stat(folder)
			if at == 0 || !here.is(folder, info) {
				continue
			}
			if pattern < 0 {
				return above
			}
			// The names from there down to the folder, the nearest last.
			var down []string
			for _, one := range line[:at] {
				down = append([]string{filepath.Base(one)}, down...)
			}
			return matches(rest[pattern:], down)
		}
	}
	return elsewhere
}

// linked says whether a file is another name of one of those at the top of the folder, the tokens' first.
func (k known) linked(file fs.FileInfo) bool {
	return slices.ContainsFunc(k.files, func(one fs.FileInfo) bool { return os.SameFile(one, file) })
}

var braces = regexp.MustCompile(`\{[^{}]*\}`)

// matches says how far a pattern reaches down the names that lead to the folder.
func matches(pattern, down []string) zone {
	for at, name := range down {
		if at == len(pattern) {
			return above
		}
		part := braces.ReplaceAllString(pattern[at], "*")
		if strings.Contains(part, "**") {
			return inside
		}
		if folded {
			part, name = strings.ToLower(part), strings.ToLower(name)
		}
		if ok, err := path.Match(part, name); err == nil && !ok {
			return elsewhere
		}
	}
	return inside
}
