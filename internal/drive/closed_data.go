package drive

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Data that nothing runs (MIM-222, decision 0121): a here-document's text that only programs which run nothing are
// given, and a message given whole to Git or gh, are not read as paths. Bash cuts the call; anything that may run or
// fill in what is left out, and the call is judged whole, as closed_command.go always did. And what a refused call can
// change to pass, where that can be told.

var (
	// quiet are the programs that run nothing of what they are given, nor anything a file tells them to. PowerShell's
	// are named in lower case, as it reads them; no Unix program has their names.
	quiet = []string{
		"cat", "tee", "echo", "printf", "ls", "head", "tail", "wc", "grep", "cut", "tr", "uniq", "cd", "pushd", "popd", "pwd", "mkdir",
		"touch", "cp", "mv", "rm", "true", "apply_patch", "set-content", "add-content", "out-file", "tee-object", "write-output",
		"write-host", "out-null",
	}
	// writers are those of them that change what is on the disk.
	writers = []string{"tee", "mkdir", "touch", "cp", "mv", "rm", "apply_patch", "set-content", "add-content", "out-file", "tee-object"}
	// lineRange is the only `sed` script taken: `sed -n 1,80p`.
	lineRange = regexp.MustCompile(`^[0-9]+(,([0-9]+|\$))?p$`)
	// gitQuiet are the subcommands of Git a message may share a call with.
	gitQuiet = []string{"add", "commit", "tag", "status", "log", "diff", "show", "push", "fetch", "rev-parse", "branch", "switch"}
	// inlined are the options after which a program runs the next word as its source.
	inlined = []string{"-c", "-e", "-E", "-p", "--eval", "--print", "-command", "--command", "-r"}
	// hereText is PowerShell's literal here-string, which Bash reads as one text between single quotes too: so it holds
	// no single quote, nor any PowerShell takes for one (‘ ’ ‚ ‛), nor a double one of its own (“ ” „).
	hereText = regexp.MustCompile("^@'(\r?\n)([^'\u2018\u2019\u201a\u201b\u201c\u201d\u201e]*)(\r?\n)'@$")
	// patchHead is a line of a patch, as apply_patch reads it, that names a file.
	patchHead = regexp.MustCompile(`^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$`)
)

// Hints: what the agent is told to change, after the first sentence of closedWhy. None names a path.
const (
	hintWriteThenRun = "It couldn't tell what the rest of the command does with the text it writes. Write the file in a " +
		"command of its own, or with your file tool, then run what needs it in the next command."
	hintEditTool = "It couldn't tell that the text this command writes is only text. Write the file with your edit tool."
	hintInline   = "It couldn't tell what the script given inline opens. Make the change with your edit tool, or save the " +
		"script as a file in your worktree and run that file."
	hintFullPath = "A cd in it may not happen, and a path with .. would then start from where the command began, from " +
		"where it leads into that folder. Give each cd the full path of where it goes, and write each path with .. in full too."
)

// parts of a call that are data, and how sure that is.
type parted struct {
	runes []rune
	// heredocs and heres (PowerShell's here-strings) are texts given to programs that run nothing; messages are those
	// given to Git or gh. inline are the sources a program is given to run, for a hint only.
	heredocs, heres, messages, inline []span
	// patched are the files the patches given to apply_patch name, each to be judged where the call starts.
	patched []string
	// others: a program that may run what it is given, or anything a file names. writes: something changes the disk.
	// gits: Git or gh, which run what a repository or a config names (a hook, a filter, a pager). moves: a step goes to
	// another folder, from where a patch's names would start.
	others, writes, gits, moves bool
}

// partsOf cuts a call as Bash does, and as PowerShell does when it holds a here-string, and finds its data. False when
// nothing of it can be left out. anyOS: on Windows too, for a hint only.
func partsOf(text string, anyOS bool) (parted, bool) {
	p := parted{runes: []rune(text)}
	if windows && !anyOS || !utf8.ValidString(text) || strings.ContainsAny(text, "\x00"+string(gap)+string(fromList)) {
		return p, false
	}
	cut := cutScript(text, unixShell)
	if cut.broken || len(cut.inner) > 0 {
		return p, false
	}
	var bodies []span
	for _, one := range cut.steps {
		named := slices.ContainsFunc(one.words, func(w word) bool { return !w.target && p.raw(w) != "{" && p.raw(w) != "}" })
		for _, body := range one.bodies {
			// Bash and the cutter must agree on where each text ends: a plain end word, and the text on the next line.
			// A text given to no program may be no text at all: `((1<<2))` shifts a number.
			if !named || !plainMark.MatchString(string(p.runes[body.mark[0]:body.mark[1]])) ||
				strings.Count(string(p.runes[body.mark[1]:body.from]), "\n") != 1 {
				return p, false
			}
			bodies = append(bodies, body)
		}
	}
	if outside := p.blank(bodies); strings.Contains(outside, "((") || strings.Contains(outside, "$[") {
		// Arithmetic, where `<<` is a shift and starts no text.
		return p, false
	}
	if !p.classify(cut) {
		return p, false
	}
	if !strings.Contains(text, "@'") && !strings.Contains(text, `@"`) {
		return p, true
	}
	// PowerShell must read the same: the same here-strings, and nothing that runs.
	ps := cutScript(text, powerShell)
	if cut.docs || ps.broken || ps.blocks || len(ps.inner) > 0 {
		return p, false
	}
	q := parted{runes: p.runes}
	if !q.classify(ps) || !slices.Equal(p.heres, q.heres) {
		return p, false
	}
	p.others, p.writes, p.gits, p.moves = p.others || q.others, p.writes || q.writes, p.gits || q.gits, p.moves || q.moves
	p.inline = append(p.inline, q.inline...)
	p.patched = append(p.patched, q.patched...)
	return p, true
}

// classify finds the data of a call as one shell cuts it. False when it holds a patch apply_patch would not read as
// written here.
func (p *parted) classify(cut script) bool {
	for at, one := range cut.steps {
		var words []word
		for _, w := range one.words {
			if !w.target {
				words = append(words, w)
				continue
			}
			if target := w.text(); !w.plain() || target != "/dev/null" && target != "-" && strings.Trim(target, "0123456789") != "" {
				p.writes = true
			}
		}
		for len(words) > 0 && (p.raw(words[0]) == "{" || p.raw(words[0]) == "}") {
			words = words[1:]
		}
		next := ""
		if one.op == "|" && at+1 < len(cut.steps) && len(cut.steps[at+1].words) > 0 {
			next = strings.ToLower(cut.steps[at+1].words[0].text())
		}
		if len(words) > 0 && !slices.ContainsFunc(words, func(w word) bool { _, ok := p.hereOf(w); return !ok }) {
			// Here-strings alone: PowerShell passes them on, to the next command. One, at the start of a statement:
			// after `&` or `.`, PowerShell runs the program a text names, and the others are its arguments.
			if len(words) > 1 || !p.starts(words[0].from) {
				p.others = true
				continue
			}
			for _, w := range words {
				body, _ := p.hereOf(w)
				switch {
				case slices.Contains(scripted, programOf(next)):
					p.inline = append(p.inline, body)
				case next == "apply_patch" && !p.patch(string(p.runes[body.from:body.to])):
					return false
				default:
					p.heres = append(p.heres, body)
				}
			}
			continue
		}
		kind, reads := p.kind(words), false
		program := ""
		if len(words) > 0 {
			program = strings.ToLower(words[0].text())
		}
		p.moves = p.moves || slices.Contains(moves, program) || slices.Contains(backs, program)
		switch kind {
		case "git", "gh":
			p.gits = true
			reads = p.messagesOf(kind, words)
		case "other":
			p.others = true
			p.inlineOf(words)
		}
		for _, w := range words[min(1, len(words)):] {
			body, ok := p.hereOf(w)
			switch {
			case !ok:
			case kind == "" && program == "apply_patch" && !p.patch(string(p.runes[body.from:body.to])):
				return false
			case kind == "":
				p.heres = append(p.heres, body)
			case slices.Contains(scripted, programOf(program)):
				p.inline = append(p.inline, body)
			}
		}
		for nth, body := range one.bodies {
			literal := body.raw || !strings.ContainsAny(one.input[nth], "$`\\")
			switch {
			case body.from >= body.to:
			case kind == "" && literal && program == "apply_patch" && !p.patch(one.input[nth]):
				return false
			case kind == "" && literal:
				p.heredocs = append(p.heredocs, body)
			case reads && literal:
				p.messages = append(p.messages, body)
			case kind == "other" && slices.Contains(scripted, programOf(words[0].text())):
				p.inline = append(p.inline, body)
			}
		}
	}
	return true
}

// starts says whether what stands at from begins a statement: the text's start, a new line, `;`, `|` or `&&`, with only
// spaces between. A cutter drops a `&` before a word, which PowerShell reads as running it.
func (p *parted) starts(from int) bool {
	at := from - 1
	for at >= 0 && (p.runes[at] == ' ' || p.runes[at] == '\t') {
		at--
	}
	if at < 0 {
		return true
	}
	switch p.runes[at] {
	case '\n':
		// Unless a backquote ends the line before, which PowerShell joins to this one.
		before := at - 1
		if before >= 0 && p.runes[before] == '\r' {
			before--
		}
		return before < 0 || p.runes[before] != '`'
	case ';', '|':
		return true
	case '&':
		return at >= 1 && p.runes[at-1] == '&' && (at < 2 || p.runes[at-2] != '&')
	}
	return false
}

// hereOf is the text of a PowerShell here-string, where it stands, when a word is one that Bash reads alike.
func (p *parted) hereOf(w word) (span, bool) {
	found := hereText.FindStringSubmatch(p.raw(w))
	if found == nil || w.target {
		return span{}, false
	}
	from := w.from + 2 + len([]rune(found[1]))
	return span{from: from, to: from + len([]rune(found[2]))}, true
}

// patch keeps the files a patch names, as apply_patch reads it. False when a line is not one of a patch: the patch is
// then judged as the text it is.
func (p *parted) patch(text string) bool {
	began, ended := false, false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		switch {
		case !began && trimmed == "":
		case !began:
			if trimmed != "*** Begin Patch" {
				return false
			}
			began = true
		case ended:
			if trimmed != "" {
				return false
			}
		case strings.HasPrefix(trimmed, "***"):
			switch found := patchHead.FindStringSubmatch(trimmed); {
			case trimmed == "*** End Patch":
				ended = true
			case trimmed == "*** End of File":
			case found == nil:
				return false
			default:
				p.patched = append(p.patched, strings.TrimSpace(found[1]))
			}
		case line == "", strings.HasPrefix(line, "@@"), line[0] == '+', line[0] == '-', line[0] == ' ':
		default:
			return false
		}
	}
	return began && ended
}

// kind says what a command is: "" for one that runs nothing it is given, "git" and "gh" for those a message may go to,
// "other" for any other. The program is named alone, in plain letters: no path, no quote, no assignment before it.
func (p *parted) kind(words []word) string {
	if len(words) == 0 {
		return ""
	}
	name := words[0].text()
	if p.raw(words[0]) != name || !words[0].plain() {
		return "other"
	}
	switch lower := strings.ToLower(name); {
	case slices.Contains(quiet, name), strings.Contains(name, "-") && slices.Contains(quiet, lower):
		if slices.Contains(writers, lower) {
			p.writes = true
		}
		return ""
	case name == "sed" && len(words) > 2 && words[1].text() == "-n" && lineRange.MatchString(words[2].text()) &&
		!slices.ContainsFunc(words[3:], func(w word) bool { return strings.HasPrefix(w.text(), "-") }):
		return ""
	case name == "git" && len(words) > 1 && p.raw(words[1]) == words[1].text() && slices.Contains(gitQuiet, words[1].text()):
		return "git"
	case name == "gh" && len(words) > 2 && slices.Contains([]string{"pr", "issue"}, p.raw(words[1])) &&
		!slices.ContainsFunc(words, func(w word) bool {
			return slices.Contains([]string{"--web", "-w", "--editor", "-e"}, w.text())
		}):
		return "gh"
	}
	return "other"
}

// messagesOf keeps the messages a command of Git or gh is given whole between quotes. It says whether it reads one on
// its input, which a here-document then gives.
func (p *parted) messagesOf(kind string, words []word) bool {
	options := map[string][]string{"git": {"-m", "--message"}, "gh": {"-b", "--body", "-t", "--title"}}[kind]
	files := map[string][]string{"git": {"-F", "--file"}, "gh": {"-F", "--body-file"}}[kind]
	commit := kind == "git" && slices.Contains([]string{"commit", "tag"}, words[1].text())
	if kind == "git" && !commit {
		if slices.ContainsFunc(words[2:], func(w word) bool { return !w.plain() || runner(w.text()) }) {
			// It may run a text it names, or that is already given: the call is judged whole.
			p.others = true
		}
		return false
	}
	reads := false
	kept := len(p.messages)
	for at := 2; at < len(words); at++ {
		option := words[at].text()
		if !words[at].plain() || !slices.Contains(options, option) && !slices.Contains(files, option) && runner(option) {
			// It may run a text it names, or that is already given: the call is judged whole.
			p.others = true
			p.messages = p.messages[:kept]
			return false
		}
		next := ""
		if at+1 < len(words) {
			next = words[at+1].text()
		}
		switch {
		case slices.Contains(options, option) || commit && clustered.MatchString(option):
			if at+1 < len(words) {
				p.message(words[at+1].from, words[at+1].to)
				at++
			}
		case slices.Contains(files, option) && (next == "-" || next == "/dev/stdin"):
			reads = true
			at++
		default:
			for _, one := range options {
				if strings.HasPrefix(option, one+"=") && strings.HasPrefix(one, "--") {
					p.message(words[at].from+len([]rune(one))+1, words[at].to)
				}
			}
			for _, one := range files {
				if option == one+"=-" || option == one+"=/dev/stdin" {
					reads = true
				}
			}
		}
	}
	return reads
}

// runners are options of Git that run a program they name, or one a config names: an editor, a filter, a pack program.
var runners = []string{
	"--receive-pack", "--upload-pack", "--exec", "--ext-diff", "--textconv", "--template", "-t", "--config", "-c", "--git-dir",
	"--work-tree", "-e", "--edit", "-i", "--interactive", "-p", "--patch", "--trailer",
}

// runner says whether a word given to Git or gh, a message apart, may have it run something: an option that names a
// program, or a text with a space or a sign of the shell in it.
func runner(word string) bool {
	for _, one := range []string{"--message=", "--body=", "--title="} {
		if strings.HasPrefix(word, one) {
			return false
		}
	}
	name, _, _ := strings.Cut(word, "=")
	return slices.Contains(runners, name) || strings.ContainsAny(word, " \t\r\n$`;|&()<>'\"\\")
}

var (
	// clustered is a word of short options together, as `git commit -qm` writes them: only options that take no value
	// may stand before the `m` (`-Sm` names a key, and the next word is a path).
	clustered = regexp.MustCompile(`^-[aqsnv]*m$`)
	// plainMark is a here-document's end word that Bash and the cutter read alike.
	plainMark = regexp.MustCompile(`^(?:'[A-Za-z0-9_.-]+'|"[A-Za-z0-9_.-]+"|\\?[A-Za-z0-9_.-]+)$`)
)

// message keeps the text between from and to, when it is one text between quotes that no shell fills in: single quotes
// with no backslash (fish reads one there), or double quotes with no `$`, backquote, backslash or `!`.
func (p *parted) message(from, to int) {
	if from < 0 || to > len(p.runes) || to-from < 2 || from > 0 && p.runes[from-1] == '$' {
		// `$"…"` is a text Bash translates: not taken.
		return
	}
	raw := p.runes[from:to]
	quote, inner := raw[0], string(raw[1:len(raw)-1])
	switch {
	case quote != '\'' && quote != '"', raw[len(raw)-1] != quote, strings.ContainsRune(inner, quote),
		strings.ContainsRune(inner, '\\'), quote == '"' && strings.ContainsAny(inner, "$`!"):
		return
	}
	if inner != "" {
		p.messages = append(p.messages, span{from: from + 1, to: to - 1})
	}
}

// inlineOf keeps what a program is given to run as its source, after an option that says so: for a hint only.
func (p *parted) inlineOf(words []word) {
	if !slices.Contains(scripted, programOf(words[0].text())) {
		return
	}
	for at := 1; at+1 < len(words); at++ {
		if slices.Contains(inlined, words[at].text()) {
			p.inline = append(p.inline, span{from: words[at+1].from, to: words[at+1].to})
		}
	}
}

// raw is a word as it is written.
func (p *parted) raw(w word) string {
	if w.from < 0 || w.to > len(p.runes) || w.from > w.to {
		return ""
	}
	return string(p.runes[w.from:w.to])
}

// plain says whether a word is all text, no variable nor output in it.
func (w word) plain() bool {
	return !slices.ContainsFunc(w.frags, func(one frag) bool { return one.kind != plainText })
}

// blank is the text with each of these parts put out of the judge's way: an `x`, which names nothing.
func (p parted) blank(parts ...[]span) string {
	var all []span
	for _, some := range parts {
		all = append(all, some...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].from < all[j].from })
	var out strings.Builder
	at := 0
	for _, one := range all {
		if one.from < at || one.to <= one.from {
			continue
		}
		out.WriteString(string(p.runes[at:one.from]))
		out.WriteString("x")
		at = one.to
	}
	out.WriteString(string(p.runes[at:]))
	return out.String()
}

// data is a call with what is only data in it left out, under the conditions of decision 0121, and the files its
// patches name, which are judged from where it starts.
func data(text string) (string, []string) {
	p, ok := partsOf(text, false)
	switch {
	case !ok || p.others:
		return text, nil
	case p.gits && p.writes:
		// What is written may be what Git or gh runs: a hook, a filter, a pager.
		return text, nil
	case p.gits:
		return p.blank(p.messages), nil
	case len(p.patched) > 0 && p.moves:
		// A patch's names start where apply_patch runs, which a move makes another folder.
		return text, nil
	}
	return p.blank(p.heredocs, p.heres), p.patched
}

// hint is what a refused call can change to pass, "" when nothing can be said: a part of it that names the folder
// itself is never explained. The input is the call's, with one command.
func (c closure) hint(tool string, input json.RawMessage, cwd string) string {
	var args map[string]any
	if json.Unmarshal(input, &args) != nil {
		return ""
	}
	key, text := "", ""
	for name, value := range args {
		if one, ok := value.(string); ok && slices.Contains(commandKeys, keyName(name)) {
			if key != "" {
				return ""
			}
			key, text = name, one
		}
	}
	if key == "" {
		return ""
	}
	p, ok := partsOf(text, true)
	passes := func(text string, trust bool) bool {
		left := time.Until(c.look.end)
		if left <= 0 {
			return false
		}
		fresh := c
		fresh.look = newLook(left)
		fresh.look.trust = trust
		changed := map[string]any{}
		for name, value := range args {
			changed[name] = value
		}
		changed[key] = text
		raw, err := json.Marshal(changed)
		return err == nil && !fresh.refuses(tool, raw, cwd) && !fresh.look.late.Load()
	}
	if ok {
		if c.names(p, p.heredocs, p.heres, p.messages, p.inline) ||
			slices.ContainsFunc(p.patched, func(name string) bool { return c.fresh().path(name, cwd) }) {
			return ""
		}
		if len(p.heredocs)+len(p.heres)+len(p.messages) > 0 && passes(p.blank(p.heredocs, p.heres, p.messages), false) {
			if windows {
				// Nothing is left out there: a call of its own would be refused too.
				return hintEditTool
			}
			return hintWriteThenRun
		}
		if len(p.inline) > 0 && passes(p.blank(p.inline), false) {
			return hintInline
		}
	}
	// The form is offered once the judge has passed the call written so (MIM-268), and not looked for in a very long one.
	if len(input) <= maxQuoted && passes(text, true) && passes(c.inFull(text, startOf(args, cwd, c.Dir)), false) {
		return hintFullPath
	}
	return ""
}

// startOf is the folder a command begins in.
func startOf(args map[string]any, cwd, dir string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		cwd = dir
	}
	for name, value := range args {
		if to, ok := value.(string); ok && to != "" && slices.Contains(folderKeys, keyName(name)) {
			if filepath.IsAbs(to) {
				return to
			}
			return filepath.Join(cwd, to)
		}
	}
	return cwd
}

// goesUp is a path with `..` in it, or an option's value that is one.
var goesUp = regexp.MustCompile(`(?:^|/|^-[^=/]*=)\.\.(?:/|$)`)

// inFull is a command as hintFullPath says to write it: each `cd`, and each path with `..`, from the folder it is meant
// from, every `cd` before it having happened. What can't be written so is left as it is.
func (c closure) inFull(text, folder string) string {
	runes := []rune(text)
	var out strings.Builder
	at := 0
	write := func(w word, from string) (string, bool) {
		name := w.text()
		option, value, ok := strings.Cut(name, "=")
		if ok && goesUp.MatchString(value) && strings.HasPrefix(option, "-") {
			name, option = value, option+"="
		} else {
			option = ""
		}
		if from == "" || !w.plain() || name == "" || name[0] == '~' || w.from < at || w.to > len(runes) {
			return "", false
		}
		full := name
		if !filepath.IsAbs(name) {
			full = filepath.Join(from, name)
		}
		said := option + filepath.ToSlash(full)
		if bare := string(runes[w.from:w.to]) == w.text() && plainPath.MatchString(filepath.ToSlash(from)); !bare && !plainPath.MatchString(said) {
			if strings.ContainsAny(said, "\"$`\\!") {
				return "", false
			}
			said = `"` + said + `"`
		}
		out.WriteString(string(runes[at:w.from]) + said)
		at = w.to
		return full, true
	}
	var outer []string
	for _, one := range cutScript(text, unixShell).steps {
		goes := len(one.words) > 0 && slices.Contains(moves, strings.ToLower(one.words[0].text()))
		to := folder
		if len(one.words) > 0 && slices.Contains(backs, strings.ToLower(one.words[0].text())) {
			to = ""
		}
		if goes {
			to = ""
		}
		for nth, w := range one.words {
			name := w.text()
			switch {
			case goes && nth > 0 && !w.target && !strings.HasPrefix(name, "-") && to == "":
				to, _ = write(w, folder)
			case goesUp.MatchString(name):
				write(w, folder)
			}
		}
		folder = to
		switch one.op {
		case "(":
			outer = append(outer, folder)
		case ")":
			if len(outer) > 0 {
				folder, outer = outer[len(outer)-1], outer[:len(outer)-1]
			}
		}
	}
	return out.String() + string(runes[at:])
}

// fresh is the closure with a look of its own, ending when the call's does.
func (c closure) fresh() closure {
	c.look = newLook(time.Until(c.look.end))
	return c
}

// names says whether one of these parts names the folder itself, the thread's own folders apart.
func (c closure) names(p parted, parts ...[]span) bool {
	for _, some := range parts {
		for _, one := range some {
			if c.namesFolder(string(p.runes[one.from:one.to])) {
				return true
			}
		}
	}
	return false
}

// namesFolder says whether a text does.
func (c closure) namesFolder(text string) bool {
	var own []string
	for _, dir := range c.Own {
		dir = filepath.ToSlash(dir)
		own = append(own, dir)
		if rel, err := filepath.Rel(c.Home, filepath.FromSlash(dir)); err == nil && !strings.HasPrefix(rel, "..") {
			rel = filepath.ToSlash(rel)
			own = append(own, "~/"+rel, "$HOME/"+rel, "${HOME}/"+rel)
		}
	}
	for _, dir := range own {
		text = strings.ReplaceAll(text, dir, "")
	}
	return ownFolder.MatchString(text)
}
