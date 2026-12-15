package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Antigravity (MIM-67, decision 0063, his choice): its transcript wraps the prompt in Antigravity's own context, but
// every hook carries the prompt as typed (`lastUserInput`). So the prompt, taken at the start of a turn
// (PreInvocation with invocationNum 0), and each tool's name (PreToolUse) go to the session's own log, like Codex's;
// the replies are read by flush from the transcript's PLANNER_RESPONSE text, noted beside the log.
type agyHookInput struct {
	HookEventName   string `json:"hookEventName"`
	ConversationID  string `json:"conversationId"`
	TranscriptPath  string `json:"transcriptPath"`
	LastUserInput   string `json:"lastUserInput"`
	InvocationNum   *int   `json:"invocationNum"`
	InitialNumSteps int    `json:"initialNumSteps"`
	ToolCall        struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"toolCall"`
}

// RecordAntigravity adds what an Antigravity hook gives the chat to the session's log. The first hook notes the log and
// the transcript, read for its replies. Called by the hook while the chat is shared; local files only, never the
// network.
func RecordAntigravity(home string, raw []byte, session string, newID func() string, now time.Time) {
	var in agyHookInput
	if session == "" || json.Unmarshal(raw, &in) != nil {
		return
	}
	log := hooksLog(home, "antigravity", session)
	note := notePath(home, "antigravity", session)
	if _, err := os.Stat(note); err != nil && filepath.IsAbs(in.TranscriptPath) && filepath.Ext(in.TranscriptPath) == ".jsonl" {
		if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
			return
		}
		if file, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			_ = file.Close()
		}
		_ = save(note, Note{Tool: "antigravity", Session: session, Path: log, Hooks: true, Replies: in.TranscriptPath})
	}
	m := Message{At: now.UTC().Format(time.RFC3339Nano)}
	switch {
	case in.HookEventName == "PreInvocation" && in.InvocationNum != nil && *in.InvocationNum == 0:
		m.ID, m.Role, m.Text = session+":prompt:"+strconv.Itoa(in.InitialNumSteps), RolePrompt, in.LastUserInput
	case in.HookEventName == "PreToolUse":
		id := in.ToolCall.ID
		if id == "" {
			id = newID()
		}
		m.ID, m.Role, m.Text = session+":tool:"+id, RoleTool, cut(in.ToolCall.Name, maxToolName)
	default:
		return
	}
	if m.Text = cut(strings.TrimSpace(m.Text), MaxText); m.Text == "" {
		return
	}
	appendHookMessage(home, "antigravity", session, shortID(m))
}

// agyTranscriptLine lists the only fields of a transcript line that parseAntigravityLines reads.
type agyTranscriptLine struct {
	Step      *int   `json:"step_index"`
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
}

// parseAntigravityLines keeps the text of the model's PLANNER_RESPONSE steps: the replies. The prompt (wrapped), tool
// calls and results give nothing.
func parseAntigravityLines(lines []line) []Message {
	var found []Message
	for _, l := range lines {
		var t agyTranscriptLine
		if json.Unmarshal(l.Raw, &t) != nil || t.Type != "PLANNER_RESPONSE" || t.Step == nil {
			continue
		}
		text := cut(strings.TrimSpace(t.Content), MaxText)
		if text == "" {
			continue
		}
		found = append(found, Message{ID: "reply:" + strconv.Itoa(*t.Step), At: t.CreatedAt, Role: RoleReply, Text: text})
	}
	return found
}

// shortID keeps a message id within what the server takes.
func shortID(m Message) Message {
	if len(m.ID) > maxID {
		sum := sha256.Sum256([]byte(m.ID))
		m.ID = hex.EncodeToString(sum[:16])
	}
	return m
}

// withAntigravityReplies adds the replies new in the note's transcript to what its log gave, ordered by time, so the
// server stores a turn's prompt, tools and replies in the order they happened. It gives the transcript's next offset.
func withAntigravityReplies(messages []Message, note Note) ([]Message, int64) {
	lines, next, err := readLines(note.Replies, note.RepliesOffset)
	if err != nil {
		return messages, note.RepliesOffset
	}
	for _, m := range parseAntigravityLines(lines) {
		m.ID = note.Session + ":" + m.ID
		messages = append(messages, shortID(m))
	}
	rank := map[string]int{RolePrompt: 0, RoleReply: 1, RoleTool: 2}
	sort.SliceStable(messages, func(i, j int) bool {
		a, errA := time.Parse(time.RFC3339Nano, messages[i].At)
		b, errB := time.Parse(time.RFC3339Nano, messages[j].At)
		if errA != nil || errB != nil {
			return false
		}
		// The transcript dates to the second: within one, a prompt comes first and a tool after its reply.
		a, b = a.Truncate(time.Second), b.Truncate(time.Second)
		if !a.Equal(b) {
			return a.Before(b)
		}
		return rank[messages[i].Role] < rank[messages[j].Role]
	})
	return messages, next
}
