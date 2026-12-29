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
	// quiet are the programs that run nothing of what they are given, nor anything a file tells them to.
	quiet = []string{"cat", "tee", "echo", "printf", "ls", "head", "tail", "wc", "grep", "cut", "tr", "uniq", "cd", "pushd", "popd", "pwd", "mkdir", "touch", "cp", "mv", "rm", "true"}
	// writers are those of them that change what is on the disk.
	writers = []string{"tee", "mkdir", "touch", "cp", "mv", "rm"}
	// lineRange is the only `sed` script taken: `sed -n 1,80p`.
	lineRange = regexp.MustCompile(`^[0-9]+(,([0-9]+|\$))?p$`)
	// gitQuiet are the subcommands of Git a message may share a call with.
	gitQuiet = []string{"add", "commit", "tag", "status", "log", "diff", "show", "push", "fetch", "rev-parse", "branch", "switch"}
	// inlined are the options after which a program runs the next word as its source.
	inlined = []string{"-c", "-e", "-E", "-p", "--eval", "--print", "-command", "--command", "-r"}
)

// Hints: what the agent is told to change, after the first sentence of closedWhy. None names a path.
const (
	hintWriteThenRun = "It couldn't tell what the rest of the command does with the text it writes. Write the file in a " +
		"command of its own, or with your file tool, then run what needs it in the next command."
	hintInline = "It couldn't tell what the script given inline opens. Save the script as a file in your worktree, then " +
		"run that file."
	hintFullPath = "A cd in it may not happen, and a path with .. would then start from where the command began, from " +
		"where it leads into that folder. Give each cd the full path of where it goes."
)

// parts of a call that are data, and how sure that is.
type parted struct {
	runes []rune
	// heredocs are texts given to programs that run nothing; messages are those given to Git or gh. inline are the
	// sources a program is given to run, for a hint only.
	heredocs, messages, inline []span
	// others: a program that may run what it is given, or anything a file names. writes: something changes the disk.
	// gits: Git or gh, which run what a repository or a config names (a hook, a filter, a pager).
	others, writes, gits bool
}

// partsOf cuts a call as Bash does, and finds its data. False when nothing of it can be left out.
func partsOf(text string) (parted, bool) {
	p := parted{runes: []rune(text)}
	if windows || !utf8.ValidString(text) || strings.ContainsAny(text, "\x00"+string(gap)+string(fromList)) {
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
	for _, one := range cut.steps {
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
		kind, reads := p.kind(words), false
		switch kind {
		case "git", "gh":
			p.gits = true
			reads = p.messagesOf(kind, words)
		case "other":
			p.others = true
			p.inlineOf(words)
		}
		for nth, body := range one.bodies {
			literal := body.raw || !strings.ContainsAny(one.input[nth], "$`\\")
			switch {
			case body.from >= body.to:
			case kind == "" && literal:
				p.heredocs = append(p.heredocs, body)
			case reads && literal:
				p.messages = append(p.messages, body)
			case kind == "other" && slices.Contains(scripted, programOf(words[0].text())):
				p.inline = append(p.inline, body)
			}
		}
	}
	return p, true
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
	switch {
	case slices.Contains(quiet, name):
		if slices.Contains(writers, name) {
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

// data is a call with what is only data in it left out, under the conditions of decision 0121.
func data(text string) string {
	p, ok := partsOf(text)
	switch {
	case !ok || p.others:
		return text
	case p.gits && p.writes:
		// What is written may be what Git or gh runs: a hook, a filter, a pager.
		return text
	case p.gits:
		return p.blank(p.messages)
	}
	return p.blank(p.heredocs)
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
	p, ok := partsOf(text)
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
		if c.names(p, p.heredocs, p.messages, p.inline) {
			return ""
		}
		if (len(p.heredocs) > 0 || len(p.messages) > 0) && passes(p.blank(p.heredocs, p.messages), false) {
			return hintWriteThenRun
		}
		if len(p.inline) > 0 && passes(p.blank(p.inline), false) {
			return hintInline
		}
	}
	if passes(text, true) {
		return hintFullPath
	}
	return ""
}

// names says whether one of these parts names the folder itself, the thread's own folders apart.
func (c closure) names(p parted, parts ...[]span) bool {
	var own []string
	for _, dir := range c.Own {
		dir = filepath.ToSlash(dir)
		own = append(own, dir)
		if rel, err := filepath.Rel(c.Home, filepath.FromSlash(dir)); err == nil && !strings.HasPrefix(rel, "..") {
			rel = filepath.ToSlash(rel)
			own = append(own, "~/"+rel, "$HOME/"+rel, "${HOME}/"+rel)
		}
	}
	for _, some := range parts {
		for _, one := range some {
			text := string(p.runes[one.from:one.to])
			for _, dir := range own {
				text = strings.ReplaceAll(text, dir, "")
			}
			if ownFolder.MatchString(text) {
				return true
			}
		}
	}
	return false
}
