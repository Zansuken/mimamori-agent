package drive

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/install"
)

// `mima closed-gate <what>` (decision 0121): the `PreToolUse` hook of a driven Claude Code or Codex turn, which
// OpenCode's plugin runs too. It refuses a call that reaches the closed part, and says nothing of any other: the
// agent's own mode decides on those. What it can't read, it blocks.

const closedNoRead = "Mimamori couldn't check this call, so it doesn't run."

// word is the closure as one plain word of a command line.
func (c closure) word() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func readClosure(word string) (closure, bool) {
	var c closure
	raw, err := base64.RawURLEncoding.DecodeString(word)
	ok := err == nil && json.Unmarshal(raw, &c) == nil
	return c, ok && filepath.IsAbs(c.Home) && filepath.IsAbs(c.Dir)
}

// ClosedGate answers one call. It returns the exit code: 2 blocks the call.
func ClosedGate(what string, in io.Reader, out, why io.Writer) int {
	c, ok := readClosure(what)
	var call struct {
		Tool  string          `json:"tool_name"`
		Input json.RawMessage `json:"tool_input"`
		Dir   string          `json:"cwd"`
	}
	if !ok || json.NewDecoder(io.LimitReader(in, 64<<20)).Decode(&call) != nil || call.Tool == "" {
		_, _ = fmt.Fprintln(why, closedNoRead)
		return 2
	}
	refused := c.told(call.Tool, call.Input, call.Dir)
	if refused == "" {
		return 0
	}
	err := json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": refused,
	}})
	if err != nil {
		return 2
	}
	return 0
}

// why is why a call doesn't run, without the part of it that is quoted (closed_part.go), or "" for one the folder doesn't
// concern.
func (c closure) why(tool string, input json.RawMessage, cwd string) string {
	return c.answer(tool, input, cwd, false)
}

// answer judges a call, and says why it doesn't run. It always answers in time: an agent that waits too long for a hook
// may go on without it.
func (c closure) answer(tool string, input json.RawMessage, cwd string, quotes bool) string {
	return inTime(judgeLimit, func() string {
		c := c.looking()
		switch {
		case !c.refuses(tool, input, cwd):
			return ""
		case c.look.late.Load():
			return closedTooLong
		}
		said := closedWhy
		if hint := c.hint(tool, input, cwd); hint != "" {
			said = closedFirst + " " + hint
		}
		if quotes && len(input) <= maxQuoted {
			said = c.partOf(said, tool, input, cwd)
		}
		return said
	})
}

// refuses judges a call as an agent sent it, its input an object or one text.
func (c closure) refuses(tool string, input json.RawMessage, cwd string) bool {
	if cwd == "" || !filepath.IsAbs(cwd) {
		cwd = c.Dir
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil {
		var one any
		if len(input) > 0 && json.Unmarshal(input, &one) != nil {
			return true
		}
		args = map[string]any{"command": one}
	}
	return c.call(tool, args, cwd)
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// hook is the gate as Claude Code's settings name it. A shell runs it, which may be PowerShell: a program whose path
// needs quotes is given with its arguments apart, where no shell is.
func (c closure) hook() (map[string]any, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	hook := map[string]any{"type": "command", "timeout": 20, "onFailure": "block"}
	if plainPath.MatchString(filepath.ToSlash(program)) {
		hook["command"] = install.ShellWord(program, runtime.GOOS) + " closed-gate " + c.word()
	} else {
		hook["command"], hook["args"] = program, []string{"closed-gate", c.word()}
	}
	return hook, nil
}

// claudeDenies are Claude Code's own rules against what is in the closed part when the turn starts: what is left where
// the machine's policy stops hooks.
func (c closure) claudeDenies() []string {
	var rules []string
	root := credentials.Dir(c.Home)
	own := func(path string) bool {
		for _, dir := range c.Own {
			if sameName(filepath.Clean(dir), path) {
				return true
			}
		}
		return false
	}
	add := func(dir string, but ...string) {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			rule, ok := claudePath(filepath.ToSlash(path))
			if !ok || own(path) || oneOf(entry.Name(), but) || strings.ContainsAny(path, "*?[]{}()") {
				continue
			}
			if entry.IsDir() {
				rule += "/**"
			}
			rules = append(rules, "Read("+rule+")", "Edit("+rule+")")
		}
	}
	add(root, "files", "worktrees")
	add(filepath.Join(root, "files"))
	add(filepath.Join(root, "worktrees"))
	for _, name := range c.sockNames() {
		if strings.ContainsAny(name, "*?[]{}()") {
			continue
		}
		if rule, ok := claudePath(filepath.ToSlash(name)); ok {
			rules = append(rules, "Read("+rule+"/**)", "Edit("+rule+"/**)")
		}
	}
	return rules
}

// claudePath is an absolute path, with slashes, as a rule of Claude Code's names it: `//` from the disk's root, a
// Windows drive as `//c/`. None for a network share.
func claudePath(path string) (string, bool) {
	switch {
	case len(path) > 1 && path[1] == ':':
		path = "/" + strings.ToLower(path[:1]) + path[2:]
	case !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//"):
		return "", false
	}
	return "/" + path, true
}
