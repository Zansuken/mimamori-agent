package install

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Antigravity is Google Antigravity (MIM-67), as Check and mima status name it: its app, its CLI (agy) and its editor.
const Antigravity = "Antigravity"

// antigravityVia ends the command of every hook Mimamori adds to Antigravity.
const antigravityVia = "hook --via antigravity"

// antigravityEntry is the name of Mimamori's hook in Antigravity's global hooks file.
const antigravityEntry = "mimamori"

// antigravityTimeout is each handler's timeout, in seconds (Antigravity's default is 30): the hook takes milliseconds.
const antigravityTimeout = 5

// antigravityEvents are the events Mimamori's hook follows (antigravity.google/docs/hooks, decision 0062), in this
// order. PostInvocation is left out: it maps to nothing. The tool events wrap their handler in a matcher, a regular
// expression on the tool's name.
var antigravityEvents = []struct {
	event string
	tool  bool
}{
	{"SessionStart", false},
	{"PreInvocation", false},
	{"PreToolUse", true},
	{"PostToolUse", true},
	{"Stop", false},
}

// antigravityDir is the folder Antigravity shares with Gemini CLI: `~/.gemini`.
func antigravityDir(opts Options) string { return filepath.Join(opts.Home, ".gemini") }

// antigravityFound: the agy command, or one of the folders the app, the CLI and the editor keep their data in.
func antigravityFound(opts Options) bool {
	if _, err := opts.LookPath("agy"); err == nil {
		return true
	}
	if exists(filepath.Join(opts.Home, ".local", "bin", "agy")) {
		return true
	}
	for _, dir := range []string{"antigravity", "antigravity-cli", "antigravity-ide"} {
		if isDir(filepath.Join(antigravityDir(opts), dir)) {
			return true
		}
	}
	return false
}

func (m machine) antigravityPath() string {
	return filepath.Join(antigravityDir(m.opts), "config", "hooks.json")
}

// antigravityHook is Mimamori's entry in the hooks file: every event runs `mima hook --via antigravity`.
func (m machine) antigravityHook() json.RawMessage {
	command := shellWord(BinPath(m.opts.Home, m.opts.GOOS), m.opts.GOOS) + " " + antigravityVia
	handler := object{}
	handler.set("type", json.RawMessage(`"command"`))
	cmd, _ := json.Marshal(command)
	handler.set("command", cmd)
	handler.set("timeout", json.RawMessage(fmt.Sprint(antigravityTimeout)))
	handlerRaw, _ := handler.MarshalJSON()
	list := json.RawMessage("[" + string(handlerRaw) + "]")
	entry := object{}
	for _, e := range antigravityEvents {
		if !e.tool {
			entry.set(e.event, list)
			continue
		}
		group := object{}
		group.set("matcher", json.RawMessage(`".*"`))
		group.set("hooks", list)
		groupRaw, _ := group.MarshalJSON()
		entry.set(e.event, json.RawMessage("["+string(groupRaw)+"]"))
	}
	raw, _ := entry.MarshalJSON()
	return raw
}

// antigravityState reads the hooks file: Missing without Mimamori's entry, Installed when it is exactly what this mima
// writes, OutOfDate otherwise.
func (m machine) antigravityState() (State, *settings, error) {
	s, err := readSettings(m.antigravityPath())
	if err != nil {
		return Missing, nil, err
	}
	raw, ok := s.doc.get(antigravityEntry)
	if !ok {
		return Missing, s, nil
	}
	if canonical(raw) == canonical(m.antigravityHook()) {
		return Installed, s, nil
	}
	return OutOfDate, s, nil
}

func (m machine) installAntigravity() ([]step, error) {
	state, s, err := m.antigravityState()
	if err != nil {
		return nil, err
	}
	if state == Installed {
		return nil, nil
	}
	verb := "Add"
	if state == OutOfDate {
		verb = "Update"
	}
	what := fmt.Sprintf("%s Mimamori's hook in %s", verb, m.tilde(s.path))
	if s.existed {
		what += ", after a backup next to it"
	}
	return []step{{what, func(context.Context) error {
		fresh, err := readSettings(s.path)
		if err != nil {
			return err
		}
		fresh.doc.set(antigravityEntry, m.antigravityHook())
		return fresh.save(m.opts.Now())
	}}}, nil
}

func (m machine) uninstallAntigravity() ([]step, error) {
	path := m.antigravityPath()
	if !exists(path) {
		return nil, nil
	}
	s, err := readSettings(path)
	if err != nil {
		return nil, err
	}
	if _, ok := s.doc.get(antigravityEntry); !ok {
		return nil, nil
	}
	return []step{{fmt.Sprintf("Remove Mimamori's hook from %s, after a backup next to it", m.tilde(path)), func(context.Context) error {
		fresh, err := readSettings(path)
		if err != nil {
			return err
		}
		fresh.doc.remove(antigravityEntry)
		if len(fresh.doc.keys) == 0 {
			// Nothing but Mimamori's hook was in it: the file goes.
			return os.Remove(path)
		}
		return fresh.save(m.opts.Now())
	}}}, nil
}
