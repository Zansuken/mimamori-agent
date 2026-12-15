package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

func TestAThreadsRelayedTurnKeepsOnlyThePersonsWordsAndTheCoordinatorsNote(t *testing.T) {
	for _, c := range []struct {
		name, prompt string
		want         threadPrompt
	}{
		{"relay", `A message from this project's coordinator session.` +
			`<coordinator-relay><relay from="coordinator" session="SECRET">` +
			`<cited id="cmsg_SECRET" author="thread" session="SECRET">SECRET other thread</cited>` +
			`<cited id="cmsg_1" author="user" name="S" at="t">Ok, how could we handle &lt;wake&gt; messages?</cited>` +
			`<note>Coordinate with the other thread &amp; ask first.</note></relay></coordinator-relay>`,
			threadPrompt{"Ok, how could we handle <wake> messages?", "coordinator", "Coordinate with the other thread & ask first."}},
		{"two people", `<coordinator-relay><relay><cited author="user">First.</cited>` +
			`<cited author="coordinator">SECRET</cited><cited author="user">Second.</cited></relay></coordinator-relay>`,
			threadPrompt{"First.\n\nSecond.", "coordinator", ""}},
		{"spawn", `<wake reason="spawn"><message trigger="true" from="system">SECRET</message>` +
			`<coordinator-relay><relay><cited author="user">Fix the button.</cited><note>Start with Safari.</note></relay>` +
			`</coordinator-relay></wake>`, threadPrompt{"Fix the button.", "spawn", "Start with Safari."}},
		{"mention", `<wake reason="mention"><project id="chan_SECRET"><thread ts="SECRET">` +
			`<message trigger="true" from="human" id="SECRET">how would you fix that?</message></thread></project>` +
			`<system-note>SECRET</system-note></wake>`, threadPrompt{"how would you fix that?", "thread", ""}},
		{"relay without the person", `<coordinator-relay><relay><note>SECRET</note></relay></coordinator-relay>`, threadPrompt{}},
		{"typed", "fix <b>this</b>", threadPrompt{"fix <b>this</b>", "", ""}},
	} {
		got := promptOf(c.prompt)
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestARelayedPromptIsLoggedWithHowItArrived(t *testing.T) {
	home := t.TempDir()
	raw, _ := json.Marshal(map[string]string{
		"hook_event_name": "UserPromptSubmit", "turn_id": "t1",
		"prompt": `<coordinator-relay><relay><cited author="user">Ship it.</cited><note>After the fix.</note></relay></coordinator-relay>`,
	})
	RecordHooks(home, raw, "claude-code", "c1", func() string { return "x" }, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	messages, _, err := read("codex", hooksLog(home, "claude-code", "c1"), 0)
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages %+v %v", messages, err)
	}
	if m := messages[0]; m.Role != RolePrompt || m.Text != "Ship it." || m.Via != "coordinator" || m.Note != "After the fix." {
		t.Errorf("message %+v", m)
	}
}

// The chat contract (CLAUDE.md rule 5): packages/protocol parses the same expected batch.
func TestAThreadRelayMatchesTheChatContract(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "contract", "chat")
	input, err := os.ReadFile(filepath.Join(dir, "thread-relay.input.json"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	RecordHooks(home, input, "claude-code", "c1", func() string { return "x" }, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	messages, _, err := read("codex", hooksLog(home, "claude-code", "c1"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Messages []Message `json:"messages"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "thread-relay.expected.json"))
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0] != want.Messages[0] {
		t.Errorf("got %+v, want %+v", messages, want.Messages)
	}
}

// Inside a subagent (MIM-66), a tool call is marked with the run, and a prompt or reply is never kept.
func TestASubagentsHookKeepsOnlyItsToolNames(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	id := func() string { return "x" }
	for _, raw := range []string{
		`{"hook_event_name":"PreToolUse","turn_id":"t1","tool_name":"Grep","tool_use_id":"c1","agent_id":"r1","agent_type":"my-SECRET-agent"}`,
		`{"hook_event_name":"UserPromptSubmit","turn_id":"t1","prompt":"SECRET","agent_id":"r1"}`,
		`{"hook_event_name":"Stop","turn_id":"t1","last_assistant_message":"SECRET","agent_id":"r1"}`,
	} {
		RecordCodex(home, []byte(raw), "s1", id, now)
	}
	messages, _, err := read("codex", codexLog(home, "s1"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Subagent == nil || messages[0].Subagent.Run != "r1" ||
		messages[0].Subagent.Type != "custom" {
		t.Fatalf("messages %+v", messages)
	}
	raw, _ := json.Marshal(messages)
	if strings.Contains(string(raw), "SECRET") {
		t.Error("a subagent's words or custom name were kept")
	}
}

// The subagent chat contract (CLAUDE.md rule 5): packages/protocol parses the same expected batch.
func TestASubagentToolMatchesTheChatContract(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "contract", "chat")
	input, err := os.ReadFile(filepath.Join(dir, "subagent-tool.input.json"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	RecordHooks(home, input, "claude-code", "c1", func() string { return "x" }, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	messages, _, err := read("codex", hooksLog(home, "claude-code", "c1"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Messages []Message `json:"messages"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "subagent-tool.expected.json"))
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(messages, want.Messages) {
		t.Errorf("got %+v, want %+v", messages, want.Messages)
	}
}
