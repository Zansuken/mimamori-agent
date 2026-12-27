package cmdline

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
)

const (
	// What is kept is more than what is shown, so that a secret over several lines is masked whole before it is cut.
	keptLines = 400
	keptBytes = 128 << 10
	// A line longer than lineBytes loses its end, lineBack before the cut too: a secret cut in two would not be known.
	lineBytes = 8 << 10
	lineBack  = 512
)

// escapes are the terminal's: colours, moves of the cursor, titles.
var escapes = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|\x1b[PX^_][^\x1b]*(?:\x1b\\\\)?|\x1b[ -/]*[0-~]")

// Tail is the end of what a command prints: its last whole lines, as a terminal would leave them.
type Tail struct {
	mu    sync.Mutex
	lines []string
	size  int
	line  []byte
	long  bool
	cut   bool
	wrote int
}

// Write takes what the command printed.
func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for rest := p; len(rest) > 0; {
		part, after, ended := bytes.Cut(rest, []byte("\n"))
		if room := lineBytes - len(t.line); len(part) > room {
			part, t.long = part[:room], true
		}
		t.line = append(t.line, part...)
		if ended {
			t.push()
		}
		rest = after
	}
	return len(p), nil
}

// push ends the line being written. Called with the lock held.
func (t *Tail) push() {
	line := t.line
	if t.long {
		line = line[:len(line)-lineBack]
	}
	text := escapes.ReplaceAllString(strings.ToValidUTF8(string(line), "\uFFFD"), "")
	// A progress bar writes over its own line.
	text = strings.TrimRight(text, "\r")
	text = text[strings.LastIndexByte(text, '\r')+1:]
	text = strings.Map(func(r rune) rune {
		if r != '\t' && (r < ' ' || r == 0x7f) {
			return -1
		}
		return r
	}, text)
	if t.long {
		text += "…"
	}
	t.line, t.long = t.line[:0], false
	t.lines, t.size = append(t.lines, text), t.size+len(text)+1
	for len(t.lines) > keptLines || t.size > keptBytes {
		t.size -= len(t.lines[0]) + 1
		t.lines, t.cut = t.lines[1:], true
	}
	t.wrote++
}

// finish takes the last line when it had no end.
func (t *Tail) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.line) > 0 {
		t.push()
	}
}

// Read is what is kept, and whether lines before it are gone. A line still being written is left out: a secret in it may
// not be whole.
func (t *Tail) Read() (text string, cut bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n"), t.cut
}

// Wrote rises with each line.
func (t *Tail) Wrote() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.wrote
}
