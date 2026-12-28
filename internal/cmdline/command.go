// Package cmdline runs one line a project's settings hold, once the machine's owner agreed to it (MIM-166, decision
// 0123): with the member's own shell and environment, less what is `mima`'s, and in such a way that all it starts can be
// ended, after a crash of `mima` too. Who agreed is not its business: internal/drive asks that before it calls Start.
package cmdline

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
)

const (
	windows = runtime.GOOS == "windows"

	// MaxText and MaxName bound a line and a name (packages/protocol commands.ts), in UTF-16 units as zod counts.
	MaxText = 1000
	MaxName = 40
	// drainWait bounds the wait for the last of the output, once everything known has ended.
	drainWait = 2 * time.Second
)

// hidden are characters that read as something else than they are, or as nothing, beside the categories Shown names.
var hidden = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x034F, Hi: 0x034F, Stride: 1}, {Lo: 0x115F, Hi: 0x1160, Stride: 1}, {Lo: 0x17B4, Hi: 0x17B5, Stride: 1},
		{Lo: 0x180B, Hi: 0x180F, Stride: 1}, {Lo: 0x2065, Hi: 0x2065, Stride: 1}, {Lo: 0x2800, Hi: 0x2800, Stride: 1}, {Lo: 0x3164, Hi: 0x3164, Stride: 1},
		{Lo: 0xFE00, Hi: 0xFE0F, Stride: 1}, {Lo: 0xFFA0, Hi: 0xFFA0, Stride: 1}, {Lo: 0xFFF0, Hi: 0xFFFD, Stride: 1},
	},
	R32: []unicode.Range32{{Lo: 0xE0000, Hi: 0xE0FFF, Stride: 1}},
}

// Shown says whether a page shows s for what it is: one line of at most limit, with no space around it and no character
// that reads as nothing or as another (packages/protocol hidesSomething).
func Shown(s string, limit int) bool {
	if s == "" || s != strings.TrimSpace(s) || len(utf16.Encode([]rune(s))) > limit {
		return false
	}
	for _, r := range s {
		if r != ' ' && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.Zl, unicode.Zp, unicode.Zs, hidden) {
			return false
		}
	}
	return true
}

// ours is one of `mima`'s tokens, wherever it stands.
var ours = regexp.MustCompile(`mim[arv]_[A-Za-z0-9_\-]{20,}`)

// pathOnly has Windows look for a program in the PATH alone, never first in the folder the command runs in: there, a
// `git.bat` an agent wrote would stand for git.
const pathOnly = "NoDefaultCurrentDirectoryInExePath"

// Env is the member's environment without anything of `mima`'s: no variable it names, none that holds a token of its own.
// On Windows it has pathOnly besides.
func Env(environ []string) []string {
	kept := make([]string, 0, len(environ)+1)
	for _, v := range environ {
		// Windows keeps each drive's folder in variables whose name starts with "=".
		name, _, _ := strings.Cut(strings.TrimPrefix(v, "="), "=")
		if strings.HasPrefix(strings.ToUpper(name), "MIMAMORI_") || ours.MatchString(v) {
			continue
		}
		kept = append(kept, v)
	}
	if windows {
		return withPathOnly(kept)
	}
	return kept
}

// PathOnly gives cmd pathOnly, whatever its environment said of it: an agent npm installed is a script that starts `node`
// by its bare name, and a `node.exe` of the project would run in its place, before any gate (MIM-216). To be called once
// cmd has its folder and its environment. It changes nothing on macOS and Linux, which never look there first.
func PathOnly(cmd *exec.Cmd) {
	if windows {
		cmd.Env = withPathOnly(cmd.Environ())
	}
}

// withPathOnly is environ with pathOnly once, in place of any value it had under any spelling.
func withPathOnly(environ []string) []string {
	kept := make([]string, 0, len(environ)+1)
	for _, v := range environ {
		if name, _, _ := strings.Cut(v, "="); !strings.EqualFold(name, pathOnly) {
			kept = append(kept, v)
		}
	}
	return append(kept, pathOnly+"=1")
}

// Member is a process a command started, by its number and what tells it from a later one with the same number.
type Member struct {
	Pid   int    `json:"pid"`
	Start string `json:"start"`
}

// Process is a command that runs.
type Process struct {
	Tail *Tail
	tree *tree
	done chan struct{}
	code *int
	once sync.Once
}

// Start runs text in dir. seen is told of the processes it started, first before the text runs at all, then each time
// they change: written down, they are what End needs after a crash. When it fails, nothing runs.
func Start(text, dir string, env []string, seen func([]Member) error) (*Process, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd, err := shell(text)
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, err
	}
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, writer, writer
	started, err := begin(cmd, seen)
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	p := &Process{Tail: &Tail{}, tree: started, done: make(chan struct{})}
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(p.Tail, reader)
		close(drained)
	}()
	go func() {
		err := cmd.Wait()
		// What it left running ends with it.
		p.tree.end()
		select {
		case <-drained:
		case <-time.After(drainWait):
		}
		_ = reader.Close()
		<-drained
		p.Tail.finish()
		p.code = exitCode(err)
		close(p.done)
	}()
	return p, nil
}

func exitCode(err error) *int {
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 {
			return nil
		}
		code = exit.ExitCode()
	}
	return &code
}

// Done is closed once the command ended, and all it started with it.
func (p *Process) Done() <-chan struct{} { return p.done }

// Code is its exit code once Done, nil when it has none (a signal ended it).
func (p *Process) Code() *int { return p.code }

// Stop ends the command and everything it started. It returns at once: Done says when it is over.
func (p *Process) Stop() { p.once.Do(func() { go p.tree.end() }) }
