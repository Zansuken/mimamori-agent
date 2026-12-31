package chat

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// grokLine lists the only fields of a grok terminal `updates.jsonl` line that parseGrokLines reads (MIM-23). The file
// is grok's ACP update stream; its `transcript_path` points to it.
type grokLine struct {
	TimestampUS int64  `json:"timestamp_us"`
	Method      string `json:"method"`
	Params      struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Meta struct {
				Tool struct {
					Name string `json:"name"`
				} `json:"x.ai/tool"`
			} `json:"_meta"`
		} `json:"update"`
		Meta struct {
			EventID  string `json:"eventId"`
			PromptID string `json:"promptId"`
		} `json:"_meta"`
	} `json:"params"`
}

// source is the file flush reads for a note. grok names its update stream; an older grok naming its chat history is
// read from the stream beside it.
func source(note Note) string {
	if note.Tool == "grok" && filepath.Base(note.Path) == "chat_history.jsonl" {
		return filepath.Join(filepath.Dir(note.Path), "updates.jsonl")
	}
	return note.Path
}

// parseGrokLines keeps the person's prompts, the agent's reply text and the names of the tools it calls. Thinking,
// tool updates (input, output), hooks and mode changes give nothing. Consecutive reply pieces of one prompt are joined;
// a reply still being written, the last thing in the file, waits for the next read: upTo is where that read starts.
func parseGrokLines(lines []line, next int64) (found []Message, upTo int64) {
	var reply *Message
	var replyStart int64
	var replyPrompt string
	flush := func() {
		if reply != nil {
			reply.Text = cut(strings.TrimSpace(reply.Text), MaxText)
			if reply.Text != "" {
				found = append(found, *reply)
			}
			reply = nil
		}
	}
	for _, l := range lines {
		var g grokLine
		if json.Unmarshal(l.Raw, &g) != nil {
			continue
		}
		update := g.Params.Update
		at := ""
		if g.TimestampUS > 0 {
			at = time.UnixMicro(g.TimestampUS).UTC().Format(time.RFC3339Nano)
		}
		id := g.Params.Meta.EventID
		if g.Method != "session/update" || id == "" {
			// Hooks and the turn's end: a reply before them is complete.
			if update.SessionUpdate == "turn_completed" {
				flush()
			}
			continue
		}
		switch update.SessionUpdate {
		case "agent_message_chunk":
			if reply != nil && replyPrompt == g.Params.Meta.PromptID {
				reply.Text += update.Content.Text
				continue
			}
			flush()
			reply = &Message{ID: "g" + id, At: at, Role: RoleReply, Text: update.Content.Text}
			replyStart = l.Offset
			replyPrompt = g.Params.Meta.PromptID
		case "user_message_chunk":
			flush()
			if text := strings.TrimSpace(notes.Strip(update.Content.Text)); text != "" {
				found = append(found, Message{ID: "g" + id, At: at, Role: RolePrompt, Text: cut(text, MaxText)})
			}
		case "tool_call":
			flush()
			if name := event.GrokToolName(update.Meta.Tool.Name); name != "" {
				found = append(found, Message{ID: "g" + id, At: at, Role: RoleTool, Text: cut(name, maxToolName)})
			}
		case "agent_thought_chunk", "tool_call_update", "current_mode_update":
			// Never sent. They do not end a reply: grok may write thinking between two pieces of it.
		default:
			flush()
		}
	}
	if reply != nil {
		// The last line is a reply piece: more may come. It is read again, whole, next time.
		return found, replyStart
	}
	return found, next
}
