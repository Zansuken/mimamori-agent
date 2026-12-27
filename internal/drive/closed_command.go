package drive

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
)

// Commands and calls, for closed.go. A command is judged by its text: one that builds a path in pieces is not
// recognized, and decision 0121 says so.

const maxScripts = 3

var (
	// homely is a text that asks for the home folder in one of the ways programs do.
	homely = regexp.MustCompile(`(?i)~|\bhome\b|userprofile|homepath|homedir|homedirectory|expanduser|getfolderpath`)
	// ownFolder is the folder's name as a whole part of a path.
	ownFolder = regexp.MustCompile(`(?i)\.mimamori([^\w.-]|$)`)
	// ticked is a command whose output is put in its place, as sh also writes it.
	ticked  = regexp.MustCompile("`([^`]+)`")
	slashes = regexp.MustCompile(`([^\s'"=(,;|&<>])/{2,}`)
	// moves and starts say where a command runs.
	moves     = []string{"cd", "chdir", "pushd", "set-location", "sl", "push-location"}
	starts    = []string{"-C", "--directory", "--cwd", "--prefix", "-WorkingDirectory"}
	wrappers  = []string{"sudo", "doas", "xargs", "time", "command", "env", "nohup", "exec", "builtin", "timeout", "nice", "then", "do", "else", "if", "while", "!", "&", "{"}
	deepTools = []string{"rg", "ripgrep", "ag", "ack", "find", "fd", "fdfind", "tree", "du", "tar", "zip", "7z", "rsync", "robocopy"}
	scripted  = []string{
		"sh", "bash", "zsh", "dash", "ksh", "fish", "powershell", "pwsh", "cmd", "wsl", "eval", "iex", "invoke-expression",
		"python", "python3", "py", "node", "bun", "deno", "perl", "ruby", "php", "su", "start-process", "watch",
	}
	archives  = regexp.MustCompile("^-[a-zA-Z]*a[a-zA-Z]*$|^--archive$")
	recursive = regexp.MustCompile(`^-[a-zA-Z]{0,3}[rR][a-zA-Z]{0,3}$|(?i)^--recursive$|^-recurse$|^/[se]$|^--dereference-recursive$`)
)

// command says whether a command's text names the closed part, or searches from above it.
func (c closure) command(text, cwd string) bool { return c.script(text, cwd, 0) }

func (c closure) script(text, cwd string, depth int) bool {
	// Quotes cut a word in a program's source, and join its parts in a command.
	if c.named(text, "", cwd) || c.named(text, " ", cwd) || c.named(ticked.ReplaceAllString(text, "($1)"), "", cwd) {
		return true
	}
	for _, literal := range []bool{false, true} {
		at := cwd
		for _, words := range segments(text, literal) {
			next, closed := c.segment(words, at, depth)
			if closed {
				return true
			}
			at = next
		}
	}
	return false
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
	for _, found := range ownFolder.FindAllStringIndex(flat, -1) {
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
		if unsure(flat, before) || before != "" && start > 0 && flat[start-1] == ')' {
			return true
		}
		rooted := before != "" && before != "/" && (strings.ContainsAny(before[:1], "/~") || drive.MatchString(before))
		if c.path(word, cwd) || !rooted && homely.MatchString(flat[:start]+" "+flat[end:]) {
			return true
		}
	}
	return false
}

// unsure says whether a name starts with a variable whose value can't be told: not set here, or given in the text.
func unsure(text, name string) bool {
	at := variable.FindStringIndex(name)
	if at == nil || at[0] != 0 {
		return false
	}
	found := strings.Trim(name[:at[1]], "${}%")
	found = found[strings.LastIndex(found, ":")+1:]
	if regexp.MustCompile(`(?i)\b` + found + `\b\}?\s*(\+?=|in\b)|\bread\b.*\b` + found + `\b`).MatchString(text) {
		return true
	}
	if slices.Contains([]string{"home", "userprofile", "pwd"}, strings.ToLower(found)) {
		return false
	}
	_, set := os.LookupEnv(found)
	return !set
}

// segments cuts a command line into its commands and their words. With literal, a backslash is a path's, as in cmd and
// PowerShell; without, it escapes, as in sh.
func segments(text string, literal bool) [][]string {
	var all [][]string
	var words []string
	var word strings.Builder
	begun := false
	cut := func() {
		if begun {
			words = append(words, word.String())
		}
		word.Reset()
		begun = false
	}
	end := func() {
		cut()
		if len(words) > 0 {
			all = append(all, words)
		}
		words = nil
	}
	quote := rune(0)
	runes := []rune(text)
	for at := 0; at < len(runes); at++ {
		r := runes[at]
		switch {
		case quote == '\'' && r != '\'', quote == '"' && r != '"' && (r != '\\' || literal) && (r != '`' || !literal):
			word.WriteRune(r)
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote, begun = r, true
		case !literal && r == '\\':
			if at++; at < len(runes) && runes[at] != '\n' {
				word.WriteRune(runes[at])
				begun = true
			}
		case literal && (r == '`' || r == '^'):
			// PowerShell's and cmd's escapes.
		case r == '\n' || r == ';' || r == '|' || r == '&' || r == '(' || r == ')' || r == '`':
			end()
		case r == ' ' || r == '\t' || r == '\r' || r == '<' || r == '>':
			cut()
		default:
			word.WriteRune(r)
			begun = true
		}
	}
	end()
	return all
}

// programOf is a program's name out of a command's word.
func programOf(word string) string {
	word = strings.ToLower(filepath.ToSlash(word))
	return strings.TrimSuffix(word[strings.LastIndex(word, "/")+1:], ".exe")
}

// segment judges one command, and returns the folder the next one starts from.
func (c closure) segment(words []string, cwd string, depth int) (string, bool) {
	c.pwd = cwd
	first := slices.IndexFunc(words, func(word string) bool {
		return !slices.Contains(wrappers, strings.ToLower(word)) && !strings.HasPrefix(word, "-") && !strings.Contains(word, "=")
	})
	if first < 0 {
		first = 0
	}
	name := programOf(words[first])
	if slices.Contains(moves, name) {
		to := "~"
		for _, word := range words[first+1:] {
			if word == "--" || strings.HasPrefix(word, "-") && len(word) > 1 || strings.EqualFold(word, "/d") {
				continue
			}
			to = word
			break
		}
		if to == "-" {
			return c.Dir, false
		}
		return c.from(to, cwd), c.path(to, cwd)
	}
	after := cwd
	for at, word := range words[:len(words)-1] {
		if slices.Contains(starts, word) {
			cwd = c.from(words[at+1], cwd)
		}
	}
	for at, word := range words {
		for _, part := range pieces(word) {
			if c.path(part, cwd) {
				return after, true
			}
		}
		runs := slices.ContainsFunc(words[:at], func(one string) bool { return slices.Contains(scripted, programOf(one)) })
		if depth < maxScripts && (runs && strings.ContainsAny(word, " \t\n;|&") || strings.Contains(word, "$(") || strings.Contains(word, "`")) {
			if c.script(strings.ReplaceAll(word, "$(", "\n"), cwd, depth+1) {
				return after, true
			}
		}
		if at+1 < len(words) && (name == "powershell" || name == "pwsh") && encodes(word) {
			if plain, ok := decoded(words[at+1]); ok && depth < maxScripts && c.script(plain, cwd, depth+1) {
				return after, true
			}
		}
	}
	deep := slices.Contains(deepTools, name) || slices.ContainsFunc(words[first:], recursive.MatchString)
	deep = deep || name == "cp" && slices.ContainsFunc(words, archives.MatchString)
	// `git grep` stays in its repository, unless told not to.
	deep = deep || name == "git" && slices.Contains(words, "grep") && slices.Contains(words, "--no-index")
	return after, deep && c.sweeps(words[first+1:], cwd)
}

// sweeps says whether what goes through whole folders starts above the closed part.
func (c closure) sweeps(words []string, cwd string) bool {
	given := false
	for _, word := range words {
		for _, part := range pieces(word) {
			if c.search(part, cwd) {
				return true
			}
		}
		if !strings.HasPrefix(word, "-") {
			at, ok := absolute(c.expand(word), cwd)
			if ok && !c.far(at) {
				_, err := os.Lstat(at)
				given = given || err == nil
			}
		}
	}
	return !given && c.search(".", cwd)
}

// from is the folder a command goes to.
func (c closure) from(to, cwd string) string {
	forms := c.forms(to)
	at, ok := absolute(forms[len(forms)-1], cwd)
	if !ok {
		return cwd
	}
	return textual(at)
}

// pieces are the names a word may hold: an option's or a variable's value, a list's items.
func pieces(word string) []string {
	if word == "" {
		return nil
	}
	all := []string{word}
	if _, value, ok := strings.Cut(word, "="); ok && value != "" {
		all = append(all, value)
	}
	if strings.HasPrefix(word, "-") {
		if _, value, ok := strings.Cut(word, ":"); ok && value != "" {
			all = append(all, value)
		}
		if len(word) > 2 && strings.ContainsAny(word, `/\~.$%`) {
			all = append(all, word[2:])
		}
	}
	if strings.Contains(word, ",") {
		for _, item := range strings.Split(word, ",") {
			if item != "" {
				all = append(all, item)
			}
		}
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
	patched = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+?)\r?$`)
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
	commandKeys = []string{"command", "commands", "cmd", "commandline", "script"}
	folderKeys  = []string{"cwd", "workdir", "workingdirectory", "workingdir"}
	// searchTools read whole folders, the one the turn runs in when none is said.
	searchTools = []string{"grep", "glob", "list", "ls", "find", "list_dir", "grep_search", "file_search", "find_by_name", "codebase_search"}
	searching   = regexp.MustCompile(`(?i)search|find|list|tree|grep|glob`)
)

func keyName(key string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
}

// call says whether a tool's call reaches the closed part, by the names its arguments hold.
func (c closure) call(tool string, input map[string]any, cwd string) bool {
	tool = strings.ToLower(tool)
	known, searches := slices.Contains(ownTools, tool), slices.Contains(searchTools, tool)
	deep := searches || !known && searching.MatchString(tool)
	for key, value := range input {
		if folder, ok := value.(string); ok && folder != "" && slices.Contains(folderKeys, keyName(key)) {
			if c.path(folder, cwd) {
				return true
			}
			cwd = c.from(folder, cwd)
		}
	}
	started, pattern := "", ""
	name := func(value string) bool {
		// Some tools trim the name they are given.
		if value = strings.TrimSpace(value); len(value) > 1<<15 || strings.ContainsAny(value, "\n\r") {
			return false
		}
		return c.path(value, cwd) || deep && c.search(value, cwd)
	}
	var read func(key string, value any) bool
	read = func(key string, value any) bool {
		key = keyName(key)
		switch value := value.(type) {
		case string:
			if files := patched.FindAllStringSubmatch(value, -1); files != nil && !slices.Contains(wordKeys, key) {
				closed := slices.ContainsFunc(files, func(file []string) bool { return c.path(file[1], cwd) })
				// A patch's own text is not a command, unless the tool would run it.
				if closed || !slices.Contains(commandKeys, key) || tool == "apply_patch" || tool == "patch" {
					return closed
				}
			}
			switch {
			case slices.Contains(commandKeys, key):
				return c.command(value, cwd)
			case known && slices.Contains(wordKeys, key):
				return false
			case searches && (key == "pattern" || key == "include" || key == "glob" || key == "type"):
				if key == "pattern" && (tool == "glob" || tool == "find" || tool == "find_by_name") {
					pattern = value
				}
				return false
			case searches && value != "":
				started = value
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
				if _, closed := c.segment(append(words, ""), cwd, 0); closed {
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
	if read("", input) {
		return true
	}
	if !searches {
		return false
	}
	if c.search(started, cwd) {
		return true
	}
	if started != "" {
		cwd = c.from(started, cwd)
	}
	return pattern != "" && c.path(pattern, cwd)
}
