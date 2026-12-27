package drive

import (
	"regexp"
	"slices"
	"strings"
)

// Tools that go through whole folders, for closed_command.go: which words may be where they start, and which only are
// what they look for. A word is left out of what is judged, and so is the folder the tool runs in, only where the tool
// surely reads it so.

// tested is what is known of a tool's options.
type tested struct {
	// letters take no value and may stand together, valued take one, and counted one that is a number.
	letters, valued, counted string
	// flags and pairs are the long options, without a value and with one, where the tool isn't as the others.
	flags, pairs, unsure []string
	// patterns are the options that bring what to look for, or have it look for nothing.
	patterns []string
}

var (
	greps = tested{
		letters: "inlLcvwoHhaFPxsrREbqzTyIUZG", valued: "dDef", counted: "ABCm", flags: []string{"--color"},
		patterns: []string{"-e", "-f", "--regexp", "--file"},
	}
	ripgrep = tested{
		letters: "inlLcvwoHhaFPxsSuUNzpIb0", valued: "gtTErefd", counted: "ABCmjM", unsure: []string{"--color"},
		patterns: []string{"-e", "-f", "--regexp", "--file", "--files", "--type-list"},
	}
	fds = tested{
		letters: "ilLaFpHsugI01", valued: "etES", counted: "dj", flags: []string{"--glob"}, unsure: []string{"--color", "--context", "--max-count"},
	}
	searchers = map[string]tested{
		"rg": ripgrep, "ripgrep": ripgrep, "fd": fds, "fdfind": fds, "grep": greps, "egrep": greps, "fgrep": greps,
		"git grep": {
			letters: "inlLcvwhHFPEIWpqaGz", valued: "ef", counted: "ABCm", flags: []string{"--color"},
			patterns: []string{"-e", "-f", "--regexp", "--file"},
		},
		"ag": {
			letters: "inlLcvwHhaQsSfutU", counted: "ABCm", flags: []string{"--color"},
			unsure: []string{"--context", "--after-context", "--before-context", "--max-count"},
		},
		"ack": {
			letters: "inlLcvwoHhsrRf", counted: "ABCm", flags: []string{"--color"}, pairs: []string{"--match"},
			unsure: []string{"--context", "--after-context", "--before-context", "--max-count"}, patterns: []string{"-f", "--match"},
		},
	}
	longPairs = []string{
		"--glob", "--iglob", "--type", "--type-not", "--max-count", "--context", "--after-context", "--before-context", "--threads",
		"--max-depth", "--include", "--exclude", "--exclude-dir", "--sort", "--extension", "--max-columns", "--regexp", "--file",
	}
	longFlags = []string{
		"--hidden", "--no-ignore", "--follow", "--line-number", "--no-line-number", "--ignore-case", "--case-sensitive", "--smart-case",
		"--files-with-matches", "--files-without-match", "--count", "--fixed-strings", "--word-regexp", "--line-regexp", "--recursive",
		"--dereference-recursive", "--invert-match", "--only-matching", "--no-heading", "--heading", "--multiline", "--pcre2",
		"--extended-regexp", "--perl-regexp", "--basic-regexp", "--no-messages", "--with-filename", "--no-filename", "--json", "--vimgrep",
		"--text", "--quiet", "--silent", "--null", "--stats", "--trim", "--column", "--no-index", "--untracked", "--unrestricted",
		"--files", "--type-list",
	}
	// counts are the long options whose value is a number.
	counts = []string{
		"--max-count", "--context", "--after-context", "--before-context", "--threads", "--max-depth", "--max-columns",
	}
	// followable are the options of any other tool that a folder may follow, and gciFollows those of PowerShell's `gci`, which
	// reads the same letters as something else.
	followable = regexp.MustCompile(`^-[aAcfhHlqrRsvxz1]+$|(?i)^-(path|literalpath|recurse|force|file|directory|hidden)$|^--(recursive|force|all|verbose)$|^--$`)
	gciFollows = regexp.MustCompile(`(?i)^-(path|literalpath|recurse|r|s|force|fo|file|directory|hidden|name)$`)
	// slashed take a pattern for a name to find in every folder under the one they run in.
	slashed = []string{"findstr", "del", "erase", "attrib", "icacls", "takeown", "xcopy"}
	// archived are the tools whose first two words are what to do and the archive.
	archived = []string{"7z", "7za"}
)

// sweeps says whether what goes through whole folders starts above the closed part: from a folder it names, or from
// the one it runs in when it surely names none.
func (c closure) sweeps(name string, words []string, cwd string) bool {
	read := folders(name, words)
	itself := strings.Contains(name, "-") || slices.Contains(native, name)
	given := false
	for at, word := range words {
		if at == read.pattern {
			continue
		}
		for _, part := range pieces(word) {
			if (read.may[at] || !startsUnknown(part)) && c.search(part, cwd) {
				return true
			}
			// What reads a pattern itself looks for it in every folder under the pattern's own.
			if at := strings.LastIndexAny(part, `/\`); itself && at >= 0 && strings.ContainsAny(part[at:], "*?[") && c.search(part[:at+1], cwd) {
				return true
			}
		}
		if slices.Contains(slashed, name) && strings.ContainsAny(word, "*?") && !strings.ContainsAny(word, `/\`) && c.search(".", cwd) {
			return true
		}
		if !read.sure[at] {
			continue
		}
		if startsUnknown(word) {
			given = true
		} else if from, ok := absolute(c.expand(word, cwd), cwd); ok && !startsUnknown(from) && !c.far(from) {
			_, err := c.look.lstat(from)
			given = given || err == nil
		}
	}
	return !given && c.search(".", cwd)
}

// reading is what the words after a tool are to it.
type reading struct {
	// pattern is the word that surely is only the text it looks for, or -1.
	pattern int
	// may are the words that may be where it starts, and sure those that are.
	may, sure map[int]bool
}

// folders reads the words after a tool that goes through whole folders.
func folders(name string, words []string) reading {
	read := reading{pattern: -1, may: map[int]bool{}, sure: map[int]bool{}}
	tool, searches := searchers[name]
	if name == "find" {
		// Its tests come after the folders.
		for at := 0; at < len(words); at++ {
			switch word := words[at]; {
			case word == "-D":
				at++
			case slices.Contains([]string{"-H", "-L", "-P", "--"}, word), strings.HasPrefix(word, "-O"):
			case strings.HasPrefix(word, "-"):
				return read
			default:
				read.may[at], read.sure[at] = true, true
			}
		}
		return read
	}
	if !searches {
		plain := 0
		for at, word := range words {
			if strings.HasPrefix(word, "-") {
				continue
			}
			read.may[at] = true
			follows := followable
			if name != "ls" && slices.Contains(lists, name) {
				follows = gciFollows
			}
			read.sure[at] = at == 0 || !strings.HasPrefix(words[at-1], "-") || follows.MatchString(words[at-1])
			if name == "forfiles" {
				read.sure[at] = at > 0 && strings.EqualFold(words[at-1], "/p")
			}
			if plain++; plain <= 2 && slices.Contains(archived, name) {
				read.sure[at] = false
			}
		}
		return read
	}
	// others are the words that are no option, and before how many of the options in front of each may have taken one.
	var others, before []int
	value, ended, takers := false, false, 0
	// brought says an option surely brings the pattern, and may that one may.
	brought, may := false, false
	for at, word := range words {
		if value {
			value = false
			continue
		}
		if word == "--" && !ended {
			ended = true
			continue
		}
		if ended || len(word) < 2 || word[0] != '-' {
			others, before = append(others, at), append(before, takers)
			continue
		}
		next := ""
		if at+1 < len(words) {
			next = words[at+1]
		}
		one := tool.option(word, next)
		value = one.value
		if !one.known {
			takers++
		}
		brought, may = brought || one.known && one.pattern, may || one.pattern
	}
	for nth, at := range others {
		if !may && nth == 0 && before[nth] == 0 {
			read.pattern = at
		}
		read.may[at] = may || nth > 0
		// As many words as there are options that aren't known may be theirs, and one more is the text.
		texts := 1
		if brought {
			texts = 0
		}
		read.sure[at] = nth >= before[nth]+texts
	}
	return read
}

// option is what one of a tool's options does.
type option struct {
	// known: what it takes is told. value: that is the next word. pattern: it brings what to look for, or may.
	known, value, pattern bool
}

func (t tested) option(word, next string) option {
	if strings.HasPrefix(word, "--") {
		name, _, joined := strings.Cut(word, "=")
		pattern := slices.Contains(t.patterns, name)
		// Shortened, it may be one of those.
		short := !pattern && slices.ContainsFunc(t.patterns, func(one string) bool { return strings.HasPrefix(one, name) })
		switch {
		case joined:
			return option{known: !short, pattern: pattern || short}
		case slices.Contains(t.unsure, name):
			return option{}
		case slices.Contains(t.flags, name):
			return option{known: true, pattern: pattern}
		case slices.Contains(t.pairs, name), slices.Contains(longPairs, name):
			known := !slices.Contains(counts, name) || digits.MatchString(next)
			return option{known: known, value: known, pattern: pattern}
		case slices.Contains(longFlags, name):
			return option{known: true, pattern: pattern}
		}
		return option{pattern: short}
	}
	for at := 1; at < len(word); at++ {
		one, glued := word[at:at+1], at+1 < len(word)
		pattern := slices.Contains(t.patterns, "-"+one)
		switch {
		case strings.Contains(t.letters, one):
			if pattern {
				return option{known: !glued, pattern: true}
			}
		case strings.Contains(t.valued, one):
			return option{known: true, value: !glued, pattern: pattern}
		case strings.Contains(t.counted, one):
			known := digits.MatchString(word[at+1:]) || !glued && digits.MatchString(next)
			return option{known: known, value: known && !glued}
		default:
			// It may be any of them.
			return option{pattern: strings.ContainsAny(word[at:], "ef")}
		}
	}
	return option{known: true}
}
