package drive

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// The inputs are in the shape Grok Build 2.0.25 was seen to give a hook.
func TestTheGrokGate(t *testing.T) {
	ask, deny := "ask", "deny"
	tool := func(name string) string {
		return `{"hookEventName":"pre_tool_use","hook_event_name":"PreToolUse","toolName":"` + name + `","toolInput":{}}`
	}
	prompt := func(text string) string {
		raw, _ := json.Marshal(map[string]string{"hookEventName": "user_prompt_submit", "hook_event_name": "UserPromptSubmit", "prompt": text})
		return string(raw)
	}
	home, _ := json.Marshal(filepath.Join(t.TempDir(), "home"))
	dir, _ := json.Marshal(t.TempDir())
	gate := func(mode string) string {
		return `{"mode":"` + mode + `","word":"w0rd","closed":{"home":` + string(home) + `,"dir":` + string(dir) + `}}`
	}
	decision := func(out string) string {
		var v struct {
			Decision string `json:"decision"`
			Specific struct {
				Event    string `json:"hookEventName"`
				Decision string `json:"permissionDecision"`
			} `json:"hookSpecificOutput"`
		}
		if out == "" {
			return ""
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("not JSON: %q", out)
		}
		if v.Decision != "" {
			return v.Decision
		}
		if v.Specific.Event != "PreToolUse" {
			t.Fatalf("no event: %q", out)
		}
		return v.Specific.Decision
	}
	run := func(env, input string) (string, int) {
		var out strings.Builder
		code := GrokGate(env, strings.NewReader(input), &out)
		return out.String(), code
	}
	for _, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
		asks := ask
		if mode == "plan" {
			asks = deny
		}
		for name, want := range map[string]string{
			"run_terminal_command": asks, "search_replace": asks, "write": asks, "Delete": asks,
			"web_search": asks, "spawn_subagent": asks, "probe__stamp": asks, "use_tool": asks, "a_tool_of_nobody": asks,
			"read_file": "", "list_dir": "", "grep": "", "search_tool": "", "GetDynamicTools": "", "todo_write": "",
			"get_command_or_subagent_output": "",
			"ask_user_question":              deny, "enter_plan_mode": deny, "exit_plan_mode": deny, "workflow": deny, "scheduler_create": deny,
		} {
			out, code := run(gate(mode), tool(name))
			if got := decision(out); got != want || code != 0 {
				t.Errorf("%s, %s: %q (%d), want %q", mode, name, got, code, want)
			}
		}
		// A web fetch asks nobody: Grok runs it or not.
		want := deny
		if mode == "accept-all" {
			want = ""
		}
		if out, _ := run(gate(mode), tool("web_fetch")); decision(out) != want {
			t.Errorf("%s, web_fetch: %q, want %q", mode, out, want)
		}
		// The check before a prompt is stopped before any model call, and only with this turn's word.
		out, _ := run(gate(mode), prompt("mimamori-check w0rd. Do nothing."))
		if decision(out) != "block" || !strings.Contains(out, `"mimamori:w0rd"`) {
			t.Errorf("%s: the check was not stopped: %q", mode, out)
		}
		for _, text := range []string{"do it", "mimamori-check other"} {
			if out, code := run(gate(mode), prompt(text)); out != "" || code != 0 {
				t.Errorf("%s: %q was touched: %q (%d)", mode, text, out, code)
			}
		}
	}
	// Outside a turn of mima's, as when a member loads an old session by hand, the gate says nothing.
	if out, code := run("", tool("run_terminal_command")); out != "" || code != 0 {
		t.Errorf("without a turn: %q (%d)", out, code)
	}
	// What it can't read, it does not let through.
	for _, c := range [][2]string{{gate("ask"), "not JSON"}, {"not JSON", tool("run_terminal_command")}, {gate("yolo"), tool("run_terminal_command")}} {
		if _, code := run(c[0], c[1]); code != 2 {
			t.Errorf("%q: %d, want 2", c, code)
		}
	}
}
