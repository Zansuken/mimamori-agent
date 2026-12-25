package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"

	"github.com/Zansuken/mimamori-agent/internal/chat"
)

// Antigravity (MIM-67, decision 0063): its hooks carry no token counts, so usage is read from the conversation's
// transcript, the hooks' `transcriptPath`. Each model step is a PLANNER_RESPONSE line with its `model` and counts; the
// input already leaves out what was read from the cache. A line has no id of its own: a reply is known by its
// conversation and step. Nothing else of a line is kept.

// agyLine lists the only fields of an Antigravity transcript line that AntigravityReplies reads.
type agyLine struct {
	Step      *int   `json:"step_index"`
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Model     string `json:"model"`
	Input     int64  `json:"input_tokens"`
	Output    int64  `json:"output_tokens"`
	CacheRead int64  `json:"cache_read_tokens"`
}

func agyReply(conversation string, raw []byte) (Reply, bool) {
	var l agyLine
	if json.Unmarshal(raw, &l) != nil || l.Type != "PLANNER_RESPONSE" || l.Step == nil || *l.Step < 0 {
		return Reply{}, false
	}
	if l.Model == "" || len(l.Model) > 100 || l.Input < 0 || l.Output < 0 || l.CacheRead < 0 {
		return Reply{}, false
	}
	if l.Input+l.Output+l.CacheRead == 0 {
		return Reply{}, false
	}
	id := conversation + ":" + strconv.Itoa(*l.Step)
	if len(id) > 128 {
		return Reply{}, false
	}
	return Reply{ID: id, At: l.CreatedAt, Model: l.Model, Input: l.Input, Output: l.Output, CacheRead: l.CacheRead}, true
}

// AntigravityReplies reads a transcript's lines and keeps one Reply per step, its last line with counts.
func AntigravityReplies(conversation string, lines [][]byte) []Reply {
	var order []string
	byID := map[string]Reply{}
	for _, raw := range lines {
		reply, ok := agyReply(conversation, raw)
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

// readAntigravity returns the new replies of an Antigravity transcript, and the note with its next offset.
func readAntigravity(note Note) ([]Reply, Note) {
	raws, next, err := chat.ReadLines(note.Path, note.Offset)
	if err != nil {
		return nil, note
	}
	note.Offset = next
	return AntigravityReplies(conversationOf(note), raws), note
}

// conversationOf names a note's conversation in its replies' ids. A thread that went back goes on in a copy whose steps
// take the same numbers again: each has a name, which says nothing of agy's own.
func conversationOf(note Note) string {
	if note.Own == "" {
		return note.Session
	}
	sum := sha256.Sum256([]byte(note.Own))
	return note.Session + "/" + hex.EncodeToString(sum[:6])
}
