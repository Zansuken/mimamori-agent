package chat

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCursorKeepsTheQueryRepliesAndToolNamesOnly(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []Message
	}{
		{"a prompt, without its timestamp", `{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Monday, Dec 8, 2026, 7:00 PM (UTC+1) SECRET</timestamp>\n<user_query>\nFix the login\n</user_query>"}]}}`,
			[]Message{{ID: "c120", Role: RolePrompt, Text: "Fix the login"}}},
		{"context without a query", `{"role":"user","message":{"content":[{"type":"text","text":"<attached_files>SECRET</attached_files>"}]}}`, nil},
		{"a reply and tool calls, without their input", `{"role":"assistant","message":{"content":[{"type":"text","text":"Running it."},{"type":"tool_use","name":"Shell","input":{"command":"SECRET rm -rf","description":"SECRET"}},{"type":"tool_use","name":"Write","input":{"path":"/SECRET","contents":"SECRET"}}]}}`,
			[]Message{{ID: "c120", Role: RoleReply, Text: "Running it."}, {ID: "c120:1", Role: RoleTool, Text: "Shell"}, {ID: "c120:2", Role: RoleTool, Text: "Write"}}},
		{"the end of a turn", `{"type":"turn_ended","status":"success"}`, nil},
		{"not JSON", `SECRET`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseCursor([]byte(c.line), 120)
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
