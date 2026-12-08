package chat

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseKeepsPromptsRepliesAndToolNamesOnly(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []Message
	}{
		{"a prompt", `{"type":"user","uuid":"u1","timestamp":"2026-12-08T10:00:00.000Z","message":{"role":"user","content":"Fix the login"}}`,
			[]Message{{ID: "u1", At: "2026-12-08T10:00:00.000Z", Role: RolePrompt, Text: "Fix the login"}}},
		{"a prompt in blocks, without its image", `{"type":"user","uuid":"u2","timestamp":"t","message":{"content":[{"type":"text","text":"Look"},{"type":"image","source":{"data":"xx"}}]}}`,
			[]Message{{ID: "u2", At: "t", Role: RolePrompt, Text: "Look"}}},
		{"a tool's result", `{"type":"user","uuid":"u3","timestamp":"t","message":{"content":[{"type":"tool_result","tool_use_id":"x","content":"SECRET file content"}]}}`, nil},
		{"a slash command", `{"type":"user","uuid":"u4","timestamp":"t","message":{"content":"<command-name>/clear</command-name>"}}`, nil},
		{"a ! shell command", `{"type":"user","uuid":"u5","timestamp":"t","message":{"content":"<bash-input>cat ~/.aws/credentials</bash-input>"}}`, nil},
		{"its output", `{"type":"user","uuid":"u6","timestamp":"t","message":{"content":"<bash-stdout>SECRET</bash-stdout>"}}`, nil},
		{"a meta line", `{"type":"user","uuid":"u7","timestamp":"t","isMeta":true,"message":{"content":"Caveat: SECRET"}}`, nil},
		{"a subagent's line", `{"type":"assistant","uuid":"a0","timestamp":"t","isSidechain":true,"message":{"content":[{"type":"text","text":"SECRET"}]}}`, nil},
		{"a compact summary", `{"type":"user","uuid":"u8","timestamp":"t","isCompactSummary":true,"message":{"content":"SECRET"}}`, nil},
		{"a reply and a tool call, without its input or thinking", `{"type":"assistant","uuid":"a1","timestamp":"t","message":{"content":[{"type":"thinking","thinking":"SECRET"},{"type":"text","text":"Running the tests."},{"type":"tool_use","name":"Bash","input":{"command":"SECRET rm -rf"}}]}}`,
			[]Message{{ID: "a1", At: "t", Role: RoleReply, Text: "Running the tests."}, {ID: "a1:1", At: "t", Role: RoleTool, Text: "Bash"}}},
		{"another kind of line", `{"type":"summary","uuid":"s1","summary":"SECRET"}`, nil},
		{"not JSON", `SECRET`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Parse([]byte(c.line))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %#v, want %#v", got, c.want)
			}
			for _, m := range got {
				if strings.Contains(m.Text, "SECRET") {
					t.Errorf("content leaked: %q", m.Text)
				}
			}
		})
	}
}

func TestParseCutsALongMessageOnACharacterBoundary(t *testing.T) {
	long := strings.Repeat("é", MaxText) // 2 bytes each
	got := Parse([]byte(`{"type":"assistant","uuid":"a1","timestamp":"t","message":{"content":[{"type":"text","text":"` + long + `"}]}}`))
	if len(got) != 1 || len(got[0].Text) > MaxText || !strings.HasSuffix(got[0].Text, "é") {
		t.Errorf("got %d bytes", len(got[0].Text))
	}
}
