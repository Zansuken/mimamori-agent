package drive

import (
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

// closedWhy is what the agent is told in place of its call, and closedFirst its first sentence, which a hint follows
// (closed_data.go).
const (
	closedFirst = "Mimamori keeps its own folder (.mimamori in the home folder) closed to agents, so this doesn't run."
	closedWhy   = closedFirst + " Your worktree and the files attached to this thread stay open. To search or list whole " +
		"folders, start from one that doesn't hold it, not from your home folder or above."
)

// closedTooLong is what it is told of a call that takes too long to judge.
const closedTooLong = "Mimamori couldn't check this call in time, so it doesn't run. Make the command shorter: put long text in a file first."

// notClosed ends a turn whose agent could not be given what keeps it out.
const notClosed = "Mimamori couldn't prepare what keeps agents out of its own files, so your message didn't run. Send it again."

// closure is what one thread's agent may not reach: all of Home's `.mimamori` but Own.
type closure struct {
	Home string `json:"home"`
	// Dir is the folder the turn runs in, which a path without one starts from.
	Dir string `json:"dir"`
	// Sock is the folder of the helpers' socket when it is not in the closed folder (helpers_place.go): closed whole.
	Sock string `json:"sock,omitempty"`
	// Own are the thread's folders in there.
	Own []string `json:"own"`
	// Moves is the argument the agent's command tool takes the folder to run in from, if it has one.
	Moves string `json:"moves,omitempty"`
	// look is what was read of the disk for this call.
	look *look
}

func (m *Manager) closure(t *thread, dir string) closure {
	c := closure{Home: m.opts.Home, Dir: dir, Own: []string{m.treeOf(t.id), m.filesDir(t.id)}}
	// The helpers' socket may be in a folder of its own, as closed as the folder above (MIM-218).
	c.Sock, _, _ = m.socketPlace()
	return c
}

// movers are the agents whose command tool runs in a folder it is given. Codex tells its hook that folder as the call's
// own; the others ignore such an argument or refuse it, and Grok Build's was not seen.
var movers = map[string]string{AgentOpenCode: "workdir", AgentAntigravity: "Cwd"}

// moving is the closure for an agent's gate.
func (c closure) moving(agent string) closure {
	c.Moves = movers[agent]
	return c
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
func (c closure) path(name, cwd string) bool { return c.looking().judge(name, cwd) == inside }

// search says whether a search or a listing from there would read the closed part.
func (c closure) search(name, cwd string) bool {
	if name == "" {
		name = "."
	}
	return c.looking().judge(name, cwd) != elsewhere
}

// judge is the worst place any reading of name leads to: tools differ in what they expand. A name whose start can't be
// told is above: a search from it may read the folder.
func (c closure) judge(name, cwd string) zone {
	worst := elsewhere
	if c.look.over() {
		return inside
	}
	word := judged{name, cwd}
	if known, ok := c.look.judged[word]; ok {
		return known
	}
	defer func() { c.look.judged[word] = worst }()
	if name == "" || strings.ContainsRune(name, 0) {
		return worst
	}
	for _, form := range c.forms(name, cwd) {
		for _, one := range unbraced(form) {
			if one == "" {
				continue
			}
			if worst = max(worst, c.one(one, cwd)); worst == inside {
				return worst
			}
		}
	}
	return worst
}

// one judges one reading of a name.
func (c closure) one(name, cwd string) zone {
	rooted := name[0] == '/' || name[0] == '\\' || drive.MatchString(name)
	if startsUnknown(name) {
		worst := c.behind(name)
		if at := strings.IndexAny(name, `/\`); at > 0 && !startsUnknown(cwd) {
			// It may be a folder of the one this runs in.
			worst = max(worst, c.one("*"+name[at:], cwd))
		}
		return worst
	}
	if startsUnknown(cwd) {
		if !rooted {
			return c.behind(cwd + "/" + name)
		}
		cwd = c.Dir
	}
	at, ok := absolute(name, cwd)
	if !ok {
		return inside
	}
	worst := elsewhere
	if gapped(at) || dotted.MatchString(at) {
		// A name of dots and of what may be nothing, or one more: the folder above, too.
		up := dotted.ReplaceAllString(at, "${1}..${3}")
		if last := dottedLast.ReplaceAllString(up, "${1}.."); last != up {
			// What a listing goes through, and no file a command would print.
			worst = min(above, c.whole(last))
			up = last
		}
		at = strings.NewReplacer(string(gap), "*", string(fromList), "*").Replace(at)
		if up = strings.NewReplacer(string(gap), "*", string(fromList), "*").Replace(up); up != at && !dottedLast.MatchString(at) {
			worst = max(worst, c.whole(up))
		}
	}
	return max(worst, c.whole(at))
}

// startsUnknown says whether nothing can be told of where a name starts.
func startsUnknown(name string) bool {
	return strings.HasPrefix(name, string(gap)) || strings.HasPrefix(name, string(fromList))
}

// behind judges a name whose start can't be told, by what is known of its end: it is closed when that climbs, names
// the folder, or names something that is in there.
func (c closure) behind(name string) zone {
	comps := strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' })
	first := strings.TrimLeft(comps[0], string([]rune{gap, fromList}))
	if len(first) > 2 && strings.HasSuffix(ownName, strings.ToLower(first)) {
		return inside
	}
	var rest []string
	for _, comp := range comps[1:] {
		if comp == ".." {
			return inside
		}
		if comp != "." {
			rest = append(rest, strings.NewReplacer(string(gap), "*", string(fromList), "*").Replace(comp))
		}
	}
	if len(rest) == 0 {
		if strings.HasPrefix(name, string(fromList)) {
			return elsewhere
		}
		return above
	}
	for _, comp := range rest {
		if literals(comp) && globs(comp, ownName) {
			return inside
		}
	}
	folder := c.knows()
	if strings.ContainsAny(rest[0], "*?[") {
		if literals(rest[0]) && slices.ContainsFunc(folder.names, func(one string) bool { return globs(rest[0], one) }) {
			return inside
		}
		return elsewhere
	}
	for _, base := range folder.bases {
		at := filepath.Join(append([]string{base}, rest...)...)
		if _, err := c.look.lstat(at); err == nil && c.whole(at) == inside {
			return inside
		}
	}
	return elsewhere
}

const ownName = ".mimamori"

var (
	// dotted is a part of a path that a pattern or a gap may make "..", before another part; dottedLast at the end.
	dotted     = regexp.MustCompile(`(^|[/\\])(\.[?*` + string(gap) + string(fromList) + `][.?*]*|[` + string(gap) + string(fromList) + `]\.)([/\\])`)
	dottedLast = regexp.MustCompile(`(^|[/\\])(\.[?*` + string(gap) + string(fromList) + `][.?*]*|[` + string(gap) + string(fromList) + `]\.)$`)
	// class is one character of a list, as patterns write it.
	class = regexp.MustCompile(`\[[!^]?\]?(?:\[:\w+:\]|[^\]/\\])*\]`)
	inner = regexp.MustCompile(`\{[^{}]*\}`)
	step2 = regexp.MustCompile(`^[^{},]*\.\.[^{},]*$`)
)

// literals says whether a pattern holds more than an extension: "*" and "*.json" say nothing of where they look.
func literals(pattern string) bool {
	if !strings.ContainsAny(pattern, "*?[") {
		return true
	}
	pattern = class.ReplaceAllString(pattern, "?")
	if strings.HasPrefix(pattern, ".") {
		return true
	}
	if at := strings.LastIndex(pattern, "."); at > 0 {
		pattern = pattern[:at]
	}
	return strings.Trim(pattern, "*?.") != ""
}

// globs says whether a pattern may be name.
func globs(pattern, name string) bool {
	pattern = class.ReplaceAllString(pattern, "?")
	if folded {
		pattern, name = strings.ToLower(pattern), strings.ToLower(name)
	}
	ok, err := path.Match(pattern, name)
	return ok || err != nil
}

// maxReadings bounds what one word is read as.
const maxReadings = 64

// unbraced is a name and, where it holds a list in braces, each name that makes. Too many are one pattern.
func unbraced(name string) []string {
	if !strings.Contains(name, "{") {
		return []string{name}
	}
	left, done := []string{name}, []string{name}
	for len(left) > 0 {
		one := left[0]
		left = left[1:]
		at := inner.FindStringIndex(one)
		if at == nil {
			done = append(done, one)
			continue
		}
		body := one[at[0]+1 : at[1]-1]
		items := strings.Split(body, ",")
		switch {
		case len(items) > 1:
		case step2.MatchString(body):
			// A range, whose items are letters or numbers.
			items = []string{"*"}
		default:
			// No list: the braces stay, but for a pattern that reads them as one.
			items = []string{body}
		}
		if len(left)+len(done)+len(items) > maxReadings {
			// A part with a slash or a climb may be anything.
			for inner.MatchString(one) {
				one = inner.ReplaceAllStringFunc(one, func(list string) string {
					if strings.ContainsAny(list, `/\`) || strings.Contains(list, "..") {
						return string(gap)
					}
					return "*"
				})
			}
			done = append(done, one)
			continue
		}
		for _, item := range items {
			left = append(left, one[:at[0]]+item+one[at[1]:])
		}
	}
	return done
}

// variable is an environment variable as sh, PowerShell and cmd write it.
var variable = regexp.MustCompile(`(?i)\$\{env:(\w+)\}|\$env:(\w+)|\$\{(\w+)\}|\$(\w+)|%(\w+)%`)

func (c closure) expand(text, cwd string) string {
	return variable.ReplaceAllStringFunc(text, func(found string) string {
		name := strings.Trim(strings.TrimPrefix(strings.ToLower(strings.Trim(found, "${}%")), "env:"), "{}")
		if name == "home" || name == "userprofile" {
			return c.Home
		}
		if name == "pwd" {
			return cwd
		}
		return os.Getenv(strings.Trim(found[max(strings.LastIndexAny(found, "$:{"), 0):], "$:{}%"))
	})
}

var (
	escapes   = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
	withDrive = regexp.MustCompile(`/[a-zA-Z]:/`)
	// process is a running program's own folder, or its disk, as Linux and Git Bash name them.
	process = regexp.MustCompile(`^/proc/[^/]+/(?:task/[^/]+/)?(cwd|root)(/.*)?$`)
	// spaces are what some tools take for a space.
	spaces = strings.NewReplacer("\u00a0", " ", "\u2000", " ", "\u2001", " ", "\u2002", " ", "\u2003", " ", "\u2004", " ",
		"\u2005", " ", "\u2006", " ", "\u2007", " ", "\u2008", " ", "\u2009", " ", "\u200a", " ", "\u202f", " ", "\u205f", " ", "\u3000", " ")
)

// forms are the names a tool may take name for.
func (c closure) forms(name, cwd string) []string {
	forms := []string{name}
	add := func(form string) {
		if form != "" && !slices.Contains(forms, form) {
			forms = append(forms, form)
		}
	}
	add(strings.TrimSpace(name))
	add(strings.TrimPrefix(strings.TrimSpace(name), "@"))
	add(spaces.Replace(name))
	if !windows {
		// PowerShell reads both slashes there too.
		add(strings.ReplaceAll(name, `\`, "/"))
	}
	for _, form := range slices.Clone(forms) {
		add(c.expand(form, cwd))
	}
	for _, form := range slices.Clone(forms) {
		// PowerShell's provider, and an address of this disk wherever it starts.
		if at := strings.LastIndex(form, "::"); at >= 0 {
			add(form[at+2:])
		}
		if at := strings.LastIndex(strings.ToLower(form), "file:"); at >= 0 && len(form) > at+5 {
			rest := form[at+5:]
			if unescaped, err := url.PathUnescape(rest); err == nil {
				rest = unescaped
			}
			rest = strings.TrimPrefix(rest, "//localhost")
			if strings.HasPrefix(rest, "/") {
				rest = "/" + strings.TrimLeft(rest, "/")
				if len(rest) > 2 && rest[2] == ':' {
					rest = rest[1:]
				}
			}
			add(rest)
		}
		if at := withDrive.FindStringIndex(form); at != nil {
			add(form[at[0]+1:])
		}
		if escapes.MatchString(form) {
			if unescaped, err := url.PathUnescape(form); err == nil {
				add(unescaped)
			}
		}
		if found := process.FindStringSubmatch(form); found != nil {
			if found[1] == "cwd" {
				add(cwd + found[2])
			} else {
				add("/" + strings.TrimLeft(found[2], "/"))
			}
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
		switch user {
		case "":
			add(c.Home + rest)
		case "+":
			add(cwd + rest)
		case "-":
			add(string(gap) + rest)
		default:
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
func lands(name string) (string, bool) { return (*look)(nil).lands(name) }

func (l *look) lands(name string) (string, bool) {
	at, left := parts(name)
	// gone is the first folder that isn't there: nothing under it is asked for.
	gone := ""
	for hops := 0; len(left) > 0; {
		part := left[0]
		left = left[1:]
		if part == ".." {
			if at == gone {
				gone = ""
			}
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, part)
		if gone != "" {
			at = next
			continue
		}
		if info, err := l.lstat(next); err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			// What is no link, a file OneDrive holds or a mounted disk, stays as it is named.
			if target := l.readlink(next); target != "" {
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
		} else if err != nil && os.IsNotExist(err) {
			gone = next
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
	root spot
	// socket is the folder of the helpers' socket, closed as root is, when it is apart (MIM-218).
	socket []spot
	own    []spot
	files  []fs.FileInfo
	// names are those of all it holds at its top, and bases itself and the folders there.
	names, bases []string
	look         *look
}

// knows looks at the folder once, for as many names as there are.
func (c closure) knows() known {
	if c.look != nil && c.look.folder != nil {
		return *c.look.folder
	}
	folder := known{root: spotOf(credentials.Dir(c.Home)), look: c.look}
	for _, dir := range c.Own {
		// Something else put in its place is not the thread's.
		if info, err := os.Lstat(dir); err == nil && info.Mode().Type() != fs.ModeDir {
			continue
		}
		folder.own = append(folder.own, spotOf(dir))
	}
	if c.Sock != "" {
		folder.socket = append(folder.socket, spotOf(c.Sock))
	}
	folder.bases = []string{credentials.Dir(c.Home)}
	entries, _ := os.ReadDir(credentials.Dir(c.Home))
	for _, entry := range entries {
		folder.names = append(folder.names, entry.Name())
		if entry.IsDir() {
			folder.bases = append(folder.bases, filepath.Join(credentials.Dir(c.Home), entry.Name()))
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			folder.files = append(folder.files, info)
		}
	}
	if c.look != nil {
		c.look.folder = &folder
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
		if real, ok := folder.look.lands(at); !ok {
			return inside
		} else if real != text {
			worst = max(worst, folder.at(real))
		}
	}
	return max(worst, folder.at(text))
}

// at judges a name whose links are followed: as it is written and, where it is a pattern, for what it may stand for.
func (k known) at(name string) zone {
	top, rest := parts(name)
	pattern := slices.IndexFunc(rest, func(part string) bool { return strings.ContainsAny(part, "*?[") })
	if pattern < 0 {
		return k.under(name, nil)
	}
	fixed := filepath.Join(append([]string{top}, rest[:pattern]...)...)
	worst := k.under(fixed, rest[pattern:])
	if worst == inside {
		return worst
	}
	// A file may have such a name.
	if _, err := k.look.lstat(name); err == nil {
		worst = max(worst, k.under(name, nil))
	}
	for _, link := range k.look.linksIn(fixed) {
		if globs(rest[pattern], filepath.Base(link)) {
			if real, ok := k.look.lands(filepath.Join(append([]string{link}, rest[pattern+1:]...)...)); !ok || k.at(real) == inside {
				return inside
			}
		}
	}
	return worst
}

// under judges a folder's name and the pattern of what is asked for in there, if there is one.
func (k known) under(name string, pattern []string) zone {
	info, _ := k.look.stat(name)
	if info != nil && info.Mode().IsRegular() && k.linked(info) {
		return inside
	}
	for _, at := range lineage(name) {
		info, _ := k.look.stat(at)
		if slices.ContainsFunc(k.own, func(one spot) bool { return one.is(at, info) }) {
			return elsewhere
		}
		if k.root.is(at, info) || slices.ContainsFunc(k.socket, func(one spot) bool { return one.is(at, info) }) {
			return inside
		}
	}
	here := spot{names: []string{name}, info: info}
	for _, way := range k.closedNames() {
		line := lineage(way)
		for at, folder := range line {
			info, _ := k.look.stat(folder)
			if at == 0 || !here.is(folder, info) {
				continue
			}
			if pattern == nil {
				return above
			}
			// The names from there down to the folder, the nearest last.
			var down []string
			for _, one := range line[:at] {
				down = append([]string{filepath.Base(one)}, down...)
			}
			return matches(pattern, down)
		}
	}
	return elsewhere
}

// closedNames are the names of every closed folder: the one that holds the tokens, and the one of the socket.
func (k known) closedNames() []string {
	names := slices.Clone(k.root.names)
	for _, one := range k.socket {
		names = append(names, one.names...)
	}
	return names
}

// linked says whether a file is another name of one of those at the top of the folder, the tokens' first.
func (k known) linked(file fs.FileInfo) bool {
	return slices.ContainsFunc(k.files, func(one fs.FileInfo) bool { return os.SameFile(one, file) })
}

// matches says how far a pattern reaches down the names that lead to the folder.
func matches(pattern, down []string) zone {
	for at, name := range down {
		if at == len(pattern) {
			return above
		}
		if strings.Contains(pattern[at], "**") {
			return inside
		}
		if !globs(pattern[at], name) {
			return elsewhere
		}
	}
	return inside
}
