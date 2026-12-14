package install

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Codex is the OpenAI Codex CLI (MIM-32), as Check and mima status name it.
const Codex = "Codex"

// codexVia ends the command of every hook Mimamori adds to Codex: how mima tells its own handlers from the person's.
const codexVia = "hook --via codex"

// codexHook is one event Mimamori follows in Codex (https://learn.chatgpt.com/docs/hooks). Matchers only apply to the
// tool events; SessionEnd and Interrupt may run 3 seconds at most (1 by default), and the hook takes milliseconds.
type codexHook struct {
	event   string
	matcher string
	timeout int
}

// codexHooks are the events `mima install` adds to $CODEX_HOME/hooks.json, in this order. PostModelRequest carries a
// request's model and token counts, kept only while the team's Usage is on (decision 0042).
var codexHooks = []codexHook{
	{event: "SessionStart"},
	{event: "UserPromptSubmit"},
	{event: "PreToolUse", matcher: "*"},
	{event: "PermissionRequest", matcher: "*"},
	{event: "PostToolUse", matcher: "*"},
	{event: "PostModelRequest"},
	{event: "PreCompact"},
	{event: "SubagentStop"},
	{event: "Stop"},
	{event: "Interrupt", timeout: 3},
	{event: "SessionEnd", timeout: 3},
}

// codexHome is Codex's own folder: $CODEX_HOME, else ~/.codex.
func codexHome(opts Options) string {
	if dir := opts.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(opts.Home, ".codex")
}

func codexFound(opts Options) bool {
	if _, err := opts.LookPath("codex"); err == nil {
		return true
	}
	return isDir(codexHome(opts))
}

func (m machine) codexHooksPath() string { return filepath.Join(codexHome(m.opts), "hooks.json") }

// codexCommand is the command line each hook runs: the installed mima, by its absolute path.
func codexCommand(home, goos string) string {
	return shellWord(BinPath(home, goos), goos) + " " + codexVia
}

func isCodexHandler(raw json.RawMessage) bool {
	var handler struct {
		Command string `json:"command"`
	}
	return json.Unmarshal(raw, &handler) == nil && strings.HasSuffix(strings.TrimSpace(handler.Command), codexVia)
}

// withoutCodex returns an event's matcher groups without Mimamori's handlers: a group left with no handler goes, the
// person's own groups and handlers stay as they are. found tells whether any of Mimamori's was there.
func withoutCodex(groups []json.RawMessage) (kept []json.RawMessage, found bool) {
	for _, raw := range groups {
		var group object
		if json.Unmarshal(raw, &group) != nil {
			kept = append(kept, raw)
			continue
		}
		var handlers []json.RawMessage
		hooksRaw, ok := group.get("hooks")
		if !ok || json.Unmarshal(hooksRaw, &handlers) != nil {
			kept = append(kept, raw)
			continue
		}
		var mine bool
		others := handlers[:0:0]
		for _, h := range handlers {
			if isCodexHandler(h) {
				mine = true
				continue
			}
			others = append(others, h)
		}
		if !mine {
			kept = append(kept, raw)
			continue
		}
		found = true
		if len(others) == 0 {
			continue
		}
		list, _ := json.Marshal(others)
		group.set("hooks", list)
		out, _ := group.MarshalJSON()
		kept = append(kept, out)
	}
	return kept, found
}

// codexGroup is the matcher group Mimamori adds for one event.
func codexGroup(h codexHook, command string) json.RawMessage {
	handler := object{}
	handler.set("type", json.RawMessage(`"command"`))
	cmd, _ := json.Marshal(command)
	handler.set("command", cmd)
	if h.timeout > 0 {
		handler.set("timeout", json.RawMessage(fmt.Sprint(h.timeout)))
	}
	handlerRaw, _ := handler.MarshalJSON()
	group := object{}
	if h.matcher != "" {
		matcher, _ := json.Marshal(h.matcher)
		group.set("matcher", matcher)
	}
	group.set("hooks", json.RawMessage("["+string(handlerRaw)+"]"))
	raw, _ := group.MarshalJSON()
	return raw
}

// editCodex rewrites the hooks file's "hooks" object: Mimamori's handlers are taken out of every event, then, when add
// is true, its own group is put back at the end of each event it follows. found tells whether any was there before.
func editCodex(s *settings, command string, add bool) (found bool) {
	hooks := s.doc.child("hooks")
	for _, event := range append([]string(nil), hooks.keys...) {
		var groups []json.RawMessage
		raw, _ := hooks.get(event)
		if json.Unmarshal(raw, &groups) != nil {
			continue
		}
		kept, mine := withoutCodex(groups)
		if !mine {
			continue
		}
		found = true
		if len(kept) == 0 {
			hooks.remove(event)
			continue
		}
		list, _ := json.Marshal(kept)
		hooks.set(event, list)
	}
	if add {
		for _, h := range codexHooks {
			var groups []json.RawMessage
			if raw, ok := hooks.get(h.event); ok {
				_ = json.Unmarshal(raw, &groups)
			}
			groups = append(groups, codexGroup(h, command))
			list, _ := json.Marshal(groups)
			hooks.set(h.event, list)
		}
	}
	s.doc.setChild("hooks", hooks)
	return found
}

// codexState reads the hooks file: Missing without Mimamori's handlers, Installed when they are exactly what this mima
// writes, OutOfDate otherwise.
func (m machine) codexState() (State, *settings, error) {
	s, err := readSettings(m.codexHooksPath())
	if err != nil {
		return Missing, nil, err
	}
	current, _ := s.doc.MarshalJSON()
	probe, _ := readSettings(s.path)
	if !editCodex(probe, codexCommand(m.opts.Home, m.opts.GOOS), true) {
		return Missing, s, nil
	}
	wanted, _ := probe.doc.MarshalJSON()
	if canonical(current) == canonical(wanted) {
		return Installed, s, nil
	}
	return OutOfDate, s, nil
}

// canonical compares two JSON documents by content, whatever their spacing.
func canonical(raw []byte) string {
	var out bytes.Buffer
	if json.Compact(&out, raw) != nil {
		return string(raw)
	}
	return out.String()
}

func (m machine) installCodex() ([]step, error) {
	state, s, err := m.codexState()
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
	what := fmt.Sprintf("%s Mimamori's hooks in %s", verb, m.tilde(s.path))
	if s.existed {
		what += ", after a backup next to it"
	}
	return []step{{what, func(context.Context) error {
		fresh, err := readSettings(s.path)
		if err != nil {
			return err
		}
		editCodex(fresh, codexCommand(m.opts.Home, m.opts.GOOS), true)
		return fresh.save(m.opts.Now())
	}}}, nil
}

func (m machine) uninstallCodex() ([]step, error) {
	path := m.codexHooksPath()
	if !exists(path) {
		return nil, nil
	}
	s, err := readSettings(path)
	if err != nil {
		return nil, err
	}
	probe, _ := readSettings(path)
	if !editCodex(probe, "", false) {
		return nil, nil
	}
	return []step{{fmt.Sprintf("Remove Mimamori's hooks from %s, after a backup next to it", m.tilde(s.path)), func(context.Context) error {
		fresh, err := readSettings(path)
		if err != nil {
			return err
		}
		editCodex(fresh, "", false)
		if len(fresh.doc.keys) == 0 {
			// Nothing but Mimamori's hooks was in it: the file goes.
			return os.Remove(path)
		}
		return fresh.save(m.opts.Now())
	}}}, nil
}
