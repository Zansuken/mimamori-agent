package chat

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestCodexChatIsReadBackFromItsOwnLog(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	id := func() string { return "x" }
	long := strings.Repeat("é", MaxText)
	for _, raw := range []string{
		`{"hook_event_name":"UserPromptSubmit","turn_id":"t1","prompt":"  Add a test  "}`,
		`{"hook_event_name":"PreToolUse","turn_id":"t1","tool_name":"apply_patch","tool_use_id":"call_1","tool_input":{"input":"SECRET"}}`,
		`{"hook_event_name":"PostToolUse","turn_id":"t1","tool_name":"apply_patch","tool_response":"SECRET"}`,
		`{"hook_event_name":"Stop","turn_id":"t1","last_assistant_message":"` + long + `"}`,
		`{"hook_event_name":"Stop","turn_id":"t2","last_assistant_message":null}`,
	} {
		RecordCodex(home, []byte(raw), "s1", id, now)
	}
	log := codexLog(home, "s1")
	messages, _, err := read("codex", log, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("messages %+v", messages)
	}
	if messages[0].ID != "t1:prompt" || messages[0].Text != "Add a test" || messages[1].Text != "apply_patch" ||
		messages[1].ID != "t1:tool:call_1" || messages[2].Role != RoleReply || len(messages[2].Text) > MaxText {
		t.Errorf("messages %+v", messages[:2])
	}
	note, err := load(notePath(home, "codex", "s1"))
	if err != nil || note.Path != log || note.Tool != "codex" {
		t.Errorf("note %+v %v", note, err)
	}
	Untrack(home, "codex", "s1")
	if _, err := os.Stat(log); err == nil {
		t.Error("the log stayed after Untrack")
	}
}
