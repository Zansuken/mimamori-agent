package drive

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Where one command runs, for closed_command.go. An option that has a tool run elsewhere takes the turn's folder out of
// what is judged only where that is certain: for a tool known here, in the place where it reads the option so. Anywhere
// else, and for any other tool, its folder is one more, and the turn's own stays judged.

// mover is how a tool reads the options that have it run in another folder. What isn't listed ends what is certain.
type mover struct {
	// options take that folder from the next word, and equals are those that also take it after a "=". glued: `-Cdir` too.
	options, equals []string
	glued           bool
	// alone are the options that take no value and may come before, pairs those whose value is the next word.
	alone, pairs []string
	// again: a second one counts from the first. Without it, only one is read.
	again bool
	// after are the subcommands the option may also come right behind.
	after []string
	// only are the subcommands that do run there, where not all of them do.
	only []string
}

// surely are the tools whose reading was tried, and is what their help says. npm is not one: `npm exec` runs in the
// turn's own folder whatever `--prefix` says. Nor is cmake or ctest, whose `-C` is something else.
var surely = map[string]mover{
	"git": {
		options: []string{"-C"}, again: true,
		alone: []string{
			"-p", "-P", "--paginate", "--no-pager", "--bare", "--no-replace-objects", "--literal-pathspecs", "--glob-pathspecs",
			"--noglob-pathspecs", "--icase-pathspecs", "--no-optional-locks", "--no-lazy-fetch", "--no-advice",
		},
		pairs: []string{"-c", "--git-dir", "--work-tree", "--namespace", "--config-env"},
	},
	"make":  makes,
	"gmake": makes,
	"go": {
		options: []string{"-C", "--C"}, equals: []string{"-C", "--C"},
		after: []string{"build", "clean", "doc", "env", "fix", "fmt", "generate", "get", "install", "list", "mod", "run", "test", "tool", "vet", "work"},
	},
	"pnpm": {
		options: []string{"-C", "--dir", "--prefix"}, equals: []string{"--dir", "--prefix"}, alone: []string{"-s", "--silent"},
		only: []string{"run", "exec", "test", "t", "start", "install", "i", "add", "build", "lint", "dev", "typecheck", "format"},
	},
	"bun": {options: []string{"--cwd"}, equals: []string{"--cwd"}, alone: []string{"--silent"}},
	"uv": {
		options: []string{"--directory"}, equals: []string{"--directory"},
		alone: []string{"-q", "--quiet", "-v", "--verbose", "--offline", "--no-progress"},
	},
}

var makes = mover{
	options: []string{"-C", "--directory"}, equals: []string{"--directory"}, glued: true, again: true,
	alone: []string{
		"-s", "-k", "-n", "-B", "-i", "-w", "-S", "-e", "-r", "-R", "-q", "-t", "-d", "-j", "--silent", "--quiet", "--keep-going", "--dry-run",
		"--always-make", "--ignore-errors", "--print-directory", "--no-print-directory", "--jobs",
	},
	pairs: []string{"-f", "--file", "--makefile", "-I", "--include-dir", "-o", "-W"},
}

var (
	// tars read `-C` for the files named after it, and for nothing else: an archive or a list stays where the turn is.
	tars = []string{"tar", "bsdtar"}
	// The letters and options of both tars that are read alike, without a value and with one.
	tarAlone     = "cxtruvzjJZpPkhwmaOlB"
	tarValued    = "fbTXI"
	tarLongAlone = []string{
		"--create", "--extract", "--get", "--list", "--append", "--update", "--verbose", "--gzip", "--gunzip", "--bzip2", "--xz", "--zstd",
		"--auto-compress", "--dereference", "--no-same-owner", "--no-same-permissions", "--preserve-permissions", "--numeric-owner",
		"--keep-old-files", "--exclude-vcs", "--totals",
	}
	tarLongValued = []string{"--file", "--exclude", "--exclude-from", "--files-from", "--strip-components", "--use-compress-program", "--format"}

	digits   = regexp.MustCompile(`^\d+$`)
	manyJobs = regexp.MustCompile(`^-j\d+$`)
	// letterC is one-letter options written together, -C among them.
	letterC = regexp.MustCompile(`^-[a-zA-Z]*C`)
	// startsAt are the options that may say where a command runs, whatever the tool.
	startsAt = []string{"-C", "--C", "--cwd", "--prefix", "--dir", "--chdir", "-chdir", "chdir", "--working-directory", "-workingdirectory"}
)

// sited is some of a command's words, and the folders they may be read from.
type sited struct {
	words, cwds []string
	// files: they are what a tar is given, and no command.
	files bool
}

// genuine says whether the program a command names is the tool of that name, and what comes before leaves it so.
func (r *run) genuine(words []string, first int) bool {
	if r.look != nil && r.look.renamed || strings.ContainsAny(words[first], `/\`) && !filepath.IsAbs(words[first]) && !strings.HasPrefix(words[first], "/") {
		return false
	}
	// `exec -a git x` and `sudo -u git x` run x.
	return !slices.ContainsFunc(words[:first], func(word string) bool { return strings.HasPrefix(word, "-") })
}

// single says whether a word is all its own word of the command may be.
func (r *run) single(at int) bool {
	return (at == 0 || r.source[at-1] != r.source[at]) && (at+1 == len(r.source) || r.source[at+1] != r.source[at])
}

// wordsAfter is all the word after one may be.
func (r *run) wordsAfter(words []string, at int) []string {
	var all []string
	for next := at + 1; next < len(words); next++ {
		if r.source[next] == r.source[at] {
			continue
		}
		if len(all) > 0 && r.source[next] != r.source[next-1] {
			break
		}
		all = append(all, words[next])
	}
	return all
}

// mayStart is every folder a word may have the command run in.
func (r *run) mayStart(words []string, at int) []string {
	word := words[at]
	option, value, ok := strings.Cut(word, "=")
	named := slices.ContainsFunc(startsAt, func(one string) bool { return one == option || len(one) > 3 && strings.EqualFold(one, option) }) ||
		// GNU's tools take it shortened.
		len(option) > 4 && strings.HasPrefix("--directory", option)
	switch {
	case named && ok:
		return []string{value}
	case named:
		return r.wordsAfter(words, at)
	case letterC.MatchString(word):
		all := r.wordsAfter(words, at)
		if glued := word[strings.Index(word, "C")+1:]; glued != "" {
			all = append(all, glued)
		}
		return all
	}
	return nil
}

// sureStarts reads a tool's own options up to its first other word. It returns the folder each of those that surely move
// it names, by the option's place, and where the subcommand is, or -1 when that can't be told.
func (r *run) sureStarts(words []string, first int) (map[int]string, int) {
	tool, ok := surely[programOf(words[first])]
	if !ok || !r.genuine(words, first) {
		return nil, -1
	}
	found, at := map[int]string{}, first+1
	if at < len(words) && r.single(at) && slices.Contains(tool.after, words[at]) {
		at++
	}
	command := -1
	for ; at < len(words) && r.single(at); at++ {
		word := words[at]
		if !strings.HasPrefix(word, "-") {
			command = at
			break
		}
		option, value, joined := strings.Cut(word, "=")
		moves := slices.Contains(tool.options, word) || joined && slices.Contains(tool.equals, option)
		if tool.glued && len(word) > 2 && strings.HasPrefix(word, "-C") {
			moves, joined, value = true, true, word[2:]
		}
		next := ""
		if at+1 < len(words) && r.single(at+1) {
			next = words[at+1]
		}
		if moves {
			if len(found) > 0 && !tool.again {
				// Which one it reads can't be told.
				return nil, -1
			}
			place := at
			if !joined {
				value = next
				at++
			}
			if value == "" {
				break
			}
			found[place] = value
			continue
		}
		if slices.Contains(tool.pairs, word) && next != "" || (word == "-j" || word == "--jobs") && slices.Contains(tool.alone, word) && digits.MatchString(next) {
			at++
			continue
		}
		known := slices.Contains(tool.alone, word) || joined && strings.HasPrefix(word, "--") || tool.glued && manyJobs.MatchString(word)
		if !known {
			break
		}
	}
	if tool.only != nil && (command < 0 || !slices.Contains(tool.only, words[command])) {
		return nil, command
	}
	return found, command
}

// places are where each word of a command is read from. False when that is in the closed part, or can't be told at all.
func (r *run) places(words []string, first int, folder string) ([]sited, bool) {
	from := []string{folder}
	if slices.Contains(tars, programOf(words[first])) {
		tar := tarRead{run: r, words: words, at: first + 1, cwd: folder, own: slices.Clone(words[:first+1])}
		certain := r.genuine(words, first) && tar.read()
		if tar.closed {
			return nil, false
		}
		if certain && tar.moved {
			return append(tar.files, sited{words: tar.own, cwds: from, files: true}), true
		}
		// Every word may be read from every folder there is.
		from = union(from, []string{tar.cwd})
	}
	sure, _ := r.sureStarts(words, first)
	again := surely[programOf(words[first])].again
	for at := range words {
		var there []string
		if value, ok := sure[at]; ok {
			for _, cwd := range from {
				if r.path(value, cwd) {
					return nil, false
				}
				there = union(there, []string{r.from(value, cwd)})
			}
			from = there
			continue
		}
		before := from
		if !again {
			// The last of them may be the only one it reads.
			before = union(before, []string{folder})
		}
		for _, value := range r.mayStart(words, at) {
			for _, cwd := range before {
				there = union(there, []string{r.from(value, cwd)})
			}
		}
		if from = union(from, there); len(from) > maxFolders {
			return nil, false
		}
	}
	return []sited{{words: words, cwds: from}}, true
}

// tarRead goes through the words of a tar: each file it is given is read from the folder of the `-C` before it, and
// everything else, the archive among it, from the turn's own.
type tarRead struct {
	*run
	words []string
	at    int
	// cwd is where the next file is read from, and moved says a `-C` was read. closed: it goes where it may not.
	cwd           string
	moved, closed bool
	own           []string
	files         []sited
}

// read says whether each word could be told.
func (t *tarRead) read() bool {
	if t.at < len(t.words) && !strings.HasPrefix(t.words[t.at], "-") {
		// The old way, without a dash: the values follow in the order of the letters.
		word, ok := t.next()
		if !ok || !t.letters(word, false) {
			// Which word is the folder can't be told.
			t.closed = t.closed || strings.Contains(word, "C")
			return false
		}
	}
	for t.at < len(t.words) {
		word := t.words[t.at]
		if !t.single(t.at) {
			return false
		}
		switch {
		case word == "--":
			for _, file := range t.words[t.at+1:] {
				if strings.HasPrefix(file, "-") {
					return false
				}
				t.files = append(t.files, sited{words: []string{file}, cwds: []string{t.cwd}, files: true})
			}
			return true
		case !strings.HasPrefix(word, "-"):
			t.files = append(t.files, sited{words: []string{word}, cwds: []string{t.cwd}, files: true})
			t.at++
		case len(t.files) > 0 && word != "-C":
			// After a file, one of the two tars reads any other option as a file.
			return false
		default:
			if _, ok := t.next(); !ok || !t.option(word) {
				return false
			}
		}
	}
	return true
}

func (t *tarRead) next() (string, bool) {
	if t.at >= len(t.words) || !t.single(t.at) {
		return "", false
	}
	word := t.words[t.at]
	t.own = append(t.own, word)
	t.at++
	return word, true
}

// move takes the word that was just read.
func (t *tarRead) move(to string) bool {
	if t.search(to, t.cwd) {
		t.closed = true
		return false
	}
	t.cwd, t.moved = t.from(to, t.cwd), true
	// It is read from there, and not from the turn's own folder.
	t.own = t.own[:len(t.own)-1]
	return true
}

func (t *tarRead) option(word string) bool {
	if !strings.HasPrefix(word, "--") {
		return t.letters(word[1:], true)
	}
	option, value, joined := strings.Cut(word, "=")
	if option != "--directory" && (joined || slices.Contains(tarLongAlone, word)) {
		return true
	}
	if option != "--directory" && !slices.Contains(tarLongValued, option) {
		return false
	}
	if !joined {
		var ok bool
		if value, ok = t.next(); !ok {
			return false
		}
	}
	return option != "--directory" || t.move(value)
}

// letters reads options of one letter written together. dashed: the first that takes a value takes what is left.
func (t *tarRead) letters(text string, dashed bool) bool {
	for at := range len(text) {
		one, value := text[at:at+1], text[at+1:]
		if strings.Contains(tarAlone, one) {
			continue
		}
		if one != "C" && !strings.Contains(tarValued, one) {
			return false
		}
		if !dashed || value == "" {
			var ok bool
			if value, ok = t.next(); !ok {
				return false
			}
		}
		if one == "C" && !t.move(value) {
			return false
		}
		if dashed {
			break
		}
	}
	return true
}
