package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/event"
)

// Codex CLI says its transcript's format is not a stable interface, so its chat comes from its hooks instead (MIM-32,
// decision 0054): UserPromptSubmit carries the prompt, PreToolUse the tool's name, Stop the turn's last reply. The hook
// writes those three, cut as they would leave the machine, to a log of its own beside the notes, and notes that log as
// the session's transcript: flush then reads it like any other. Nothing else of the hook's input is written.
//
// A Claude Code cloud session keeps no transcript on disk (MIM-58, decision 0056): its chat is taken the same way.
// Gemini CLI's chat too (MIM-65, decision 0061): BeforeAgent carries the prompt, BeforeTool the tool's name, AfterAgent
// the turn's final reply.
type hookInput struct {
	HookEventName        string `json:"hook_event_name"`
	TurnID               string `json:"turn_id"`
	Prompt               string `json:"prompt"`
	ToolName             string `json:"tool_name"`
	ToolUseID            string `json:"tool_use_id"`
	AgentID              string `json:"agent_id"`
	AgentType            string `json:"agent_type"`
	LastAssistantMessage string `json:"last_assistant_message"`
	PromptResponse       string `json:"prompt_response"`
	// ToolInput is read for one tool only, threadSay: the text a Claude project thread says to its person (MIM-60,
	// decision 0057). No other tool's input is read.
	ToolInput struct {
		Text string `json:"text"`
	} `json:"tool_input"`
}

// threadSay is the tool a Claude project thread answers its person with: its text is the thread's reply (MIM-60).
const threadSay = "mcp__hearthbot__post_message"

// wakeMessage finds a person's message in the event that starts a project thread's turn (MIM-60): a <message> element
// with trigger="true" and from="human". The rest of the event (system notes, ids, attributes) never leaves.
var wakeMessage = regexp.MustCompile(`(?s)<message\b([^>]*)>(.*?)</message>`)

// relayCited finds the person's own words in a message the project's coordinator relays to a thread (MIM-62): a
// <cited> element with author="user". Other cited messages, ids and attributes never leave.
var relayCited = regexp.MustCompile(`(?s)<cited\b([^>]*)>(.*?)</cited>`)

// relayNote finds the coordinator's own note in a relay (decision 0059).
var relayNote = regexp.MustCompile(`(?s)<note\b[^>]*>(.*?)</note>`)

// How a project thread's prompt arrived (decision 0059, packages/protocol ChatVia).
const (
	viaThread      = "thread"
	viaCoordinator = "coordinator"
	viaSpawn       = "spawn"
)

// threadPrompt is a turn's prompt as the person wrote it, with how a project thread got it and the coordinator's note.
type threadPrompt struct{ text, via, note string }

// promptOf is a turn's prompt: in a project thread, the person's message in a wake, else the person's words the
// coordinator relays (with its note), else nothing; outside one, the prompt as typed.
func promptOf(prompt string) threadPrompt {
	wake := strings.Contains(prompt, "<wake")
	if !wake && !strings.Contains(prompt, "<coordinator-relay") {
		return threadPrompt{text: prompt}
	}
	for _, m := range wakeMessage.FindAllStringSubmatch(prompt, -1) {
		attrs := m[1]
		if strings.Contains(attrs, `trigger="true"`) && strings.Contains(attrs, `from="human"`) {
			return threadPrompt{text: html.UnescapeString(m[2]), via: viaThread}
		}
	}
	var words, notes []string
	for _, m := range relayCited.FindAllStringSubmatch(prompt, -1) {
		if strings.Contains(" "+m[1], ` author="user"`) {
			words = append(words, strings.TrimSpace(html.UnescapeString(m[2])))
		}
	}
	if len(words) == 0 {
		return threadPrompt{}
	}
	for _, m := range relayNote.FindAllStringSubmatch(prompt, -1) {
		if note := strings.TrimSpace(html.UnescapeString(m[1])); note != "" {
			notes = append(notes, note)
		}
	}
	via := viaCoordinator
	if strings.Contains(prompt, `reason="spawn"`) {
		via = viaSpawn
	}
	return threadPrompt{text: strings.Join(words, "\n\n"), via: via, note: cut(strings.Join(notes, "\n\n"), MaxText)}
}

// maxID is the longest message id the server takes (packages/protocol, ChatMessage).
const maxID = 80

// hooksLog is a session's log, in the notes' folder, so that Forget takes it away with them.
func hooksLog(home, tool, session string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + session))
	return filepath.Join(Dir(home), hex.EncodeToString(sum[:12])+"."+tool+".jsonl")
}

// codexLog is a Codex session's log.
func codexLog(home, session string) string { return hooksLog(home, "codex", session) }

// hookMessage is what one hook gives the chat, or false. Ids are stable per turn, so a hook run twice gives
// the server a duplicate it drops.
func hookMessage(raw []byte, newID func() string, now time.Time) (Message, bool) {
	var in hookInput
	if json.Unmarshal(raw, &in) != nil {
		return Message{}, false
	}
	turn := in.TurnID
	if turn == "" {
		turn = newID()
	}
	m := Message{At: now.UTC().Format(time.RFC3339Nano)}
	if strings.TrimSpace(in.AgentID) != "" && in.HookEventName != "PreToolUse" {
		// A subagent's prompt or reply never leaves the machine (MIM-66): only its tool names do.
		return Message{}, false
	}
	switch in.HookEventName {
	case "UserPromptSubmit", "BeforeAgent":
		p := promptOf(in.Prompt)
		m.ID, m.Role, m.Text, m.Via, m.Note = turn+":prompt", RolePrompt, p.text, p.via, p.note
	case "PreToolUse", "BeforeTool":
		id := in.ToolUseID
		if id == "" {
			id = newID()
		}
		if in.ToolName == threadSay {
			m.ID, m.Role, m.Text = turn+":say:"+id, RoleReply, in.ToolInput.Text
			break
		}
		m.ID, m.Role, m.Text = turn+":tool:"+id, RoleTool, cut(in.ToolName, maxToolName)
		// Inside a subagent (MIM-66): its run and type, a built-in name or custom, never the member's own name.
		if run := strings.TrimSpace(in.AgentID); run != "" {
			m.Subagent = &event.Subagent{Run: cut(run, 80), Type: event.SubagentType(in.AgentType)}
		}
	case "Stop":
		m.ID, m.Role, m.Text = turn+":reply", RoleReply, in.LastAssistantMessage
	case "AfterAgent":
		m.ID, m.Role, m.Text = turn+":reply", RoleReply, in.PromptResponse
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

// RecordCodex adds what a Codex hook gives the chat to the session's log, and notes the log once.
func RecordCodex(home string, raw []byte, session string, newID func() string, now time.Time) {
	RecordHooks(home, raw, "codex", session, newID, now)
}

// RecordHooks adds what a hook gives the chat to the session's log, and notes the log once. Called by the hook while
// the chat is shared, for Codex, Gemini CLI and a Claude Code cloud session (Antigravity: RecordAntigravity); a local
// file append, never the network.
func RecordHooks(home string, raw []byte, tool, session string, newID func() string, now time.Time) {
	if session == "" {
		return
	}
	m, ok := hookMessage(raw, newID, now)
	if !ok {
		return
	}
	appendHookMessage(home, tool, session, m)
}

// appendHookMessage adds one message to the session's log, and notes the log once.
func appendHookMessage(home, tool, session string, m Message) {
	line, err := json.Marshal(m)
	if err != nil {
		return
	}
	log := hooksLog(home, tool, session)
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
	note := notePath(home, tool, session)
	if _, err := os.Stat(note); err == nil {
		return
	}
	_ = save(note, Note{Tool: tool, Session: session, Path: log, Hooks: true})
}

// parseCodexLines reads the log RecordHooks writes: its lines already are messages.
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
