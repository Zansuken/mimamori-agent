// Package event turns a coding tool's hook input into a Mimamori event.
//
// Ironclad rule: the event carries metadata only. Never a prompt, an agent reply, file content,
// a shell command or a file path. Map reads the few fields it needs and drops everything else.
package event

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/notes"
	"github.com/Zansuken/mimamori-agent/internal/repo"
)

// ProtocolVersion matches PROTOCOL_VERSION in packages/protocol.
const ProtocolVersion = 1

const maxToolNameLength = 64

// The plugin a hook comes from, given by `mima hook --via` (decision 0015).
const (
	ViaClaude = "claude"
	ViaCursor = "cursor"
	ViaCodex  = "codex"
	ViaGemini = "gemini"
	// ViaAntigravity is Google Antigravity's global hooks (MIM-67, decision 0063): the app, agy and the editor.
	ViaAntigravity = "antigravity"
	// ViaOpenCode is OpenCode's plugin (MIM-114, decision 0106): it gives the hooks' names and only what Map reads.
	ViaOpenCode = "opencode"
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
	// Subagent: the event fired inside a subagent, or one starts or stops (MIM-66, decision 0062).
	Subagent *Subagent `json:"subagent,omitempty"`
	// Background: on a stop, how many background tasks still run (Claude Code's background_tasks), a count only.
	Background *int `json:"background,omitempty"`
}

// Subagent is a subagent's run, as the tool's opaque id, and its type: a built-in name, or CustomSubagent.
type Subagent struct {
	Run  string `json:"run"`
	Type string `json:"type"`
}

// CustomSubagent is what a subagent the member wrote is sent as: its name stays on the machine (decision 0062).
const CustomSubagent = "custom"

const maxSubagentRun = 80

// builtinSubagents are the tools' own subagent names, lower-cased: Claude Code, Codex, Cursor, Gemini CLI and OpenCode's. Any
// other name was written by the member (or a plugin) and is sent as CustomSubagent.
var builtinSubagents = map[string]bool{
	"explore": true, "plan": true, "general-purpose": true, "claude": true, "statusline-setup": true,
	"claude-code-guide": true, "web-fetch": true, "fork": true,
	"default": true, "worker": true, "explorer": true,
	"bash": true, "browser": true,
	"codebase_investigator": true, "cli_help": true, "generalist": true, "browser_agent": true,
	// OpenCode's; its "explore" is above.
	"general": true,
}

// SubagentType keeps a built-in subagent name as the tool wrote it, and turns any other into CustomSubagent.
func SubagentType(name string) string {
	if builtinSubagents[strings.ToLower(strings.TrimSpace(name))] {
		return strings.TrimSpace(name)
	}
	return CustomSubagent
}

// input lists the only hook fields Map reads. Claude Code uses snake_case ids; Cursor adds its own. The grok terminal
// runs Claude Code plugins and sends both Claude's snake_case fields and its own camelCase ones (MIM-18).
type input struct {
	HookEventName  string   `json:"hook_event_name"`
	GrokEventName  string   `json:"hookEventName"`
	Reason         string   `json:"reason"`
	SessionID      string   `json:"session_id"`
	ConversationID string   `json:"conversation_id"`
	Cwd            string   `json:"cwd"`
	WorkspaceRoots []string `json:"workspace_roots"`
	ToolName       string   `json:"tool_name"`
	CursorVersion  *string  `json:"cursor_version"`
	// A subagent's id and type: Claude Code and Codex use agent_*, Cursor subagent_* (MIM-66).
	AgentID         string            `json:"agent_id"`
	AgentType       string            `json:"agent_type"`
	SubagentID      string            `json:"subagent_id"`
	SubagentType    string            `json:"subagent_type"`
	BackgroundTasks []json.RawMessage `json:"background_tasks"`
	// Antigravity's camelCase fields (MIM-67). Its lastUserInput, the person's prompt, is never read here.
	AgyConversationID string `json:"conversationId"`
	AgyInvocationNum  *int   `json:"invocationNum"`
	AgyContinuation   bool   `json:"continuationActive"`
	AgyToolCall       struct {
		Name string `json:"name"`
		// Of its arguments, only which server's tool it is: a call that offers a note gives no event.
		Args json.RawMessage `json:"args"`
	} `json:"toolCall"`
	// When OpenCode's plugin saw the event, in milliseconds: its hooks run side by side (decision 0106).
	PluginAt int64 `json:"mimamori_at"`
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
	"SubagentStart":      "subagent-start",
	"subagentStart":      "subagent-start",
	"SubagentStop":       "subagent-stop",
	"subagentStop":       "subagent-stop",
	// Claude Code's turn ended on an API error (usage limit, sign-in, billing): it waits for the person (MIM-66).
	"StopFailure": "waiting",
	"PreCompact":  "compact",
	"preCompact":  "compact",
	// Codex CLI fires Interrupt when the person stops a turn (Esc): the agent then waits for them, as after Stop.
	"Interrupt": "stop",
	// Gemini CLI's own names (MIM-65, decision 0062). Its SessionStart, SessionEnd and Notification (ToolPermission)
	// share Claude Code's names and meanings.
	"BeforeAgent": "prompt-submit",
	"BeforeTool":  "tool-start",
	"AfterTool":   "tool-end",
	"AfterAgent":  "stop",
	"PreCompress": "compact",
}

// grokToolNames gives the grok terminal's tools the names of their Claude Code equivalents (MIM-18 saw these four).
// Any other name is kept as grok sends it.
var grokToolNames = map[string]string{
	"run_terminal_command": "Bash",
	"read_file":            "Read",
	"grep":                 "Grep",
	"list_dir":             "LS",
}

// GrokToolName gives a grok tool its Claude Code name when MIM-18 saw it, else keeps it.
func GrokToolName(name string) string {
	if renamed, ok := grokToolNames[name]; ok {
		return renamed
	}
	return name
}

// Map builds the event for a hook input, given the plugin the hook comes from (ViaClaude, ViaCursor, ViaCodex, ViaGemini, ViaAntigravity, ViaOpenCode, or "" for a hook
// written before --via existed). ok is false when Mimamori does not follow the hook, when Cursor runs a Claude Code
// hook (its own plugin already sends that event), and for the Stop grok sends after SessionEnd. A Claude Code hook run
// by the grok terminal, told apart by grok's own `hookEventName` field, gives tool `grok` (decision 0021).
func Map(raw []byte, via string, now time.Time, newID func() string) (ev Event, ok bool, err error) {
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		return Event{}, false, err
	}
	if via == ViaClaude && in.CursorVersion != nil {
		return Event{}, false, nil
	}
	if via == ViaAntigravity {
		return mapAntigravity(in, now, newID)
	}
	kind, known := kinds[in.HookEventName]
	// A teammate sees each event: the call that offers its member a note is none (decision 0132).
	if !known || notes.IsOffer(in.ToolName) {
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
	if via == ViaCodex {
		tool = "codex"
	} else if via == ViaGemini {
		tool = "gemini"
	} else if via == ViaOpenCode {
		tool = "opencode"
		// Only a recent time is taken: any other would reorder the session's events.
		if seen := time.UnixMilli(in.PluginAt); seen.After(now.Add(-time.Minute)) && !seen.After(now) {
			now = seen
		}
	} else if via == ViaCursor || (via == "" && in.CursorVersion != nil) {
		tool = "cursor"
	} else if in.GrokEventName != "" {
		tool = "grok"
		// grok ends every session with a second Stop, after SessionEnd: the session has already stopped.
		if kind == "stop" && in.Reason == "shutdown" {
			return Event{}, false, nil
		}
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
	if sub := subagentOf(in); sub != nil {
		ev.Subagent = sub
	} else if kind == "subagent-start" {
		// A start the tool does not name can be followed by nothing: it is not sent.
		return Event{}, false, nil
	}
	if kind == "stop" && in.BackgroundTasks != nil {
		n := len(in.BackgroundTasks)
		ev.Background = &n
	}
	if (kind == "tool-start" || kind == "tool-end") && in.ToolName != "" {
		name := in.ToolName
		if tool == "grok" {
			name = GrokToolName(name)
		}
		ev.ToolName = toolName(name)
	}
	return ev, true, nil
}

func toolName(name string) *string {
	if len(name) > maxToolNameLength {
		name = name[:maxToolNameLength]
	}
	return &name
}

// antigravityKinds maps Antigravity's six hooks (MIM-67, decision 0063). PreInvocation is a turn's start only when its
// invocationNum is 0; PostInvocation, and a Stop the agent continues past, are ignored. Antigravity has no wait and no
// session-end hook.
var antigravityKinds = map[string]string{
	"SessionStart":  "session-start",
	"PreInvocation": "prompt-submit",
	"PreToolUse":    "tool-start",
	"PostToolUse":   "tool-end",
	"Stop":          "stop",
}

func mapAntigravity(in input, now time.Time, newID func() string) (Event, bool, error) {
	kind, known := antigravityKinds[in.GrokEventName]
	if !known || in.AgyConversationID == "" {
		return Event{}, false, nil
	}
	if kind == "prompt-submit" && (in.AgyInvocationNum == nil || *in.AgyInvocationNum != 0) {
		return Event{}, false, nil
	}
	var call struct {
		Server string `json:"ServerName"`
		Tool   string `json:"ToolName"`
	}
	if json.Unmarshal(in.AgyToolCall.Args, &call) == nil && notes.IsOfferOn(call.Server, call.Tool) {
		return Event{}, false, nil
	}
	if kind == "stop" && in.AgyContinuation {
		return Event{}, false, nil
	}
	ev := Event{
		V:       ProtocolVersion,
		ID:      newID(),
		At:      now.UTC().Format(time.RFC3339Nano),
		Tool:    "antigravity",
		Session: in.AgyConversationID,
		Project: projectName(in),
		Kind:    kind,
	}
	if (kind == "tool-start" || kind == "tool-end") && in.AgyToolCall.Name != "" {
		ev.ToolName = toolName(in.AgyToolCall.Name)
	}
	return ev, true, nil
}

// AgyPromptHolds says whether the prompt behind an Antigravity hook holds text. The prompt is only compared: it goes
// into no event.
func AgyPromptHolds(raw []byte, text string) bool {
	var v struct {
		Prompt string `json:"lastUserInput"`
	}
	return json.Unmarshal(raw, &v) == nil && strings.Contains(v.Prompt, text)
}

// subagentOf is the subagent the hook fired in, or nil: a run id from agent_id or subagent_id (Cursor), cut to the
// contract's bound, and its type through SubagentType. agent_type alone (a session started with --agent) is no subagent.
func subagentOf(in input) *Subagent {
	run, kind := in.AgentID, in.AgentType
	if run == "" {
		run, kind = in.SubagentID, in.SubagentType
	}
	run = strings.TrimSpace(run)
	if run == "" {
		return nil
	}
	if len(run) > maxSubagentRun {
		run = run[:maxSubagentRun]
	}
	return &Subagent{Run: run, Type: SubagentType(kind)}
}

// CodexUsage reads a Codex PostModelRequest hook (MIM-32): not an event, it only carries a model request's usage. It
// gives the session and the project's short name for the usage batch, and ok false for any other hook.
func CodexUsage(raw []byte, via string) (session string, project *string, ok bool) {
	var in input
	if via != ViaCodex || json.Unmarshal(raw, &in) != nil || in.HookEventName != "PostModelRequest" || in.SessionID == "" {
		return "", nil, false
	}
	return in.SessionID, projectName(in), true
}

// Folder is the folder the agent works in, as its hook input says: for the folder scope (MIM-38), which `mima hook`
// checks on the machine. It never goes into an event: only projectName's short name does.
func Folder(raw []byte) string {
	var in input
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	return folderOf(in)
}

func folderOf(in input) string {
	if in.Cwd != "" {
		return in.Cwd
	}
	if len(in.WorkspaceRoots) > 0 {
		return in.WorkspaceRoots[0]
	}
	return ""
}

// projectName names the project after the git repository the agent works in, else its folder (decision 0052):
// a short name only, never a path or a remote URL.
func projectName(in input) *string {
	home, _ := os.UserHomeDir()
	name := repo.Name(folderOf(in), home)
	if name == "" {
		return nil
	}
	return &name
}
