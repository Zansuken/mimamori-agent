package drive

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
)

// Commands and calls, for closed.go. A command is judged by its text, as each shell would cut it (closed_shell.go).
// What can't be told, a variable's value or another command's output, is refused where it could lead to the closed
// part. A program that builds a path in pieces is not recognized, and decision 0121 says so.

const (
	// maxScripts is how deep commands may hold commands, and maxFolders how many folders one may run in, before the
	// judge gives up and refuses.
	maxScripts = 8
	maxFolders = 32
)

var (
	// homely is a text that asks for the home folder in one of the ways programs do.
	homely = regexp.MustCompile(`(?i)~|\bhome\b|userprofile|homepath|homedir|homedirectory|expanduser|getfolderpath|chdir|currentdirectory|current_dir`)
	// ownFolder is the folder's name as a whole part of a path.
	ownFolder = regexp.MustCompile(`(?i)\.mimamori([^\w.-]|$)`)
	climbs    = regexp.MustCompile(`(?:\.\./)*\.\.`)
	// ticked is a command whose output is put in its place, as sh also writes it.
	ticked  = regexp.MustCompile("`([^`]+)`")
	slashes = regexp.MustCompile(`([^\s'"=(,;|&<>])/{2,}`)
	// moves say where the commands after them run, and backs go where one was before.
	moves = []string{"cd", "chdir", "pushd", "set-location", "sl", "push-location"}
	backs = []string{"popd", "pop-location"}
	// loops are what may run a command more than once, or not at all.
	loops = []string{
		"if", "while", "until", "for", "foreach", "foreach-object", "%", "case", "select", "function", "trap", "alias", "set-alias",
		"doskey", "switch", "try", "do", "coproc",
	}
	// starts say where one command runs: sure for the tools that are known to read them so.
	starts = []string{"-C", "--directory", "--cwd", "--prefix", "-WorkingDirectory", "--chdir"}
	sure   = []string{
		"git", "make", "gmake", "tar", "bsdtar", "npm", "npx", "pnpm", "yarn", "bun", "ninja", "env", "go", "cargo", "just", "cmake", "ctest", "uv",
	}
	wrappers = []string{
		"sudo", "doas", "xargs", "time", "command", "env", "nohup", "exec", "builtin", "timeout", "nice", "then", "do", "else", "elif", "if",
		"while", "until", "!", "&", "{", "}",
	}
	deepTools = []string{
		"rg", "ripgrep", "ag", "ack", "find", "fd", "fdfind", "tree", "du", "tar", "bsdtar", "zip", "7z", "7za", "rsync", "robocopy", "rclone",
		"ncdu", "cpio", "pax", "forfiles", "scp", "compress-archive",
	}
	scripted = []string{
		"sh", "bash", "zsh", "dash", "ksh", "fish", "powershell", "pwsh", "cmd", "wsl", "eval", "iex", "invoke-expression", "invoke-command",
		"python", "python3", "py", "node", "bun", "deno", "perl", "ruby", "php", "su", "start-process", "watch", "ssh", "lua", "osascript", "busybox",
		"alias", "set-alias", "doskey", "trap", "parallel", "script", "expect", "awk", "gawk", "vim", "vi", "nvim", "ex", "emacs", "make", "npx",
	}
	// carriers come before a command given as one word.
	carriers = []string{"-c", "--command", "--exec", "-exec", "-x", "foreach", "--exec-batch", "--upload-pack", "--receive-pack", "--extcmd"}
	// aliased give a folder another name, which later commands would use.
	aliased = []string{"ln", "mklink", "mount", "bindfs", "subst", "new-psdrive", "new-item", "ni", "junction", "mount_nullfs", "fusermount"}
	boxes   = []string{"docker", "podman", "nerdctl", "docker-compose"}
	// climbing are the tools of a Unix whose short options may stand together.
	climbing = []string{"grep", "egrep", "fgrep", "zgrep", "ls", "cp", "rm", "chmod", "chown", "chgrp", "diff", "zip", "scp", "setfacl"}
	// native are tools that read a pattern themselves, and look for it in the folders under its own.
	native = []string{"gci", "dir", "ls", "sls", "findstr", "del", "erase", "ri", "rd", "rmdir", "xcopy", "where", "attrib", "icacls", "takeown", "copy", "cpi", "cp", "gi", "gc", "cat", "type"}
	// fed take the folders they go through from another command, and lists go down one folder more each time.
	fed       = []string{"xargs", "parallel"}
	lists     = []string{"gci", "dir", "ls", "get-childitem"}
	archives  = regexp.MustCompile("^-[a-zA-Z]*a[a-zA-Z]*$|^--archive$")
	recursive = regexp.MustCompile(`^-[a-zA-Z]{0,3}[rR][a-zA-Z]{0,3}$|^--rec[a-z]*$|^--dereference-r[a-z-]*$|^--directories=rec|` +
		`(?i)^-re?c?u?r?s?e?(:.*)?$|^-dep?t?h?(:.*)?$|^(/[a-z:-]+)*/[ser](/.*)?$`)
	cluster = regexp.MustCompile(`^-[a-zA-Z]*[rR][a-zA-Z]*$`)
	inStr   = regexp.MustCompile(`(?i)^/[a-z]*s[a-z]*(/.*)?$`)
	// walks is a program's source that goes through folders.
	walks = regexp.MustCompile(`(?i)walk|glob|readdir|scandir|listdir|opendir|recurs|enumerate(files|dir)|get(files|director)`)
	// everywhere is .NET going through folders.
	everywhere = regexp.MustCompile(`(?i)\balldirectories\b|recursesubdirectories`)
	// namers print names of what they were let go through, or a word of their own.
	namers = []string{
		"git", "ls", "find", "fd", "fdfind", "rg", "grep", "mktemp", "which", "command", "go", "npm", "pnpm", "yarn", "date", "basename", "seq", "wc",
		"whoami", "hostname", "uname", "id", "nproc", "head", "tail", "sort", "uniq", "get-command", "get-date", "tty",
	}
	assigned = regexp.MustCompile(`^\$?(?:(?i:env|global|script|local|private):)?([A-Za-z_]\w*)\+?=((?s).*)$`)
	// given are the commands that put a value in a variable they name.
	given = regexp.MustCompile(`(?i)\b(read|mapfile|readarray|printf\s+-v|set-variable|sv|new-variable|nv|getopts|let|unset|declare\s+-n|local\s+-n|tee-object|tee|outvariable|ov)\b[^\n;|&]*`)
	// pairs are what a word is cut at: an option's value, a list's items, a program's own quotes.
	pairs  = "=:,;@([{\"'|<>"
	closer = ":,;)]}\"'|<>"
	// asIs is what cuts a text of several words that is no command.
	asIs = " \t\r\n\"'`()<>|;&,={}[]"
)

// run is one text judged as commands.
type run struct {
	closure
	text string
	// values are what each variable is given in the text, and told what is known of each.
	values map[string][]string
	told   map[string][]string
	// loose: some command here may be run any number of times, or not at all.
	loose bool
	depth int
	// lenient: the text is only what a file will hold.
	lenient bool
	// ends are the folders a command may be left in.
	ends []string
}

// command says whether a command's text names the closed part, or searches from above it.
func (c closure) command(text, cwd string) bool {
	_, closed := c.looking().script(text, []string{cwd}, nil, 0, false)
	return closed
}

// script judges a text as commands that may run in any of these folders. It returns those it may end in.
func (c closure) script(text string, from []string, values map[string][]string, depth int, lenient bool) ([]string, bool) {
	if strings.TrimSpace(text) == "" {
		return from, false
	}
	if depth > maxScripts || len(from) > maxFolders || c.look.over() {
		return from, true
	}
	key := fmt.Sprintf("%t\x00%s\x00%s", lenient, strings.Join(from, "\x00"), text)
	if ends, ok := c.look.scripts[key]; ok && len(values) == 0 {
		return ends, false
	}
	for _, folder := range from {
		// Quotes cut a word in a program's source, and join its parts in a command.
		if c.named(text, "", folder) || c.named(text, " ", folder) || c.named(ticked.ReplaceAllString(text, "($1)"), "", folder) {
			return from, true
		}
	}
	ends := from
	how := []shell{unixShell, powerShell}
	if windows {
		how = append(how, cmdShell)
	}
	for _, one := range how {
		cut := cutScript(text, one)
		if one != unixShell && cut.docs {
			// No text for this shell.
			continue
		}
		r := run{closure: c, text: text, values: map[string][]string{}, told: map[string][]string{}, depth: depth, lenient: lenient}
		for name, all := range values {
			r.values[name] = slices.Clone(all)
		}
		if r.judge(cut, from, one) {
			return from, true
		}
		ends = union(ends, r.ends)
	}
	if len(values) == 0 {
		c.look.scripts[key] = ends
	}
	return ends, false
}

func union(all []string, more []string) []string {
	all = slices.Clone(all)
	for _, one := range more {
		if !slices.Contains(all, one) {
			all = append(all, one)
		}
	}
	return all
}

// judge goes through the commands of a text, with the folders each may run in: one that was gone to for certain takes
// the place of those before, any other is one more.
func (r *run) judge(cut script, from []string, how shell) bool {
	r.loose = cut.blocks
	for at, one := range cut.steps {
		r.assigns(one)
		r.loose = r.loose || len(one.words) > 0 && slices.Contains(loops, programOf(one.words[0].text())) ||
			// A function, as sh writes it.
			one.op == "(" && len(one.words) > 0 && at+1 < len(cut.steps) && cut.steps[at+1].op == ")" && len(cut.steps[at+1].words) == 0
	}
	type outer struct {
		now, begun, failed []string
	}
	now, begun, seen := from, from, from
	var failed []string
	var stack []outer
	// alone: nothing but certain moves ran before, so that what follows runs.
	alone, piped := true, false
	if everywhere.MatchString(r.text) && slices.ContainsFunc(from, func(folder string) bool { return r.namesAbove(cut.steps, folder) }) {
		return true
	}
	for at, one := range cut.steps {
		if len(now) > maxFolders || r.look.over() {
			return true
		}
		before, moved, certain := now, false, true
		var after []string
		for _, folder := range before {
			went, all, closed := r.step(cut, at, folder, seen, how)
			if closed {
				return true
			}
			if went != nil {
				moved = true
				certain = certain && all
				after = union(after, went)
			}
		}
		inPipe := piped || one.op == "|"
		if moved {
			if inPipe || r.loose || !alone || !certain {
				failed = union(failed, before)
			}
			if now = after; inPipe || r.loose {
				now = union(now, before)
			}
			seen = union(seen, now)
		} else if len(one.words) > 0 {
			alone = false
			// What it was given to run may have moved.
			now = union(now, r.ends)
			seen = union(seen, now)
		}
		r.ends = nil
		piped = one.op == "|"
		switch one.op {
		case "||":
			now, alone = union(now, failed), false
		case ";":
			now, failed = union(now, failed), nil
			begun = now
		case "&":
			now, failed, alone = union(union(now, failed), begun), nil, false
			begun = now
		case "(":
			stack = append(stack, outer{now, begun, failed})
			begun, failed = now, nil
		case ")":
			alone = false
			if len(stack) > 0 {
				last := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				now, begun, failed = union(last.now, union(now, failed)), last.begun, last.failed
			}
		}
	}
	r.ends = union(now, failed)
	for _, text := range cut.inner {
		if _, closed := r.script(text, seen, r.values, r.depth+1, false); closed {
			return true
		}
	}
	for _, folder := range seen {
		for _, note := range cut.notes {
			if r.texts(note, folder) {
				return true
			}
		}
	}
	return false
}

// step judges one command from one folder. It returns the folders it goes to, if it goes, and whether that is certain.
func (r *run) step(cut script, at int, folder string, seen []string, how shell) ([]string, bool, bool) {
	one := cut.steps[at]
	for _, text := range one.input {
		// What `cat` is given is what a file will hold; any other program may run it.
		data := len(one.words) > 0 && slices.Contains([]string{"cat", "tee"}, programOf(one.words[0].text())) && one.op != "|"
		if _, closed := r.script(text, []string{folder}, nil, r.depth+1, data); closed || r.texts(text, folder) {
			return nil, false, true
		}
	}
	var words []string
	to := false
	for _, w := range one.words {
		for _, reading := range r.readings(w, folder) {
			if w.target {
				to = to || !strings.EqualFold(reading, "/dev/null") && !strings.EqualFold(reading, "$null") && !strings.EqualFold(reading, "nul")
				if r.reaches(reading, folder) {
					return nil, false, true
				}
				continue
			}
			words = append(words, reading)
		}
	}
	if len(words) == 0 {
		return nil, false, false
	}
	first := slices.IndexFunc(words, func(word string) bool {
		return !slices.Contains(wrappers, strings.ToLower(word)) && !strings.HasPrefix(word, "-") && !assigned.MatchString(word)
	})
	if first < 0 {
		first = 0
	}
	name := programOf(words[first])
	if slices.Contains(backs, name) {
		return union(seen, nil), false, false
	}
	if slices.Contains(moves, name) {
		went, certain, closed := r.moves(words[first+1:], folder, seen)
		return went, certain && !to && first == 0, closed
	}
	if slices.ContainsFunc(words, func(word string) bool { return slices.Contains(fed, programOf(word)) }) ||
		at > 0 && cut.steps[at-1].op == "|" && (strings.Contains(name, "-") || slices.Contains(native, name)) {
		// What it goes through may be any word before it.
		if (r.goesDeep(words, first) || slices.Contains(lists, name)) && r.namesAbove(cut.steps[:at+1], folder) {
			return nil, false, true
		}
	} else if at > 0 && cut.blocks && slices.Contains(lists, name) && r.namesAbove(cut.steps[:at], folder) {
		return nil, false, true
	}
	if at > 0 && cut.steps[at-1].op == "|" && slices.Contains(scripted, name) {
		// It may run what it is given.
		for _, before := range cut.steps[:at] {
			for _, w := range before.words {
				if slices.ContainsFunc(r.readings(w, folder), func(text string) bool {
					return r.runs(text, folder) || strings.Contains(text, `\n`) && r.runs(strings.ReplaceAll(text, `\n`, "\n"), folder)
				}) {
					return nil, false, true
				}
			}
		}
	}
	return nil, false, r.plain(words, first, folder, how)
}

// namesAbove says whether commands name a folder that is above the closed part.
func (r *run) namesAbove(steps []step, folder string) bool {
	for _, before := range steps {
		for _, w := range before.words {
			for _, reading := range r.readings(w, folder) {
				if slices.ContainsFunc(pieces(reading), func(part string) bool { return r.search(part, folder) }) {
					return true
				}
			}
		}
	}
	return false
}

// moves is where a `cd` goes.
func (r *run) moves(words []string, folder string, seen []string) ([]string, bool, bool) {
	certain := !r.loose && os.Getenv("CDPATH") == "" && !strings.Contains(r.text, "CDPATH")
	var to []string
	for _, word := range words {
		switch lower := strings.ToLower(word); {
		case word == "-":
			return union(seen, []string{string(gap)}), false, false
		case word == "--" || word == "-P" || word == "-L" || lower == "/d" || lower == "-path" || lower == "-literalpath":
		case strings.HasPrefix(word, "-") && len(word) > 1:
			certain = false
			if _, value, ok := strings.Cut(word, ":"); ok {
				to = append(to, value)
			}
		default:
			to = append(to, word)
		}
	}
	if len(to) == 0 {
		// Home for sh, and nowhere for cmd.
		return []string{r.Home, folder}, false, false
	}
	if strings.Contains(r.text, "CDPATH") {
		to = append(to, string(gap)+"/"+to[0])
	}
	var went []string
	for _, one := range to {
		if r.path(one, folder) {
			return nil, false, true
		}
		at := r.from(one, folder)
		certain = certain && len(to) == 1 && !startsUnknown(at) && !strings.ContainsAny(at, "*?[") && !gapped(at)
		if certain {
			info, err := r.look.stat(at)
			certain = err == nil && info.IsDir() && strings.EqualFold(filepath.VolumeName(at), filepath.VolumeName(folder))
		}
		went = union(went, []string{at})
		if r.loose && !startsUnknown(at) && (strings.Contains(one, "..") || gapped(one)) {
			// As many times as it is run.
			for _, above := range lineage(at) {
				if r.path(above, folder) {
					return nil, false, true
				}
				went = union(went, []string{above})
			}
		}
	}
	return went, certain, false
}

// reaches says whether a word names something in the closed part, itself or in one of the pieces it may hold.
func (r *run) reaches(word, folder string) bool {
	return slices.ContainsFunc(pieces(word), func(part string) bool { return r.path(part, folder) })
}

// texts judges a text of several words that no shell would run: each that looks like a path.
func (r *run) texts(text, folder string) bool {
	return slices.ContainsFunc(strings.FieldsFunc(text, func(c rune) bool { return strings.ContainsRune(asIs, c) }), func(part string) bool {
		return strings.ContainsAny(part, `/\`) && r.path(part, folder)
	})
}

// plain judges a command that goes nowhere.
func (r *run) plain(words []string, first int, folder string, how shell) bool {
	name := programOf(words[first])
	cwds := []string{folder}
	for at, word := range words {
		option, value, ok := strings.Cut(word, "=")
		if !ok && at+1 < len(words) {
			value, ok = words[at+1], true
		}
		if ok && slices.Contains(starts, option) {
			if there := r.from(value, folder); slices.Contains(sure, name) {
				cwds = []string{there}
			} else {
				cwds = union(cwds, []string{there})
			}
			// From there on, the next one counts from this one.
			folder = cwds[len(cwds)-1]
		}
	}
	if slices.Contains(words, "-execdir") || slices.Contains(words, "-okdir") {
		// From the folder that holds each file, the one above for the first.
		cwds = union(cwds, []string{r.from("..", folder)})
	}
	for _, cwd := range cwds {
		if r.wordsReach(words, name, cwd) || r.goes(words, first, name, cwd, how) {
			return true
		}
	}
	return false
}

func (r *run) wordsReach(words []string, name, cwd string) bool {
	runs := false
	for at, word := range words {
		if r.look.over() || r.reaches(word, cwd) {
			return true
		}
		if at > 0 {
			before := programOf(words[at-1])
			runs = runs || slices.Contains(scripted, before)
			if _, searches := flags[name]; !searches && slices.Contains(carriers, before) && r.runs(word, cwd) {
				return true
			}
		}
		if strings.ContainsAny(word, " \t\n;|&") {
			if r.texts(word, cwd) {
				return true
			}
			_, value, ok := strings.Cut(word, "=")
			switch {
			case runs, strings.HasPrefix(word, "!"):
				if r.runs(strings.TrimPrefix(word, "!"), cwd) || walks.MatchString(word) && r.walked(word, cwd) {
					return true
				}
			case ok && (strings.HasPrefix(value, "!") || assigned.MatchString(word)):
				if r.runs(strings.TrimPrefix(value, "!"), cwd) {
					return true
				}
			}
		}
		if at+1 < len(words) && encodes(word) && slices.ContainsFunc(words[:at], func(one string) bool {
			return slices.Contains([]string{"powershell", "pwsh"}, programOf(one))
		}) {
			if text, ok := decoded(words[at+1]); !ok || r.runs(text, cwd) {
				return true
			}
		}
	}
	return false
}

// runs judges a word that is run as commands.
func (r *run) runs(text, cwd string) bool {
	if !strings.ContainsAny(text, " \t\n;|&") {
		return false
	}
	ends, closed := r.script(text, []string{cwd}, r.values, r.depth+1, false)
	r.ends = union(r.ends, ends)
	return closed
}

// walked says whether a program that goes through folders names one that is above the closed part.
func (r *run) walked(text, cwd string) bool {
	return slices.ContainsFunc(strings.FieldsFunc(text, func(c rune) bool { return strings.ContainsRune(asIs, c) }), func(part string) bool {
		return (strings.ContainsAny(part, `/\~`) || drive.MatchString(part) || part == "..") && r.search(part, cwd)
	})
}

// goesDeep says whether a command goes through whole folders.
func (r *run) goesDeep(words []string, first int) bool {
	name := programOf(words[first])
	return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(deepTools, programOf(word)) }) || recurses(words[first:], name)
}

// recurses reads the options that have a tool go through whole folders.
func recurses(words []string, name string) bool {
	together := false
	for at, word := range words {
		program := programOf(word)
		together = together || slices.Contains(climbing, program)
		switch {
		case recursive.MatchString(word) && !strings.HasSuffix(strings.ToLower(word), ":false"),
			together && cluster.MatchString(word),
			program == "findstr" && slices.ContainsFunc(words[at:], inStr.MatchString),
			(word == "-d" || word == "--directories") && at+1 < len(words) && strings.HasPrefix("recurse", words[at+1]) && words[at+1] != "",
			program == "cp" && slices.ContainsFunc(words, archives.MatchString):
			return true
		}
	}
	return false
}

// goes judges what a command goes through, or gives another name to.
func (r *run) goes(words []string, first int, name, cwd string, how shell) bool {
	if at := slices.IndexFunc(words, func(word string) bool { return programOf(word) == "git" }); at >= 0 && at+1 < len(words) {
		if r.gitSweeps(words[at+1:], cwd) {
			return true
		}
		if at <= first {
			return false
		}
	}
	above := func(word string) bool {
		return slices.ContainsFunc(pieces(word), func(part string) bool { return r.search(part, cwd) })
	}
	if slices.Contains(aliased, name) && slices.ContainsFunc(words[first+1:], above) {
		return true
	}
	if slices.Contains(boxes, name) && slices.ContainsFunc(words[first+1:], func(word string) bool {
		return strings.ContainsAny(word, `/\~`+string(gap)) && strings.ContainsAny(word, ":=") && above(word)
	}) {
		return true
	}
	for at, word := range words {
		tool := programOf(word)
		if !slices.Contains(deepTools, tool) || how == cmdShell && tool == "find" {
			continue
		}
		if r.sweeps(tool, words[at+1:], cwd) {
			return true
		}
	}
	if slices.Contains(deepTools, name) || !recurses(words[first:], name) {
		return false
	}
	if tool := slices.IndexFunc(words, func(word string) bool { _, ok := flags[programOf(word)]; return ok }); tool >= first {
		// Behind a program that runs it.
		first, name = tool, programOf(words[tool])
	}
	return r.sweeps(name, words[first+1:], cwd)
}

// readings are what a word may be, once a shell has filled it in.
func (r *run) readings(w word, folder string) []string {
	all := []string{""}
	known := true
	for _, one := range w.frags {
		var next []string
		switch one.kind {
		case plainText:
			next = []string{one.text}
		case aVariable:
			next = r.valuesOf(one.text, folder)
			if one.other != "" {
				next = union(next, []string{one.other})
			}
		case anOutput:
			next = r.outputs(one.text, folder)
		}
		known = known && one.kind == plainText
		var longer []string
		for _, before := range all {
			for _, after := range next {
				longer = append(longer, before+after)
			}
		}
		if len(longer) > maxReadings {
			longer = nil
			for _, before := range all {
				longer = append(longer, before+string(gap))
			}
		}
		all = longer
	}
	if known {
		return all
	}
	var words []string
	for _, one := range all {
		if r.lenient && gapped(one) {
			// Nothing runs it from here.
			continue
		}
		if one != "" {
			words = append(words, one)
		}
		if parts := strings.Fields(one); w.split && len(parts) > 1 {
			words = append(words, parts...)
		}
	}
	return words
}

// assigns keeps what a command gives to variables.
func (r *run) assigns(one step) {
	put := func(name, value string) {
		if name = strings.ToLower(name); !slices.Contains(r.values[name], value) {
			r.values[name] = append(r.values[name], value)
		}
	}
	for at, w := range one.words {
		text := w.text()
		if found := assigned.FindStringSubmatch(text); found != nil && !strings.HasPrefix(text, "-") {
			// Its own variables are read with their values, where it is used.
			for _, value := range r.raw(w, len(text)-len(found[2])) {
				put(found[1], value)
			}
			if strings.Contains(text, "+=") {
				put(found[1], string(gap))
			}
			continue
		}
		if at+1 < len(one.words) && one.words[at+1].text() == "=" {
			// PowerShell's `$x = 'a'`.
			name := text
			if len(w.frags) == 1 && w.frags[0].kind == aVariable {
				name = w.frags[0].text
			}
			for _, value := range one.words[at+2:] {
				for _, reading := range r.raw(value, 0) {
					put(name, reading)
				}
			}
			if len(one.words) != at+3 {
				put(name, string(gap))
			}
		}
		if at+1 < len(one.words) && strings.EqualFold(one.words[at+1].text(), "in") {
			name := text
			if len(w.frags) == 1 && w.frags[0].kind == aVariable {
				name = w.frags[0].text
			}
			for _, value := range one.words[at+2:] {
				for _, reading := range r.raw(value, 0) {
					put(name, reading)
				}
			}
			if len(one.words) == at+2 {
				put(name, string(gap))
			}
		}
	}
	if len(one.words) > 0 {
		// PowerShell cuts `$x='a'` after the name.
		first := one.words[0]
		if len(first.frags) > 1 && first.frags[0].kind == aVariable && first.frags[1].kind == plainText {
			if value, ok := strings.CutPrefix(first.frags[1].text, "="); ok {
				rest := word{frags: append([]frag{{text: value}}, first.frags[2:]...)}
				for _, reading := range r.raw(rest, 0) {
					put(first.frags[0].text, reading)
				}
				if len(one.words) > 1 {
					put(first.frags[0].text, string(gap))
				}
			}
		}
	}
}

// raw is a value as it is given, after skip bytes of its text. A variable in it is read where it can be.
func (r *run) raw(w word, skip int) []string {
	var frags []frag
	for _, one := range w.frags {
		if one.kind == plainText && skip > 0 {
			n := min(skip, len(one.text))
			one.text = one.text[n:]
			skip -= n
		}
		frags = append(frags, one)
	}
	return r.readings(word{frags: frags}, r.Dir)
}

// valuesOf is what a variable may hold: what the text gives it, or what it has here.
func (r *run) valuesOf(name, folder string) []string {
	lower := strings.ToLower(name)
	switch lower {
	case "true", "false":
		return []string{lower}
	case "null":
		return []string{""}
	case "_", "oldpwd", "psitem", "args", "input", "matches", "pscmdlet":
		return []string{string(gap)}
	case "pwd":
		return union([]string{folder}, r.values[lower])
	}
	if told, ok := r.told[lower]; ok {
		return union(told, r.values[lower])
	}
	var all []string
	if lower == "home" || lower == "userprofile" {
		all = append(all, r.Home)
	} else if value, ok := os.LookupEnv(name); ok {
		all = append(all, value)
	} else if len(r.values[lower]) == 0 {
		all = append(all, string(gap))
	}
	if strings.Contains(strings.ToLower(r.text), lower) {
		mentions := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
		if slices.ContainsFunc(given.FindAllString(r.text, -1), mentions.MatchString) {
			all = append(all, string(gap))
		}
	}
	r.told[lower] = all
	return union(all, r.values[lower])
}

// outputs is what a command would print, where that can be told.
func (r *run) outputs(text, folder string) []string {
	cut := cutScript(text, unixShell)
	unknown := []string{string(gap)}
	if len(cut.steps) == 0 || r.depth > maxScripts {
		return unknown
	}
	only := cut.steps[0]
	if len(cut.steps) == 1 && len(only.words) > 0 && len(only.input) == 0 {
		deeper := *r
		deeper.depth++
		var words []string
		for _, w := range only.words {
			if w.target {
				continue
			}
			readings := deeper.readings(w, folder)
			if len(readings) != 1 {
				return unknown
			}
			words = append(words, readings[0])
		}
		if len(words) == 0 {
			return unknown
		}
		last := words[len(words)-1]
		if last == "~" {
			last = r.Home
		}
		switch name := programOf(words[0]); {
		case name == "pwd", name == "get-location", name == "gl":
			return []string{folder}
		case name == "git" && len(words) == 3 && words[1] == "rev-parse" && words[2] == "--show-toplevel":
			if startsUnknown(folder) {
				return unknown
			}
			return []string{r.look.repository(folder)}
		case len(words) == 2 && (name == "echo" || name == "printf" || name == "write-output"):
			return []string{last}
		case len(words) == 2 && (name == "resolve-path" || name == "realpath"), len(words) == 3 && name == "readlink":
			if at, ok := absolute(last, folder); ok && !gapped(at) {
				return []string{at}
			}
		case len(words) == 2 && (name == "dirname" || name == "split-path"):
			if !gapped(last) {
				return []string{filepath.ToSlash(filepath.Dir(last))}
			}
		case len(words) == 1 && (strings.ContainsAny(last, `/\~`) || drive.MatchString(last)):
			// PowerShell's `$($x)`.
			return []string{last}
		}
	}
	if last := cut.steps[len(cut.steps)-1]; len(last.words) == 1 && last.words[0].text() == "pwd" &&
		!slices.ContainsFunc(cut.steps[:len(cut.steps)-1], func(one step) bool {
			return len(one.words) == 0 || !slices.Contains(moves, one.words[0].text())
		}) {
		// Where it goes, and says so.
		if ends, closed := r.script(text, []string{folder}, r.values, r.depth+1, false); !closed {
			return ends
		}
		return unknown
	}
	for _, one := range cut.steps {
		if len(one.words) == 0 || !slices.Contains(namers, programOf(one.words[0].text())) {
			return unknown
		}
	}
	return []string{string(fromList)}
}

// named looks for the folder's name anywhere in a text: a program's source given on the command line too.
func (c closure) named(text, quotes, cwd string) bool {
	flat := strings.NewReplacer(`"`, quotes, `'`, quotes, "`", "", "^", "", `\`, "/").Replace(text)
	flat = slashes.ReplaceAllString(flat, "$1/")
	home := filepath.ToSlash(c.Home)
	homes := []string{home}
	if drive.MatchString(home) {
		homes = append(homes, "/"+home[:1]+home[2:])
	}
	for _, one := range homes {
		// Its own name may hold a space, which would cut it.
		flat = regexp.MustCompile("(?i)"+regexp.QuoteMeta(one)).ReplaceAllLiteralString(flat, "~")
	}
	stops := func(r rune) bool { return strings.ContainsRune(" \t\r\n,;|&<>()=[]", r) }
	asked := homely.FindAllStringIndex(flat, -1)
	if ownFolder.MatchString(flat) {
		// So does a folder above, given on its own.
		for _, found := range climbs.FindAllStringIndex(flat, -1) {
			if c.search(flat[found[0]:found[1]], cwd) {
				asked = append(asked, found)
			}
		}
	}
	unsures := map[string]bool{}
	for _, found := range ownFolder.FindAllStringIndex(flat, -1) {
		if c.look.over() {
			return true
		}
		name := found[0] + len(".mimamori")
		start := strings.LastIndexFunc(flat[:found[0]], stops) + 1
		end := len(flat)
		if at := strings.IndexFunc(flat[name:], stops); at >= 0 {
			end = name + at
		}
		before, word := flat[start:found[0]], flat[start:end]
		if before != "" && !strings.HasSuffix(before, "/") {
			// A list of paths, `-v a:b`, or the end of another name.
			at := strings.LastIndexAny(before, ":@")
			if at < 0 || at != len(before)-1 {
				continue
			}
			before, word = "", word[at+1:]
		}
		if at := strings.Index(word[len(before):], ":"); at >= 0 {
			word = word[:len(before)+at]
		}
		if unsure(flat, before, unsures) || before != "" && start > 0 && flat[start-1] == ')' {
			return true
		}
		rooted := before != "" && before != "/" && (strings.ContainsAny(before[:1], "/~") || drive.MatchString(before))
		if c.path(word, cwd) || !rooted && slices.ContainsFunc(asked, func(at []int) bool { return at[1] <= start || at[0] >= end }) {
			return true
		}
	}
	return false
}

// unsure says whether a name starts with a variable whose value can't be told: not set here, or given in the text. told
// is what was said of those of this text.
func unsure(text, name string, told map[string]bool) bool {
	at := variable.FindStringIndex(name)
	if at == nil || at[0] != 0 {
		return false
	}
	found := strings.Trim(name[:at[1]], "${}%")
	found = found[strings.LastIndex(found, ":")+1:]
	if said, ok := told[found]; ok {
		return said
	}
	said := unknown(text, found)
	told[found] = said
	return said
}

func unknown(text, found string) bool {
	if regexp.MustCompile(`(?i)\b` + found + `\b\}?\s*(\+?=|in\b)|\bread\b.*\b` + found + `\b`).MatchString(text) {
		return true
	}
	if slices.Contains([]string{"home", "userprofile", "pwd"}, strings.ToLower(found)) {
		return false
	}
	_, set := os.LookupEnv(found)
	return !set
}

// programOf is a program's name out of a command's word.
func programOf(word string) string {
	word = strings.ToLower(filepath.ToSlash(word))
	return strings.TrimSuffix(word[strings.LastIndex(word, "/")+1:], ".exe")
}

// gitSweeps says whether a Git command goes through what the repository does not hold, from above the closed part: Git
// would put the files in the repository, or search them.
func (c closure) gitSweeps(words []string, cwd string) bool {
	at := slices.IndexFunc(words, func(word string) bool {
		return slices.Contains([]string{"add", "stage", "stash", "clean", "grep", "diff"}, word)
	})
	if at < 0 {
		return false
	}
	for before, word := range words[:at] {
		if folder, ok := strings.CutPrefix(word, "--work-tree="); ok {
			cwd = c.from(folder, cwd)
		} else if word == "--work-tree" {
			cwd = c.from(words[before+1], cwd)
		}
	}
	name, words := words[at], words[at+1:]
	has := func(options ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(options, word) })
	}
	switch {
	case has("--no-index"):
		if name == "grep" {
			return c.sweeps("git grep", words, cwd)
		}
		return c.sweeps(name, words, cwd)
	case name == "grep" && has("--untracked"), name == "clean",
		name == "stash" && (has("--include-untracked", "--all") || slices.ContainsFunc(words, func(word string) bool { return shortOf(word, "ua") })),
		(name == "add" || name == "stage") && (has("--all", "--no-ignore-removal", ":/", ":") || slices.ContainsFunc(words, func(word string) bool { return shortOf(word, "A") })):
		return c.search(c.look.repository(cwd), cwd)
	case name == "add" || name == "stage":
		return slices.ContainsFunc(words, func(word string) bool { return !strings.HasPrefix(word, "-") && c.search(word, cwd) })
	}
	return false
}

// shortOf says whether a word is short options, one of letters among them.
func shortOf(word, letters string) bool {
	return len(word) > 1 && word[0] == '-' && word[1] != '-' && strings.ContainsAny(word, letters)
}

// sweeps says whether what goes through whole folders starts above the closed part: from a folder it names, or from
// the one it runs in when it names none.
func (c closure) sweeps(name string, words []string, cwd string) bool {
	pattern, starts := folders(name, words)
	itself := strings.Contains(name, "-") || slices.Contains(native, name)
	given := false
	for at, word := range words {
		if at == pattern {
			continue
		}
		for _, part := range pieces(word) {
			if (starts[at] || !startsUnknown(part)) && c.search(part, cwd) {
				return true
			}
			// What reads a pattern itself looks for it in every folder under the pattern's own.
			if at := strings.LastIndexAny(part, `/\`); itself && at >= 0 && strings.ContainsAny(part[at:], "*?[") && c.search(part[:at+1], cwd) {
				return true
			}
		}
		if starts[at] && startsUnknown(word) {
			given = true
		} else if starts[at] {
			from, ok := absolute(c.expand(word, cwd), cwd)
			if ok && !startsUnknown(from) && !c.far(from) {
				_, err := c.look.lstat(from)
				given = given || err == nil
			}
		}
	}
	return !given && c.search(".", cwd)
}

var (
	// flags are the options that take no value, by tool: the letters that may stand together, then the long ones. What
	// isn't here is taken to have one.
	flags = map[string]string{
		"rg": "inlLcvwoHhaFPxsSuUNzpIb0", "ripgrep": "inlLcvwoHhaFPxsSuUNzpIb0", "ag": "inlLcvwHhaQsS", "ack": "inlLcvwoHhsrR",
		"grep": "inlLcvwoHhaFPxsrREbqzTyIUZG", "egrep": "inlLcvwoHhaFPxsrREbqzTyIUZG", "fgrep": "inlLcvwoHhaFPxsrREbqzTyIUZG",
		"git grep": "inlLcvwhHFPEIWpqaGz", "fd": "ilLaFpHsugI01", "fdfind": "ilLaFpHsugI01",
	}
	// valued are the letters and the options whose value is the next word.
	valued = map[string]string{
		"rg": "gtTABCmjMErd", "ripgrep": "gtTABCmjMErd", "ag": "ABCm", "ack": "ABCm", "grep": "ABCmdD", "egrep": "ABCmdD", "fgrep": "ABCmdD",
		"git grep": "ABCm", "fd": "etdjS", "fdfind": "etdjS",
	}
	longValued = []string{
		"--glob", "--iglob", "--type", "--type-not", "--max-count", "--context", "--after-context", "--before-context", "--threads",
		"--max-depth", "--include", "--exclude", "--exclude-dir", "--sort", "--extension",
	}
	longFlags = []string{
		"--hidden", "--no-ignore", "--follow", "--line-number", "--no-line-number", "--ignore-case", "--case-sensitive", "--smart-case",
		"--files-with-matches", "--files-without-match", "--count", "--fixed-strings", "--word-regexp", "--line-regexp", "--recursive",
		"--dereference-recursive", "--invert-match", "--only-matching", "--no-heading", "--heading", "--multiline", "--pcre2",
		"--extended-regexp", "--perl-regexp", "--basic-regexp", "--no-messages", "--with-filename", "--no-filename", "--json", "--vimgrep",
		"--text", "--quiet", "--silent", "--null", "--stats", "--trim", "--column", "--no-index", "--untracked", "--unrestricted", "--color",
	}
	// followable are the options of any other tool that a folder may follow.
	followable = regexp.MustCompile(`^-[aAcfhHlqrRsvxz1]+$|(?i)^-(path|literalpath|recurse|force|file|directory|hidden)$|^--(recursive|force|all|verbose)$|^--$`)
)

// folders reads the words after a tool that goes through whole folders: which one is only the text it looks for, or -1
// when that can't be told, and which may be where it starts.
func folders(name string, words []string) (pattern int, starts map[int]bool) {
	pattern, starts = -1, map[int]bool{}
	letters, searches := flags[name]
	if name == "find" {
		// Its tests come after the folders.
		for at, word := range words {
			if strings.HasPrefix(word, "-") && !slices.Contains([]string{"-H", "-L", "-P"}, word) {
				break
			}
			starts[at] = true
		}
		return pattern, starts
	}
	if !searches {
		for at, word := range words {
			starts[at] = !strings.HasPrefix(word, "-") && (at == 0 || !strings.HasPrefix(words[at-1], "-") || followable.MatchString(words[at-1]))
		}
		return pattern, starts
	}
	flag := func(word string) bool {
		if strings.HasPrefix(word, "--") {
			return strings.Contains(word, "=") || slices.Contains(longFlags, word)
		}
		return strings.Trim(word[1:], letters) == ""
	}
	takes := func(word string) bool {
		if strings.HasPrefix(word, "--") {
			return slices.Contains(longValued, word)
		}
		last := len(word) - 1
		return strings.ContainsAny(word[last:], valued[name]) && strings.Trim(word[1:last], letters) == ""
	}
	ended, texts, values, value := false, 0, 0, false
	for at, word := range words {
		switch {
		case value:
			value = false
		case word == "--" && !ended:
			ended = true
		case !ended && len(word) > 1 && word[0] == '-':
			if takes(word) {
				value = true
			} else if !flag(word) {
				values++
			}
			if !strings.HasPrefix(name, "fd") && givesPattern(word) {
				// The text comes with an option: every other word may be a folder.
				pattern, texts = -1, len(words)
			}
		default:
			if texts == 0 && values == 0 {
				pattern = at
			}
			// As many words as there are options with a value may be theirs, and one more is the text.
			starts[at] = texts > values
			texts++
		}
	}
	return pattern, starts
}

// givesPattern says whether an option of a search tool brings what to look for, or has it look for nothing.
func givesPattern(word string) bool {
	if strings.HasPrefix(word, "--") {
		return (strings.HasPrefix(word, "--reg") || strings.HasPrefix(word, "--fil")) && !strings.HasPrefix(word, "--files-with") ||
			word == "--type-list"
	}
	return strings.ContainsAny(word, "ef")
}

// from is the folder a command goes to.
func (c closure) from(to, cwd string) string {
	forms := c.forms(to, cwd)
	at, ok := absolute(forms[len(forms)-1], cwd)
	if !ok {
		return cwd
	}
	return textual(at)
}

// pieces are the names a word may hold: an option's or a variable's value, a list's items, what a program's source has
// between quotes.
func pieces(word string) []string {
	if word == "" {
		return nil
	}
	all := []string{word}
	if len(word) > 2 && word[0] == '-' && strings.ContainsAny(word, `/\~.$%*`+string(gap)+string(fromList)) {
		// An option and its value in one word, after one letter or a few.
		for at := 2; at < min(len(word), 5); at++ {
			all = append(all, word[at:])
		}
		if at := strings.IndexAny(word, `/\~.`+string(gap)+string(fromList)); at > 0 {
			all = append(all, word[at:])
		}
	}
	cuts := 0
	for at := 0; at < len(word)-1; at++ {
		if strings.IndexByte(pairs, word[at]) < 0 {
			continue
		}
		rest := word[at+1:]
		if cuts++; cuts <= maxReadings {
			all = append(all, rest)
		}
		if end := strings.IndexAny(rest, closer); end > 0 {
			all = append(all, rest[:end])
		}
	}
	if end := strings.IndexAny(word, closer); end > 0 {
		all = append(all, word[:end])
	}
	return all
}

// encodes says whether an option is PowerShell's -EncodedCommand, which it takes shortened.
func encodes(word string) bool {
	word = strings.ToLower(word)
	return len(word) > 1 && (word == "-ec" || strings.HasPrefix("-encodedcommand", word) || strings.HasPrefix("/encodedcommand", word))
}

func decoded(word string) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(word)
	if err != nil || len(raw)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(raw)/2)
	for at := range units {
		units[at] = uint16(raw[2*at]) | uint16(raw[2*at+1])<<8
	}
	return string(utf16.Decode(units)), true
}

var (
	// patched is a file's name in the text of a patch.
	patched = regexp.MustCompile(`(?m)^\s*\*\*\*[^:\n]*:[ \t]*(.+?)\s*$`)
	// ownTools are the agents' own tools, whose arguments are known: those that hold words are not read as paths.
	ownTools = []string{
		"read", "write", "edit", "multiedit", "notebookedit", "bash", "powershell", "monitor", "grep", "glob", "webfetch",
		"websearch", "task", "agent", "todowrite", "apply_patch", "patch", "shell", "exec_command", "update_plan", "list", "ls", "find",
		"codesearch", "skill", "question", "askuserquestion", "exitplanmode", "read_file", "write_file", "edit_file", "list_dir",
		"run_command", "run_terminal_command", "search_replace", "web_search", "web_fetch", "todo_write", "search_web", "ask_question",
		"invoke_subagent", "spawn_subagent",
	}
	// wordKeys are those arguments, in lower case and without underscores.
	wordKeys = []string{
		"content", "contents", "description", "explanation", "filetext", "instruction", "instructions", "message", "newstring", "newsource",
		"newtext", "oldstring", "oldtext", "prompt", "query", "question", "questions", "replacement", "summary", "text",
		"title", "todos", "toolsummary", "toolaction", "plan", "url", "allprompt",
	}
	commandKeys = []string{"command", "commands", "cmd", "commandline", "script", "chars"}
	// codeKeys hold what a tool that isn't known here may run.
	codeKeys   = []string{"code", "expression", "javascript", "js", "python", "shell", "function", "program"}
	folderKeys = []string{"cwd", "workdir", "workingdirectory", "workingdir"}
	// movedTools are the command tools that run in the folder closure.Moves names.
	movedTools = []string{"bash", "run_command"}
	// searchTools read whole folders, the one the turn runs in when none is said. Each has the arguments it takes that
	// folder from, spelt as the tool spells them: another spelling is one it doesn't know, and most ignore those.
	searchTools = map[string][]string{
		"grep": {"path"}, "glob": {"path"}, "find": {"path"}, "ls": {"path"}, "list": {"path"},
		"list_dir": {"target_directory", "DirectoryPath"}, "glob_file_search": {"target_directory"},
		"grep_search": {"SearchPath"}, "find_by_name": {"SearchDirectory"}, "codebase_search": {"TargetDirectories"}, "file_search": nil,
	}
	// nameTools look for names: what they look for is a path's pattern.
	nameTools = []string{"glob", "find", "find_by_name", "glob_file_search", "file_search"}
	// filterKeys narrow a search by names, and searchWords hold no name. Both as wordKeys are written.
	filterKeys  = []string{"include", "includes", "glob", "globs"}
	searchWords = []string{
		"pattern", "query", "outputmode", "type", "sort", "sortby", "extensions", "exclude", "excludes", "description", "explanation",
		"instruction", "toolaction", "toolsummary",
	}
	searching = regexp.MustCompile(`(?i)search|find|list|tree|grep|glob`)
)

func keyName(key string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
}

// call says whether a tool's call reaches the closed part, by the names its arguments hold.
func (c closure) call(tool string, input map[string]any, cwd string) bool {
	c = c.looking()
	from := []string{cwd}
	for key, value := range input {
		folder, ok := value.(string)
		if !ok || strings.TrimSpace(folder) == "" || !slices.Contains(folderKeys, keyName(key)) {
			continue
		}
		if c.path(folder, cwd) {
			return true
		}
		if key == c.Moves && slices.Contains(movedTools, strings.ToLower(tool)) {
			from[0] = c.from(folder, cwd)
			continue
		}
		// Most tools ignore an argument they don't know: the call is judged from both folders.
		from = append(from, c.from(folder, cwd))
	}
	return slices.ContainsFunc(from, func(at string) bool { return c.callFrom(strings.ToLower(tool), input, at) })
}

func (c closure) callFrom(tool string, input map[string]any, cwd string) bool {
	if own, ok := searchTools[tool]; ok {
		return c.searchCall(tool, own, input, cwd)
	}
	return c.holds(tool, input, cwd, !slices.Contains(ownTools, tool) && searching.MatchString(tool))
}

// searchCall judges a search: where it starts, then what it looks for there. own are the arguments that say where. The
// folder the call runs in is judged too when none says it, when several do, or when there is an argument that isn't
// known here, which may be one.
func (c closure) searchCall(tool string, own []string, input map[string]any, cwd string) bool {
	var starts, filters []string
	rest := map[string]any{}
	for key, value := range input {
		texts, plain := textsOf(value), keyName(key)
		switch value.(type) {
		case nil, bool, float64:
			// How a search shows what it finds.
			if !slices.Contains(own, key) {
				continue
			}
		}
		switch {
		case slices.Contains(own, key) && texts != nil:
			for _, text := range texts {
				if strings.TrimSpace(text) != "" {
					starts = append(starts, text)
				}
			}
		case slices.Contains(filterKeys, plain) && texts != nil,
			slices.Contains(nameTools, tool) && slices.Contains([]string{"pattern", "globpattern", "query"}, plain) && texts != nil:
			for _, text := range texts {
				if text = strings.TrimPrefix(text, "!"); text != "" {
					filters = append(filters, text)
				}
			}
		case !slices.Contains(searchWords, plain) || texts == nil:
			rest[key] = value
		}
	}
	if len(rest) > 0 && c.holds(tool, rest, cwd, true) {
		return true
	}
	from := make([]string, 0, len(starts)+1)
	for _, start := range starts {
		if trimmed := strings.TrimSpace(start); c.search(start, cwd) || c.search(trimmed, cwd) {
			return true
		}
		from = append(from, c.from(start, cwd))
	}
	if len(starts) != 1 || len(rest) > 0 {
		if c.search("", cwd) {
			return true
		}
		from = append(from, cwd)
	}
	return slices.ContainsFunc(filters, func(filter string) bool {
		return slices.ContainsFunc(from, func(at string) bool { return c.path(filter, at) })
	})
}

// textsOf is an argument's text, or its list of them. Nil when it holds anything else.
func textsOf(value any) []string {
	switch value := value.(type) {
	case string:
		return []string{value}
	case []any:
		all := make([]string, 0, len(value))
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return nil
			}
			all = append(all, text)
		}
		return all
	}
	return nil
}

// holds says whether an argument names the closed part, or is a command that reaches it. deep: a folder above it counts.
func (c closure) holds(tool string, input map[string]any, cwd string, deep bool) bool {
	known := slices.Contains(ownTools, tool)
	name := func(value string) bool {
		// Some tools trim the name they are given.
		trimmed := strings.TrimSpace(value)
		return c.path(value, cwd) || c.path(trimmed, cwd) || deep && c.search(trimmed, cwd)
	}
	var read func(key string, value any) bool
	read = func(key string, value any) bool {
		key = keyName(key)
		switch value := value.(type) {
		case string:
			if files := patched.FindAllStringSubmatch(value, -1); files != nil && !slices.Contains(wordKeys, key) {
				closed := slices.ContainsFunc(files, func(file []string) bool { return name(file[1]) })
				// Only what a patch tool is given is a patch. Elsewhere it may be a command, or a name that looks like one.
				if closed || tool == "apply_patch" || tool == "patch" {
					return closed
				}
			}
			switch {
			case slices.Contains(commandKeys, key):
				return c.command(value, cwd)
			case !known && slices.Contains(codeKeys, key):
				return c.command(value, cwd) || name(value)
			case known && slices.Contains(wordKeys, key):
				// An address may be this disk's.
				at := strings.Index(strings.ToLower(value), "file:")
				return key == "url" && at >= 0 && name(value[at:])
			}
			return name(value)
		case []any:
			if slices.Contains(commandKeys, key) {
				var words []string
				for _, item := range value {
					if word, ok := item.(string); ok {
						words = append(words, word)
					}
				}
				if c.words(words, cwd) {
					return true
				}
			}
			return slices.ContainsFunc(value, func(item any) bool { return read(key, item) })
		case map[string]any:
			if known && slices.Contains(wordKeys, key) {
				return false
			}
			for inner, item := range value {
				if strings.ContainsAny(inner, `/\`) && name(inner) || read(inner, item) {
					return true
				}
			}
		}
		return false
	}
	return read("", input)
}

// words judges a command that is given as its words.
func (c closure) words(words []string, cwd string) bool {
	var one step
	for _, text := range words {
		one.words = append(one.words, word{frags: []frag{{text: text}}})
	}
	r := run{closure: c, text: strings.Join(words, " "), values: map[string][]string{}, told: map[string][]string{}}
	return r.judge(script{steps: []step{one}}, []string{cwd}, unixShell)
}
