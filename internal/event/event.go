// Package event turns a coding tool's hook input into a Mimamori event.
//
// Ironclad rule: the event carries metadata only. Never a prompt, an agent reply, file content,
// a shell command or a file path. Map reads the few fields it needs and drops everything else.
package event

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// ProtocolVersion matches PROTOCOL_VERSION in packages/protocol.
const ProtocolVersion = 1

const maxToolNameLength = 64

// The plugin a hook comes from, given by `mima hook --via` (decision 0015).
const (
	ViaClaude = "claude"
	ViaCursor = "cursor"
)

// Event is the shape sent to the server. Field order and names match packages/protocol.
type Event struct {
	V        int     `json:"v"`
	ID       string  `json:"id"`
	At       string  `json:"at"`
	Tool     string  `json:"tool"`
	Session  string  `json:"session"`
	Project  *string `json:"project"`
	Kind     string  `json:"kind"`
	ToolName *string `json:"toolName"`
}

// input lists the only hook fields Map reads. Claude Code uses snake_case ids; Cursor adds its own.
type input struct {
	HookEventName  string   `json:"hook_event_name"`
	SessionID      string   `json:"session_id"`
	ConversationID string   `json:"conversation_id"`
	Cwd            string   `json:"cwd"`
	WorkspaceRoots []string `json:"workspace_roots"`
	ToolName       string   `json:"tool_name"`
	CursorVersion  *string  `json:"cursor_version"`
}

// kinds maps Claude Code and Cursor hook names to event kinds. Any other hook is ignored.
var kinds = map[string]string{
	"SessionStart":       "session-start",
	"sessionStart":       "session-start",
	"SessionEnd":         "session-end",
	"sessionEnd":         "session-end",
	"UserPromptSubmit":   "prompt-submit",
	"beforeSubmitPrompt": "prompt-submit",
	"PreToolUse":         "tool-start",
	"preToolUse":         "tool-start",
	"PostToolUse":        "tool-end",
	"postToolUse":        "tool-end",
	"PostToolUseFailure": "tool-end",
	"postToolUseFailure": "tool-end",
	"Notification":       "waiting",
	"PermissionRequest":  "waiting",
	"Stop":               "stop",
	"stop":               "stop",
	"SubagentStop":       "subagent-stop",
	"subagentStop":       "subagent-stop",
	"PreCompact":         "compact",
	"preCompact":         "compact",
}

// Map builds the event for a hook input, given the plugin the hook comes from (ViaClaude, ViaCursor, or "" for a hook
// written before --via existed). ok is false when Mimamori does not follow the hook, and when Cursor runs a Claude Code
// hook: its own plugin already sends that event.
func Map(raw []byte, via string, now time.Time, newID func() string) (ev Event, ok bool, err error) {
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		return Event{}, false, err
	}
	if via == ViaClaude && in.CursorVersion != nil {
		return Event{}, false, nil
	}
	kind, known := kinds[in.HookEventName]
	if !known {
		return Event{}, false, nil
	}
	session := in.SessionID
	if session == "" {
		session = in.ConversationID
	}
	if session == "" {
		return Event{}, false, nil
	}
	tool := "claude-code"
	if via == ViaCursor || (via == "" && in.CursorVersion != nil) {
		tool = "cursor"
	}
	ev = Event{
		V:       ProtocolVersion,
		ID:      newID(),
		At:      now.UTC().Format(time.RFC3339Nano),
		Tool:    tool,
		Session: session,
		Project: projectName(in),
		Kind:    kind,
	}
	if (kind == "tool-start" || kind == "tool-end") && in.ToolName != "" {
		name := in.ToolName
		if len(name) > maxToolNameLength {
			name = name[:maxToolNameLength]
		}
		ev.ToolName = &name
	}
	return ev, true, nil
}

// projectName keeps the project folder's name only, never its path.
func projectName(in input) *string {
	dir := in.Cwd
	if dir == "" && len(in.WorkspaceRoots) > 0 {
		dir = in.WorkspaceRoots[0]
	}
	dir = strings.TrimRight(filepath.ToSlash(dir), "/")
	if dir == "" {
		return nil
	}
	name := dir[strings.LastIndex(dir, "/")+1:]
	if name == "" {
		return nil
	}
	return &name
}
