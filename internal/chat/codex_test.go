package chat

import (
	"encoding/json"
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

// A Claude Code cloud session's log (MIM-58) is read like Codex's and posted as claude-code; it goes with its note.
func TestAClaudeCloudLogIsSentAsClaudeCodeAndGoesWithItsNote(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	n := 0
	id := func() string { n++; return "id" + string(rune('0'+n)) }
	RecordHooks(home, []byte(`{"hook_event_name":"UserPromptSubmit","prompt":"Go"}`), "claude-code", "c1", id, now)
	RecordHooks(home, []byte(`{"hook_event_name":"Stop","last_assistant_message":"Done"}`), "claude-code", "c1", id, now)
	note, err := load(notePath(home, "claude-code", "c1"))
	if err != nil || !note.Hooks || note.Tool != "claude-code" || note.Path != hooksLog(home, "claude-code", "c1") {
		t.Fatalf("note %+v %v", note, err)
	}
	format := note.Tool
	if ownLog(note) {
		format = "codex"
	}
	messages, _, err := read(format, note.Path, 0)
	if err != nil || len(messages) != 2 || messages[0].Text != "Go" || messages[1].Role != RoleReply {
		t.Fatalf("messages %+v %v", messages, err)
	}
	Untrack(home, "claude-code", "c1")
	if _, err := os.Stat(note.Path); err == nil {
		t.Error("the log stayed after Untrack")
	}
}

// A Claude project thread (MIM-60): its person's message comes from the wake, its reply from the text it posts; the
// wake's other content and other tools' inputs never reach the log.
func TestAProjectThreadsMessagesAreItsPromptAndReply(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	n := 0
	id := func() string { n++; return "id" + string(rune('0'+n)) }
	wake, _ := json.Marshal(map[string]string{
		"hook_event_name": "UserPromptSubmit",
		"prompt": `<wake reason="mention"><project id="chan_SECRET"><thread ts="cmsg_1">` +
			`<message trigger="true" from="human" trust="principal" author="S" id="cmsg_2">why isn&#39;t it there?</message>` +
			`</thread></project><system-note>SECRET note</system-note></wake>`,
	})
	relay, _ := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "prompt": `<wake reason="spawn"><system-note>SECRET</system-note></wake>`})
	for _, raw := range []string{
		string(wake),
		string(relay),
		`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_use_id":"t1","tool_input":{"command":"SECRET","text":"SECRET"}}`,
		`{"hook_event_name":"PreToolUse","tool_name":"mcp__hearthbot__post_message","tool_use_id":"t2","tool_input":{"text":"Found it.","attached_outputs":["SECRET"]}}`,
		`{"hook_event_name":"Stop","last_assistant_message":""}`,
	} {
		RecordHooks(home, []byte(raw), "claude-code", "c1", id, now)
	}
	raw, _ := os.ReadFile(hooksLog(home, "claude-code", "c1"))
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("hidden content reached the log: %s", raw)
	}
	messages, _, err := read("codex", hooksLog(home, "claude-code", "c1"), 0)
	if err != nil || len(messages) != 3 {
		t.Fatalf("messages %+v %v", messages, err)
	}
	if messages[0].Role != RolePrompt || messages[0].Text != "why isn't it there?" ||
		messages[1].Role != RoleTool || messages[1].Text != "Bash" ||
		messages[2].Role != RoleReply || messages[2].Text != "Found it." {
		t.Errorf("messages %+v", messages)
	}
}

func TestAThreadsRelayedTurnKeepsOnlyThePersonsWords(t *testing.T) {
	for _, c := range []struct{ name, prompt, want string }{
		{"relay", `A message from this project's coordinator session.` +
			`<coordinator-relay><relay from="coordinator" session="SECRET">` +
			`<cited id="cmsg_SECRET" author="thread" session="SECRET">SECRET other thread</cited>` +
			`<cited id="cmsg_1" author="user" name="S" at="t">Ok, how could we handle &lt;wake&gt; messages?</cited>` +
			`<note>SECRET coordinator words</note></relay></coordinator-relay>`,
			"Ok, how could we handle <wake> messages?"},
		{"two people", `<coordinator-relay><relay><cited author="user">First.</cited>` +
			`<cited author="coordinator">SECRET</cited><cited author="user">Second.</cited></relay></coordinator-relay>`,
			"First.\n\nSecond."},
		{"spawn", `<wake reason="spawn"><message trigger="true" from="system">SECRET</message>` +
			`<coordinator-relay><relay><cited author="user">Fix the button.</cited><note>SECRET</note></relay>` +
			`</coordinator-relay></wake>`, "Fix the button."},
		{"relay without the person", `<coordinator-relay><relay><note>SECRET</note></relay></coordinator-relay>`, ""},
		{"typed", "fix <b>this</b>", "fix <b>this</b>"},
	} {
		got := promptOf(c.prompt)
		if got != c.want || strings.Contains(got, "SECRET") {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
