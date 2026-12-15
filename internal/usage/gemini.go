package usage

import (
	"encoding/json"
	"os"

	"github.com/Zansuken/mimamori-agent/internal/chat"
)

// Gemini CLI (MIM-65, decision 0061): its one hook with token counts, AfterModel, runs on every streamed chunk, so usage
// is read from the session's own file instead, the hooks' `transcript_path` (`~/.gemini/tmp/<project>/chats/*.jsonl`).
// Each reply is a `gemini` message line with its `model` and `tokens`; Gemini appends the message again once its counts
// arrive, so the last line of a message id stands for it. Nothing else of a line is kept.

// geminiLine lists the only fields of a Gemini CLI session line that GeminiReplies reads.
type geminiLine struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Model     string `json:"model"`
	Tokens    *struct {
		Input    int64 `json:"input"`
		Output   int64 `json:"output"`
		Cached   int64 `json:"cached"`
		Thoughts int64 `json:"thoughts"`
		Tool     int64 `json:"tool"`
	} `json:"tokens"`
}

// geminiReply reads one line. Google counts cached tokens inside the prompt's and thoughts apart from the reply's: the
// contract's input is the prompt and tool-use tokens not read from the cache, its output the reply plus its thoughts.
func geminiReply(raw []byte) (Reply, bool) {
	var l geminiLine
	if json.Unmarshal(raw, &l) != nil || l.Type != "gemini" || l.Tokens == nil {
		return Reply{}, false
	}
	if l.ID == "" || len(l.ID) > 128 || l.Model == "" || len(l.Model) > 100 {
		return Reply{}, false
	}
	t := l.Tokens
	if t.Input < 0 || t.Output < 0 || t.Cached < 0 || t.Thoughts < 0 || t.Tool < 0 {
		return Reply{}, false
	}
	cached := min(t.Cached, t.Input)
	reply := Reply{ID: l.ID, At: l.Timestamp, Model: l.Model, Input: t.Input - cached + t.Tool,
		Output: t.Output + t.Thoughts, CacheRead: cached}
	if reply.Input+reply.Output+reply.CacheRead == 0 {
		return Reply{}, false
	}
	return reply, true
}

// GeminiReplies reads a session file's lines and keeps one Reply per message, its last line with counts.
func GeminiReplies(lines [][]byte) []Reply {
	var order []string
	byID := map[string]Reply{}
	for _, raw := range lines {
		reply, ok := geminiReply(raw)
		if !ok {
			continue
		}
		if _, seen := byID[reply.ID]; !seen {
			order = append(order, reply.ID)
		}
		byID[reply.ID] = reply
	}
	replies := make([]Reply, 0, len(order))
	for _, id := range order {
		replies = append(replies, byID[id])
	}
	return replies
}

// readGemini returns the new replies of a Gemini session file. Gemini sometimes rewrites the file whole: when it is
// shorter than the note's offset, it is read again from the top, and the server drops the replies it already has.
func readGemini(note Note) ([]Reply, Note) {
	offset := note.Offset
	if info, err := os.Stat(note.Path); err == nil && info.Size() < offset {
		offset = 0
	}
	raws, next, err := chat.ReadLines(note.Path, offset)
	if err != nil {
		return nil, note
	}
	note.Offset = next
	return GeminiReplies(raws), note
}
