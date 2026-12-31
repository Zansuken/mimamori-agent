package drive

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// The notes Claude Code keeps for itself, read when their member opens the list in Settings, Memory (MIM-254, decision
// 0133). For the linked projects only. What leaves is each note's line and its text, masked: never a path, a file's name
// or a folder. Nothing is ever written there, and no log or error says a word of a note.

// The limits of a list (packages/protocol claude-notes.ts).
const (
	MaxClaudeNotes    = 100
	maxClaudeNoteLine = 500
	maxClaudeNoteText = 1000
)

// The bounds of what is read of a project's folder.
const (
	maxClaudeNoteFiles = 200
	maxClaudeNoteSize  = 64 << 10
	// maxNotesEntries is what of a folder is listed, whatever is in it.
	maxNotesEntries = 5000
)

const claudeIndex = "MEMORY.md"

// ClaudeNote is one of the notes, as it leaves.
type ClaudeNote struct {
	Project string `json:"project"`
	Line    string `json:"line"`
	// Text is what the note says beyond its line, "" for nothing.
	Text string `json:"text,omitempty"`
}

// LinkedProject is a folder linked on this machine.
type LinkedProject struct{ Project, Dir string }

// ClaudeNotes are the notes Claude Code keeps for these projects, and how many it has that are not in the list. None for
// a project whose folder can't be told for sure.
func (m *Manager) ClaudeNotes(ctx context.Context, links []LinkedProject) (found []ClaudeNote, left int) {
	found = []ClaudeNote{}
	type kept struct {
		link  LinkedProject
		place notesPlace
		// mixed says two projects give this folder: whose a note is can't be told.
		mixed bool
	}
	var all []*kept
	for _, link := range links {
		if ctx.Err() != nil {
			break
		}
		place, ok := m.notesPlaceOf(ctx, link.Dir)
		if !ok {
			continue
		}
		same := slices.IndexFunc(all, func(k *kept) bool { return samePath(k.place.at(), place.at()) })
		if same < 0 {
			all = append(all, &kept{link: link, place: place})
			continue
		}
		// Two folders of one repository share its notes: they are listed once, for the one nearest to its root.
		one := all[same]
		if !samePath(one.place.root, place.root) {
			one.mixed = true
		} else if len(resolve(link.Dir)) < len(resolve(one.link.Dir)) {
			one.link = link
		}
	}
	for _, one := range all {
		if one.mixed {
			continue
		}
		private := []string{m.opts.Home, one.link.Dir, one.place.root, m.opts.ClaudeConfig(), one.place.at()}
		read, more := readClaudeNotes(ctx, one.place, private)
		left += more
		for _, note := range read {
			if len(found) == MaxClaudeNotes {
				left++
				continue
			}
			note.Project = one.link.Project
			found = append(found, note)
		}
	}
	return found, left
}

// enter opens the folder of this name in root, unless it is a link, or becomes one before it is open.
func enter(root *os.Root, name string) (*os.Root, error) {
	seen, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !seen.IsDir() {
		return nil, errNotPlain
	}
	afterLook(name)
	in, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := in.Stat("."); err != nil || !os.SameFile(seen, opened) {
		_ = in.Close()
		return nil, errNotPlain
	}
	return in, nil
}

var errNotPlain = errors.New("not a plain file or folder")

// afterLook is a test's: it runs between the look at a file or a folder and its opening.
var afterLook = func(string) {}

// readNoteFile reads a regular file of root whole. The file that is read is the one that was looked at, and never one
// outside root.
func readNoteFile(root *os.Root, name string) (string, error) {
	seen, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !seen.Mode().IsRegular() || seen.Size() > maxClaudeNoteSize {
		return "", errNotPlain
	}
	afterLook(name)
	// Without waiting: what is there by now may be a pipe.
	f, err := root.OpenFile(name, os.O_RDONLY|withoutWaiting, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(seen, opened) {
		return "", errNotPlain
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxClaudeNoteSize+1))
	if err != nil || len(raw) > maxClaudeNoteSize || !utf8.Valid(raw) {
		return "", errNotPlain
	}
	return strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n"), nil
}

// readClaudeNotes reads the notes of a folder, those about their member first. Their project is left to be said.
func readClaudeNotes(ctx context.Context, place notesPlace, private []string) (found []ClaudeNote, left int) {
	root, err := os.OpenRoot(place.base)
	if err != nil {
		return nil, 0
	}
	defer func() { _ = root.Close() }()
	for _, name := range place.within {
		in, err := enter(root, name)
		if err != nil {
			return nil, 0
		}
		_ = root.Close()
		root = in
	}
	folder, err := root.Open(".")
	if err != nil {
		return nil, 0
	}
	entries, _ := folder.ReadDir(maxNotesEntries)
	_ = folder.Close()
	var files []string
	for _, entry := range entries {
		if name := entry.Name(); strings.EqualFold(filepath.Ext(name), ".md") && !entry.IsDir() && !strings.EqualFold(name, claudeIndex) {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	leaves := leaving{private: private, files: files}
	words, alone := map[string]string{}, []string{}
	if index, err := readNoteFile(root, claudeIndex); err == nil {
		words, alone = readIndex(index)
	}
	type ranked struct {
		note ClaudeNote
		rank int
	}
	var all []ranked
	seen := map[string]bool{}
	add := func(rank int, line, text string) {
		note, ok := leaves.note(line, text)
		if !ok {
			left++
			return
		}
		if !seen[note.Line] {
			seen[note.Line] = true
			all = append(all, ranked{note, rank})
		}
	}
	for i, name := range files {
		if i >= maxClaudeNoteFiles || ctx.Err() != nil {
			left += len(files) - i
			break
		}
		raw, err := readNoteFile(root, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			left++
			continue
		}
		description, kind, body := noteParts(raw)
		if strings.TrimSpace(description+body) == "" {
			continue
		}
		rank := 1
		if kind == "user" || kind == "feedback" {
			rank = 0
		}
		add(rank, cmp.Or(description, words[strings.ToLower(name)], firstWords(body)), body)
	}
	for _, line := range alone {
		add(1, line, "")
	}
	slices.SortStableFunc(all, func(a, b ranked) int { return cmp.Compare(a.rank, b.rank) })
	for _, one := range all {
		found = append(found, one.note)
	}
	return found, left
}

var (
	noteKind = regexp.MustCompile(`(?m)^[ \t]*type:[ \t]*["']?(\w+)`)
	// noteLink is a link to an address, and noteName one to another note by its name.
	// (its words may hold brackets, its address a pair of parentheses).
	noteLink = regexp.MustCompile(`!?\[((?:[^\[\]\n]|\[[^\[\]\n]*\])*)\]\(((?:[^()\n]|\([^()\n]*\))*)\)`)
	// What is left of a link written another way, and the line that gives a link's address apart.
	linkRest  = regexp.MustCompile(`\]\([^)\n]*\)?`)
	linkApart = regexp.MustCompile(`^[ \t]*\[[^\]\n]+\]:`)
	noteName  = regexp.MustCompile(`\[\[[^\]\n]*\]\]`)
	listItem  = regexp.MustCompile(`^[ \t]{0,3}[-*+][ \t]+(.+)$`)
	// lineMarks are what Markdown writes before a line's words.
	lineMarks = regexp.MustCompile(`^(?:[ \t]*(?:#{1,6}|[-*+>])[ \t]+)+`)
)

// noteParts takes a note's file apart: what its head says of it, and what follows.
func noteParts(raw string) (description, kind, body string) {
	head, rest, ok := cutHead(raw)
	if !ok {
		return "", "", raw
	}
	_, description, _ = headSays(head)
	if found := noteKind.FindStringSubmatch(head); found != nil {
		kind = found[1]
	}
	return description, kind, rest
}

// cutHead parts a file's front matter from what follows.
func cutHead(raw string) (head, rest string, ok bool) {
	first, after, _ := strings.Cut(raw, "\n")
	if strings.TrimRight(first, " \t") != "---" {
		return "", raw, false
	}
	at := 0
	for line := range strings.Lines(after) {
		if strings.TrimRight(line, " \t\n") == "---" {
			return raw[:len(first)+1+at+len(line)], after[at+len(line):], true
		}
		at += len(line)
	}
	return "", raw, false
}

// readIndex reads MEMORY.md: what it says of each file, by its name in lower case, and the lines that are notes themselves, as
// older versions wrote them.
func readIndex(raw string) (words map[string]string, alone []string) {
	words, alone = map[string]string{}, []string{}
	_, raw, _ = cutHead(raw)
	for line := range strings.Lines(raw) {
		item := listItem.FindStringSubmatch(strings.TrimRight(line, "\n"))
		if item == nil {
			continue
		}
		file := ""
		for _, link := range noteLink.FindAllStringSubmatch(item[1], -1) {
			to, err := url.PathUnescape(strings.Trim(link[2], "<> "))
			if err == nil && strings.EqualFold(path.Ext(to), ".md") && !strings.Contains(to, "://") {
				file = strings.ToLower(path.Base(to))
				break
			}
		}
		switch {
		case file != "":
			if words[file] == "" {
				words[file] = item[1]
			}
		case !noteName.MatchString(item[1]):
			alone = append(alone, item[1])
		}
	}
	return words, alone
}

func firstWords(body string) string {
	for line := range strings.Lines(body) {
		if words := strings.TrimSpace(lineMarks.ReplaceAllString(line, "")); words != "" {
			return words
		}
	}
	return ""
}

// leaving is what a note must lose before it leaves: folders and files no word of it may name.
type leaving struct{ private, files []string }

// note is a note as it may leave; false when its line names a place of this machine.
func (l leaving) note(line, text string) (ClaudeNote, bool) {
	// One for both, so that what is masked in the text is in the line too.
	var secrets mask.Masker
	text = secrets.Text(text)
	shown, ok := l.line(secrets.Text(line))
	if !ok || shown == "" {
		return ClaudeNote{}, false
	}
	// Again: a mark or a character nobody sees may have stood in the middle of a secret.
	shown = secrets.Text(shown)
	note := ClaudeNote{Line: shortened(shown, maxClaudeNoteLine)}
	var kept []string
	for one := range strings.Lines(text) {
		one, ok := l.line(one)
		if !ok || one == "" && (len(kept) == 0 || kept[len(kept)-1] == "") {
			continue
		}
		kept = append(kept, one)
	}
	text = shortened(secrets.Text(strings.Trim(strings.Join(kept, "\n"), "\n")), maxClaudeNoteText)
	if plainWords(text) != plainWords(shown) {
		note.Text = text
	}
	// The server closes the channel on an answer it would not take.
	return note, note.valid()
}

// valid is packages/protocol's ClaudeNote, its project aside.
func (n ClaudeNote) valid() bool {
	seen := func(text string, max int, control func(rune) bool) bool {
		return Length(text) <= max && strings.TrimSpace(text) == text && notes.Seen(text) == text && !strings.ContainsFunc(text, control)
	}
	breaks := func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) }
	return n.Line != "" && seen(n.Line, maxClaudeNoteLine, breaks) &&
		seen(n.Text, maxClaudeNoteText, func(r rune) bool { return r != '\n' && breaks(r) })
}

// line is one line without its marks, its links' addresses and what nobody sees; false when it names a place.
func (l leaving) line(line string) (string, bool) {
	line = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Co, unicode.Cs, unicode.Noncharacter_Code_Point):
			return -1
		}
		return r
	}, line)
	line = notes.Seen(line)
	if linkApart.MatchString(line) {
		return "", false
	}
	line = linkRest.ReplaceAllString(noteLink.ReplaceAllString(line, "$1"), "]")
	line = noteName.ReplaceAllString(line, "")
	line = strings.ReplaceAll(lineMarks.ReplaceAllString(line, ""), "**", "")
	line = strings.TrimSpace(notes.Seen(strings.Join(strings.Fields(line), " ")))
	if quotesAPath(line, l.private) {
		return "", false
	}
	small := strings.ToLower(line)
	if strings.Contains(small, strings.ToLower(claudeIndex)) ||
		slices.ContainsFunc(l.files, func(file string) bool {
			file = strings.ToLower(file)
			// Without its end too, when it can't be a mere word.
			stem := strings.TrimSuffix(file, ".md")
			return strings.Contains(small, file) || strings.ContainsAny(stem, "_-") && strings.Contains(small, stem)
		}) {
		return "", false
	}
	return line, true
}

// shortened cuts a text to max with a mark that says so, never through an emoji.
func shortened(text string, max int) string {
	if Length(text) <= max {
		return text
	}
	return strings.TrimSpace(notes.Seen(cut(text, max-1))) + "…"
}

func plainWords(text string) string {
	return strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(text), " "), "."))
}
