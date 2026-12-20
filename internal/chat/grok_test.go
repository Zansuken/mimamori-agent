package chat

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func grokUpdate(event, prompt, kind, inner string) string {
	return fmt.Sprintf(`{"timestamp":1796733286,"timestamp_us":1796733286996605,"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":%q%s},"_meta":{"eventId":%q,"promptId":%q}}}`, kind, inner, event, prompt)
}

func text(s string) string { return fmt.Sprintf(`,"content":{"type":"text","text":%q}`, s) }

func grokLines(raw ...string) []line {
	var lines []line
	var offset int64
	for _, r := range raw {
		lines = append(lines, line{Offset: offset, Raw: []byte(r)})
		offset += int64(len(r)) + 1
	}
	return lines
}

func TestParseGrokKeepsPromptsRepliesAndToolNamesOnly(t *testing.T) {
	lines := grokLines(
		`{"timestamp_us":1,"method":"_x.ai/session/update","params":{"update":{"sessionUpdate":"hook_execution","event_name":"SECRET"},"_meta":{"eventId":"h1","promptId":"p1"}}}`,
		grokUpdate("e1", "", "user_message_chunk", text("Fix the login")),
		grokUpdate("e2", "p1", "agent_thought_chunk", text("SECRET thinking")),
		grokUpdate("e3", "p1", "agent_message_chunk", text("I'll run ")),
		grokUpdate("e4", "p1", "agent_thought_chunk", text("SECRET more thinking")),
		grokUpdate("e5", "p1", "agent_message_chunk", text("the tests.")),
		grokUpdate("e6", "p1", "tool_call", `,"toolCallId":"c1","title":"SECRET","rawInput":{"command":"SECRET rm -rf"},"_meta":{"x.ai/tool":{"name":"run_terminal_command","kind":"execute"}}`),
		grokUpdate("e7", "p1", "tool_call_update", `,"toolCallId":"c1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"SECRET output"}}],"rawOutput":{"output_for_prompt":"SECRET"}`),
		grokUpdate("e8", "p1", "agent_message_chunk", text("All green.")),
		`{"timestamp_us":2,"method":"_x.ai/session/update","params":{"update":{"sessionUpdate":"turn_completed","prompt_id":"p1"},"_meta":{"eventId":"t1"}}}`,
		`SECRET not JSON`,
	)
	got, upTo := parseGrokLines(lines, 999)
	want := []struct{ id, role, text string }{
		{"ge1", RolePrompt, "Fix the login"},
		{"ge3", RoleReply, "I'll run the tests."},
		{"ge6", RoleTool, "Bash"},
		{"ge8", RoleReply, "All green."},
	}
	if len(got) != len(want) || upTo != 999 {
		t.Fatalf("got %+v, upTo %d", got, upTo)
	}
	for i, w := range want {
		if got[i].ID != w.id || got[i].Role != w.role || got[i].Text != w.text {
			t.Errorf("message %d: %+v, want %+v", i, got[i], w)
		}
		if got[i].At != "2026-12-08T12:34:46.996605Z" {
			t.Errorf("message %d at %q", i, got[i].At)
		}
		if strings.Contains(got[i].Text, "SECRET") {
			t.Errorf("content leaked: %q", got[i].Text)
		}
	}
}

func TestAGrokReplyStillBeingWrittenWaitsForTheNextRead(t *testing.T) {
	lines := grokLines(
		grokUpdate("e1", "", "user_message_chunk", text("Hi")),
		grokUpdate("e2", "p1", "agent_message_chunk", text("Hel")),
		grokUpdate("e3", "p1", "agent_thought_chunk", text("SECRET")),
	)
	got, upTo := parseGrokLines(lines, 999)
	if len(got) != 1 || got[0].Role != RolePrompt || upTo != lines[1].Offset {
		t.Errorf("got %+v, upTo %d", got, upTo)
	}
}

func TestSourceReadsGroksUpdateStream(t *testing.T) {
	if got := source(Note{Tool: "grok", Path: "/h/.grok/sessions/x/s/chat_history.jsonl"}); got != filepath.FromSlash("/h/.grok/sessions/x/s/updates.jsonl") {
		t.Errorf("got %s", got)
	}
	if got := source(Note{Tool: "grok", Path: "/h/s/updates.jsonl"}); got != "/h/s/updates.jsonl" {
		t.Errorf("got %s", got)
	}
}
