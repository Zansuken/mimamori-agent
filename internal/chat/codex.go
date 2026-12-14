package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Codex CLI says its transcript's format is not a stable interface, so its chat comes from its hooks instead (MIM-32,
// decision 0054): UserPromptSubmit carries the prompt, PreToolUse the tool's name, Stop the turn's last reply. The hook
// writes those three, cut as they would leave the machine, to a log of its own beside the notes, and notes that log as
// the session's transcript: flush then reads it like any other. Nothing else of the hook's input is written.
type codexInput struct {
	HookEventName        string `json:"hook_event_name"`
	TurnID               string `json:"turn_id"`
	Prompt               string `json:"prompt"`
	ToolName             string `json:"tool_name"`
	ToolUseID            string `json:"tool_use_id"`
	LastAssistantMessage string `json:"last_assistant_message"`
}

// maxID is the longest message id the server takes (packages/protocol, ChatMessage).
const maxID = 80

// codexLog is the session's log, in the notes' folder, so that Forget takes it away with them.
func codexLog(home, session string) string {
	sum := sha256.Sum256([]byte("codex\x00" + session))
	return filepath.Join(Dir(home), hex.EncodeToString(sum[:12])+".codex.jsonl")
}

// codexMessage is what one Codex hook gives the chat, or false. Ids are stable per turn, so a hook run twice gives
// the server a duplicate it drops.
func codexMessage(raw []byte, newID func() string, now time.Time) (Message, bool) {
	var in codexInput
	if json.Unmarshal(raw, &in) != nil {
		return Message{}, false
	}
	turn := in.TurnID
	if turn == "" {
		turn = newID()
	}
	m := Message{At: now.UTC().Format(time.RFC3339Nano)}
	switch in.HookEventName {
	case "UserPromptSubmit":
		m.ID, m.Role, m.Text = turn+":prompt", RolePrompt, in.Prompt
	case "PreToolUse":
		id := in.ToolUseID
		if id == "" {
			id = newID()
		}
		m.ID, m.Role, m.Text = turn+":tool:"+id, RoleTool, cut(in.ToolName, maxToolName)
	case "Stop":
		m.ID, m.Role, m.Text = turn+":reply", RoleReply, in.LastAssistantMessage
	default:
		return Message{}, false
	}
	m.Text = cut(strings.TrimSpace(m.Text), MaxText)
	if m.Text == "" {
		return Message{}, false
	}
	if len(m.ID) > maxID {
		sum := sha256.Sum256([]byte(m.ID))
		m.ID = hex.EncodeToString(sum[:16])
	}
	return m, true
}

// RecordCodex adds what a Codex hook gives the chat to the session's log, and notes the log once. Called by the hook
// while the chat is shared; a local file append, never the network.
func RecordCodex(home string, raw []byte, session string, newID func() string, now time.Time) {
	if session == "" {
		return
	}
	m, ok := codexMessage(raw, newID, now)
	if !ok {
		return
	}
	line, err := json.Marshal(m)
	if err != nil {
		return
	}
	log := codexLog(home, session)
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		return
	}
	file, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, err = file.Write(append(line, '\n'))
	_ = file.Close()
	if err != nil {
		return
	}
	note := notePath(home, "codex", session)
	if _, err := os.Stat(note); err == nil {
		return
	}
	_ = save(note, Note{Tool: "codex", Session: session, Path: log})
}

// parseCodexLines reads the log RecordCodex writes: its lines already are messages.
func parseCodexLines(lines []line) []Message {
	var found []Message
	for _, l := range lines {
		var m Message
		if json.Unmarshal(l.Raw, &m) != nil || m.ID == "" || m.Text == "" {
			continue
		}
		switch m.Role {
		case RolePrompt, RoleReply, RoleTool:
			found = append(found, m)
		}
	}
	return found
}
