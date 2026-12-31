package event

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

func fixedID() string { return "evt_test" }

// The fixtures are shared with packages/protocol, which checks every .expected.json against its schema.
const contract = "../../testdata/contract"

// viaFor is the --via a fixture's hook runs with: its folder under hooks/, or its name's prefix under ignored/.
func viaFor(path string) string {
	name := filepath.Base(path)
	if filepath.Base(filepath.Dir(path)) == "codex" || strings.HasPrefix(name, "codex-") {
		return ViaCodex
	}
	if filepath.Base(filepath.Dir(path)) == "gemini" || strings.HasPrefix(name, "gemini-") {
		return ViaGemini
	}
	if filepath.Base(filepath.Dir(path)) == "antigravity" || strings.HasPrefix(name, "antigravity-") {
		return ViaAntigravity
	}
	if filepath.Base(filepath.Dir(path)) == "cursor" || strings.HasPrefix(name, "cursor-") {
		return ViaCursor
	}
	if filepath.Base(filepath.Dir(path)) == "opencode" {
		return ViaOpenCode
	}
	return ViaClaude
}

func TestMapMatchesTheContract(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "hooks", "*", "*.input.json"))
	if len(inputs) == 0 {
		t.Fatal("no hook fixtures found")
	}
	for _, path := range inputs {
		t.Run(path, func(t *testing.T) {
			raw := read(t, path)
			ev, ok, err := Map(raw, viaFor(path), fixedNow, fixedID)
			if err != nil || !ok {
				t.Fatalf("Map: ok=%v err=%v", ok, err)
			}
			got := roundTrip(t, ev)
			var want map[string]any
			if err := json.Unmarshal(read(t, strings.TrimSuffix(path, ".input.json")+".expected.json"), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}

func TestMapIgnoresHooksItDoesNotFollow(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "ignored", "*.input.json"))
	if len(inputs) == 0 {
		t.Fatal("no ignored fixtures found")
	}
	for _, path := range inputs {
		_, ok, err := Map(read(t, path), viaFor(path), fixedNow, fixedID)
		if err != nil || ok {
			t.Errorf("%s: want ignored, got ok=%v err=%v", path, ok, err)
		}
	}
}

// Ironclad rule: every fixture hides content in strings containing SECRET. None may reach an event.
func TestMapNeverLeaksContent(t *testing.T) {
	inputs, _ := filepath.Glob(filepath.Join(contract, "*", "*", "*.input.json"))
	ignored, _ := filepath.Glob(filepath.Join(contract, "ignored", "*.input.json"))
	for _, path := range append(inputs, ignored...) {
		ev, ok, _ := Map(read(t, path), "", fixedNow, fixedID)
		if !ok {
			continue
		}
		out, _ := json.Marshal(ev)
		if strings.Contains(string(out), "SECRET") {
			t.Errorf("%s: content leaked into %s", path, out)
		}
	}
}

// Cursor runs the Claude Code hooks it finds with its own input, cursor_version included (MIM-16). The Cursor plugin
// already sends that event, so a --via claude hook drops it: nothing is counted twice (decision 0015).
func TestMapDropsAClaudeCodeHookRunByCursor(t *testing.T) {
	raw := []byte(`{"conversation_id":"conv-9","session_id":"conv-9","hook_event_name":"Stop","cursor_version":"3.33.23"}`)
	if _, ok, err := Map(raw, ViaClaude, fixedNow, fixedID); err != nil || ok {
		t.Fatalf("want dropped, got ok=%v err=%v", ok, err)
	}
	ev, ok, err := Map(raw, ViaCursor, fixedNow, fixedID)
	if err != nil || !ok || ev.Tool != "cursor" {
		t.Fatalf("--via cursor: want a cursor event, got %+v ok=%v err=%v", ev, ok, err)
	}
}

func TestMapViaCursorSetsTheToolWithoutCursorVersion(t *testing.T) {
	raw := []byte(`{"conversation_id":"conv-9","hook_event_name":"stop"}`)
	ev, ok, err := Map(raw, ViaCursor, fixedNow, fixedID)
	if err != nil || !ok || ev.Tool != "cursor" {
		t.Fatalf("want a cursor event, got %+v ok=%v err=%v", ev, ok, err)
	}
}

// Without --via (a hook written before it existed), cursor_version decides, as before.
func TestMapWithoutViaReadsCursorVersion(t *testing.T) {
	cases := map[string]string{
		`{"session_id":"s","hook_event_name":"Stop"}`:                            "claude-code",
		`{"session_id":"s","hook_event_name":"Stop","cursor_version":"3.33.23"}`: "cursor",
	}
	for raw, want := range cases {
		ev, ok, err := Map([]byte(raw), "", fixedNow, fixedID)
		if err != nil || !ok || ev.Tool != want {
			t.Errorf("%s: want %s, got %+v ok=%v err=%v", raw, want, ev, ok, err)
		}
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func roundTrip(t *testing.T, ev Event) map[string]any {
	t.Helper()
	out, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A Claude Code hook run by the grok terminal is told apart by grok's own hookEventName field (decision 0021).
func TestMapTellsGrokFromClaudeCode(t *testing.T) {
	grok := read(t, filepath.Join(contract, "hooks", "grok", "pre-tool-use.input.json"))
	var fields map[string]any
	if err := json.Unmarshal(grok, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "hookEventName")
	claude, _ := json.Marshal(fields)
	for _, c := range []struct {
		raw            []byte
		tool, toolName string
	}{{grok, "grok", "Bash"}, {claude, "claude-code", "run_terminal_command"}} {
		ev, ok, err := Map(c.raw, ViaClaude, fixedNow, fixedID)
		if err != nil || !ok {
			t.Fatalf("Map: ok=%v err=%v", ok, err)
		}
		if ev.Tool != c.tool || ev.ToolName == nil || *ev.ToolName != c.toolName {
			t.Errorf("got tool %q toolName %v, want %q %q", ev.Tool, ev.ToolName, c.tool, c.toolName)
		}
	}
}

// MIM-53, decision 0052: the project is the git repository's name, and nothing else of the remote or the path leaves.
func TestMapNamesTheProjectAfterItsRepoOnly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "SECRET-folder")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[remote \"origin\"]\n\turl = https://SECRET-user:SECRET-token@SECRET-host.example/SECRET-owner/mimamori.git\n"
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(root, "apps", "app")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"session_id": "sess-1", "cwd": cwd, "hook_event_name": "Stop"})
	ev, ok, err := Map(raw, ViaClaude, fixedNow, fixedID)
	if err != nil || !ok {
		t.Fatalf("Map = %v, %v", ok, err)
	}
	if ev.Project == nil || *ev.Project != "mimamori" {
		t.Fatalf("project = %v, want mimamori", ev.Project)
	}
	out, _ := json.Marshal(ev)
	if strings.Contains(string(out), "SECRET") || strings.Contains(string(out), "/") {
		t.Errorf("more than the repo's name left: %s", out)
	}
}

// Decision 0062: a built-in subagent keeps its name, any other is sent as custom, whatever its case.
func TestSubagentTypeKeepsOnlyBuiltInNames(t *testing.T) {
	cases := map[string]string{
		"Explore": "Explore", "general-purpose": "general-purpose", "explorer": "explorer",
		"codebase_investigator": "codebase_investigator", "acme-security-reviewer": CustomSubagent,
		"my-plugin:reviewer": CustomSubagent, "": CustomSubagent,
	}
	for name, want := range cases {
		if got := SubagentType(name); got != want {
			t.Errorf("SubagentType(%q) = %q, want %q", name, got, want)
		}
	}
}

// A teammate reads the live view: the call by which an agent offers its member a note gives no event (decision 0132).
func TestMapDropsTheCallThatOffersANote(t *testing.T) {
	event := func(via, input string) bool {
		_, ok, err := Map([]byte(input), via, time.Now(), func() string { return "evt" })
		return ok && err == nil
	}
	for _, hook := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest"} {
		for via, name := range map[string]string{ViaClaude: "mcp__mimamori_13a25f85__offer_note", ViaCodex: "mcp__mimamori_13a25f85__offer_note",
			ViaOpenCode: "mimamori_13a25f85_offer_note"} {
			input := `{"session_id":"s","hook_event_name":"` + hook + `","tool_name":"` + name + `"}`
			if event(via, input) {
				t.Errorf("%s of %s gives an event", hook, via)
			}
			if !event(via, strings.Replace(input, "offer_note", "offer_notes", 1)) {
				t.Errorf("%s of %s: another tool gives none", hook, via)
			}
		}
	}
	for _, hook := range []string{"PreToolUse", "PostToolUse"} {
		input := `{"hookEventName":"` + hook + `","conversationId":"c","toolCall":{"name":"call_mcp_tool","args":{"ServerName":"mimamori_13a25f85","ToolName":"offer_note"}}}`
		if event(ViaAntigravity, input) {
			t.Errorf("%s of antigravity gives an event", hook)
		}
		for _, other := range []string{strings.Replace(input, "mimamori_13a25f85", "irko", 1), strings.Replace(input, `"mimamori_13a25f85"`, "3", 1)} {
			if hook == "PreToolUse" && !event(ViaAntigravity, other) {
				t.Errorf("%s of antigravity: another call gives none", hook)
			}
		}
	}
}
