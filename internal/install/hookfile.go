package install

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// A hooks file is a JSON document with a "hooks" object of event names to matcher groups, each group holding command
// handlers: Codex's hooks.json (MIM-32) and Gemini CLI's settings.json (MIM-65) both take this shape. Mimamori puts its
// own group at the end of each event it follows, beside the person's, and tells its handlers apart by the end of their
// command (`hook --via <tool>`). Everything else in the file stays as it is.

// fileHook is one event Mimamori follows in a hooks file.
type fileHook struct {
	event   string
	matcher string
	// timeout is in the unit the tool reads: seconds for Codex, milliseconds for Gemini CLI. 0 leaves the tool's default.
	timeout int
}

// hookFile is one tool's hooks file and what Mimamori writes in it.
type hookFile struct {
	path    string
	via     string // the end of each of Mimamori's commands, such as "hook --via codex"
	hooks   []fileHook
	command string // the command each hook runs
	name    string // the handler's name, for a tool that shows one; "" for none
}

func (f hookFile) isMine(raw json.RawMessage) bool {
	var handler struct {
		Command string `json:"command"`
	}
	return json.Unmarshal(raw, &handler) == nil && strings.HasSuffix(strings.TrimSpace(handler.Command), f.via)
}

// without returns an event's matcher groups without Mimamori's handlers: a group left with no handler goes, the
// person's own groups and handlers stay as they are. found tells whether any of Mimamori's was there.
func (f hookFile) without(groups []json.RawMessage) (kept []json.RawMessage, found bool) {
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
			if f.isMine(h) {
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

// group is the matcher group Mimamori adds for one event.
func (f hookFile) group(h fileHook, command string) json.RawMessage {
	handler := object{}
	if f.name != "" {
		name, _ := json.Marshal(f.name)
		handler.set("name", name)
	}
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

// edit rewrites the file's "hooks" object: Mimamori's handlers are taken out of every event, then, when add is true, its
// own group is put back at the end of each event it follows. found tells whether any was there before.
func (f hookFile) edit(s *settings, add bool) (found bool) {
	hooks := s.doc.child("hooks")
	for _, event := range append([]string(nil), hooks.keys...) {
		var groups []json.RawMessage
		raw, _ := hooks.get(event)
		if json.Unmarshal(raw, &groups) != nil {
			continue
		}
		kept, mine := f.without(groups)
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
		for _, h := range f.hooks {
			var groups []json.RawMessage
			if raw, ok := hooks.get(h.event); ok {
				_ = json.Unmarshal(raw, &groups)
			}
			groups = append(groups, f.group(h, f.command))
			list, _ := json.Marshal(groups)
			hooks.set(h.event, list)
		}
	}
	s.doc.setChild("hooks", hooks)
	return found
}

// state reads the file: Missing without Mimamori's handlers, Installed when they are exactly what this mima writes,
// OutOfDate otherwise.
func (f hookFile) state() (State, *settings, error) {
	s, err := readSettings(f.path)
	if err != nil {
		return Missing, nil, err
	}
	current, _ := s.doc.MarshalJSON()
	probe, _ := readSettings(s.path)
	if !f.edit(probe, true) {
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

func (m machine) installHookFile(f hookFile) ([]step, error) {
	state, s, err := f.state()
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
		f.edit(fresh, true)
		return fresh.save(m.opts.Now())
	}}}, nil
}

func (m machine) uninstallHookFile(f hookFile) ([]step, error) {
	if !exists(f.path) {
		return nil, nil
	}
	s, err := readSettings(f.path)
	if err != nil {
		return nil, err
	}
	probe, _ := readSettings(f.path)
	if !f.edit(probe, false) {
		return nil, nil
	}
	return []step{{fmt.Sprintf("Remove Mimamori's hooks from %s, after a backup next to it", m.tilde(s.path)), func(context.Context) error {
		fresh, err := readSettings(f.path)
		if err != nil {
			return err
		}
		f.edit(fresh, false)
		if len(fresh.doc.keys) == 0 {
			// Nothing but Mimamori's hooks was in it: the file goes.
			return os.Remove(f.path)
		}
		return fresh.save(m.opts.Now())
	}}}, nil
}
