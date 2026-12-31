package chat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// A driven turn may have its member's notes in front of its message (decision 0132): whoever reads the agent's file later
// finds the message alone, and no call of the tool that offers a note.
func TestATranscriptIsReadWithoutTheNotes(t *testing.T) {
	block := notes.Block([]string{"An invented note."})
	line := func(kind string, content any) []byte {
		raw, _ := json.Marshal(map[string]any{"type": kind, "uuid": "u1", "timestamp": "2026-12-31T10:00:00Z", "message": map[string]any{"content": content}})
		return raw
	}
	prompt := block + "\n\nFix the test."
	for name, raw := range map[string][]byte{
		"text":   line("user", prompt),
		"blocks": line("user", []any{map[string]string{"type": "text", "text": prompt}}),
	} {
		if found := Parse(raw); len(found) != 1 || found[0].Text != "Fix the test." {
			t.Errorf("%s: the message isn't found alone", name)
		}
	}
	if found := Parse(line("user", block)); len(found) != 0 {
		t.Error("the block alone is taken for a message")
	}
	calls := []any{map[string]string{"type": "tool_use", "name": "mcp__mimamori_13a25f85__offer_note"}, map[string]string{"type": "tool_use", "name": "Read"}}
	if found := Parse(line("assistant", calls)); len(found) != 1 || found[0].Text != "Read" {
		t.Error("the call that offers a note is read, or another is lost")
	}
	raw, _ := json.Marshal(map[string]any{"timestamp_us": 1, "method": "session/update", "params": map[string]any{
		"_meta": map[string]string{"eventId": "e1", "promptId": "p1"}, "update": map[string]any{"sessionUpdate": "user_message_chunk",
			"content": map[string]string{"text": prompt}}}})
	found, _ := parseGrokLines([]fileLine{{Raw: raw}}, 1)
	if len(found) != 1 || strings.Contains(found[0].Text, "invented") || found[0].Text != "Fix the test." {
		t.Error("grok: the message isn't found alone")
	}
}

// fileLine is a line of a file, whose name the test above uses.
type fileLine = line
