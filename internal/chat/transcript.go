package chat

import (
	"encoding/json"

	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/notes"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxText is the most bytes of a message's text that leave the machine (packages/protocol, MAX_CHAT_TEXT).
const MaxText = 8192

const maxToolName = 64

// The roles of packages/protocol's ChatRole.
const (
	RolePrompt = "prompt"
	RoleReply  = "reply"
	RoleTool   = "tool"
)

// Message is what the server keeps of a transcript line: a prompt, a text reply, or a tool's name.
type Message struct {
	ID   string `json:"id"`
	At   string `json:"at"`
	Role string `json:"role"`
	Text string `json:"text"`
	// Via and Note go on a Claude project thread's prompt only (decision 0059): how it arrived, and the coordinator's
	// own note when relayed.
	Via  string `json:"via,omitempty"`
	Note string `json:"note,omitempty"`
	// Subagent: a tool call made inside a subagent (MIM-66, decision 0062). The panel folds its run into one line.
	Subagent *event.Subagent `json:"subagent,omitempty"`
}

// claudeLine lists the only fields of a Claude Code transcript line that Parse reads.
type claudeLine struct {
	Type             string `json:"type"`
	UUID             string `json:"uuid"`
	Timestamp        string `json:"timestamp"`
	IsSidechain      bool   `json:"isSidechain"`
	IsMeta           bool   `json:"isMeta"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	Message          struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

// tagged is a user line Claude Code writes itself: a slash command, a `!` shell command or its output, a reminder.
var tagged = regexp.MustCompile(`^\s*<[a-z][a-z-]*>`)

// Parse reads one line of a Claude Code transcript (JSON Lines) and keeps what decision 0027 lets leave the machine:
// the person's prompts, the agent's text replies and the names of the tools it calls. A tool's input or result,
// thinking, a subagent's line and any line Claude Code adds for itself give nothing.
func Parse(raw []byte) []Message { return ParseUpTo(raw, MaxText) }

// ParseUpTo is Parse with each text cut at max bytes: a driven thread keeps more than a shared chat does.
func ParseUpTo(raw []byte, max int) []Message {
	var l claudeLine
	if json.Unmarshal(raw, &l) != nil || l.UUID == "" || l.IsSidechain || l.IsMeta || l.IsCompactSummary {
		return nil
	}
	var found []Message
	add := func(role, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		id := l.UUID
		if len(found) > 0 {
			id += ":" + strconv.Itoa(len(found))
		}
		found = append(found, Message{ID: id, At: l.Timestamp, Role: role, Text: cut(text, max)})
	}
	switch l.Type {
	case "user":
		var text string
		if json.Unmarshal(l.Message.Content, &text) == nil {
			// A driven turn's prompt may have its member's notes in front (decision 0132).
			text = notes.Strip(text)
			if !tagged.MatchString(text) {
				add(RolePrompt, text)
			}
			return found
		}
		var blocks []block
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return nil
		}
		var parts []string
		for _, b := range blocks {
			b.Text = notes.Strip(b.Text)
			if b.Type == "text" && !tagged.MatchString(b.Text) {
				parts = append(parts, b.Text)
			}
		}
		add(RolePrompt, strings.Join(parts, "\n\n"))
	case "assistant":
		var blocks []block
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return nil
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				add(RoleReply, b.Text)
			case "tool_use":
				if notes.IsOffer(b.Name) {
					continue
				}
				add(RoleTool, cut(b.Name, maxToolName))
			}
		}
	}
	return found
}

// ParseSubagent reads one line of a Claude Code subagent's transcript (`<session>/subagents/agent-<id>.jsonl`) and
// keeps only the names of the tools it called, marked with its run (MIM-66). Its prompt and replies stay on the machine.
func ParseSubagent(raw []byte, sub event.Subagent) []Message {
	var l claudeLine
	if json.Unmarshal(raw, &l) != nil || l.UUID == "" || l.Type != "assistant" {
		return nil
	}
	var blocks []block
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil
	}
	var found []Message
	for _, b := range blocks {
		name := strings.TrimSpace(b.Name)
		if b.Type != "tool_use" || name == "" {
			continue
		}
		id := l.UUID
		if len(found) > 0 {
			id += ":" + strconv.Itoa(len(found))
		}
		run := sub
		found = append(found, Message{ID: id, At: l.Timestamp, Role: RoleTool, Text: cut(name, maxToolName), Subagent: &run})
	}
	return found
}

// cut keeps at most max bytes of s, on a character boundary.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
