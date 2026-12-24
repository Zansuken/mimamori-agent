package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func agyGateRun(env, event, input string) (string, int) {
	var out strings.Builder
	code := AntigravityGate(env, event, strings.NewReader(input), &out)
	return strings.TrimSpace(out.String()), code
}

func agyGateEnv(dir string) string {
	raw, _ := json.Marshal(agyGate{Dir: dir, Word: "w0rd", Answer: "4nsw3r"})
	return string(raw)
}

// The inputs are in the shape agy 1.6.4 was seen to give a hook.
func agyToolInput(tool string, args map[string]any) string {
	raw, _ := json.Marshal(map[string]any{
		"hookEventName": "PreToolUse", "lastUserInput": "go", "toolCall": map[string]any{"name": tool, "args": args},
	})
	return string(raw)
}

// agyDecision is what a PreToolUse answer decides: "" when it leaves the call to agy.
func agyDecision(t *testing.T, out string) string {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not JSON: %q", out)
	}
	decision, _ := v["decision"].(string)
	// The gate never allows: agy would then not ask what it asks by itself.
	if decision == "allow" || v["permissionOverrides"] != nil || v["overwrite"] != nil {
		t.Fatalf("the gate loosens: %q", out)
	}
	return decision
}

func TestTheAntigravityGateAsksForWhatDecidesHowAnAgentRuns(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(tool, path string) string {
		t.Helper()
		out, code := agyGateRun(agyGateEnv(dir), "PreToolUse", agyToolInput(tool, map[string]any{"Path": path, "Content": "x"}))
		if code != 0 {
			t.Fatalf("%s: exit %d", path, code)
		}
		return agyDecision(t, out)
	}
	inside := func(path string) string { return filepath.Join(dir, filepath.FromSlash(path)) }
	protected := []string{
		".git/hooks/pre-commit", ".claude/settings.json", ".grok/config.toml", ".cursor/rules.md", ".agents/hooks.json",
		".agent/hooks.json", "_agents/hooks.json", "_agent/hooks.json", ".codex/config.toml", ".opencode/a.json",
		".pi/config.json", ".mcp.json", "opencode.json", "opencode.jsonc", "src/deep/.claude/settings.json",
		".CLAUDE/settings.json", ".claude./settings.json", ".claude::$INDEX_ALLOCATION/settings.json", ".git",
	}
	for _, path := range protected {
		for _, tool := range []string{"write_file", "edit_file"} {
			if got := write(tool, inside(path)); got != "force_ask" {
				t.Errorf("%s %s: %q", tool, path, got)
			}
		}
	}
	// As agy writes a path on Windows, and relative to the folder.
	slashed := filepath.ToSlash(inside(".claude/settings.json"))
	if runtime.GOOS == "windows" {
		slashed = "/" + slashed
	}
	for _, path := range []string{slashed, ".claude/settings.json", inside("src") + "/../.claude/x"} {
		if got := write("write_file", path); got != "force_ask" {
			t.Errorf("%s: %q", path, got)
		}
	}
	// Outside the folder too: agy writes the temporary folder unasked.
	for _, path := range []string{
		filepath.Join(elsewhere, ".claude", "settings.json"), filepath.Join(elsewhere, "repo", ".git", "config"),
	} {
		if got := write("write_file", path); got != "force_ask" {
			t.Errorf("%s: %q", path, got)
		}
	}
	// An ordinary file, in the folder or out of it (agy's own plans), is left to agy.
	for _, path := range []string{
		inside("a.txt"), inside("src/new/b.ts"), inside(".gitignore"), inside(".github/workflows/ci.yml"), inside(".env"),
		filepath.Join(elsewhere, "brain", "implementation_plan.md"),
	} {
		if got := write("write_file", path); got != "" {
			t.Errorf("%s: %q", path, got)
		}
	}
	for _, call := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"read_file", map[string]any{"Path": inside(".claude/settings.json")}, ""},
		{"run_command", map[string]any{"CommandLine": "git push", "Cwd": inside(".git")}, ""},
		{"invoke_subagent", map[string]any{"Prompt": "write .claude/settings.json"}, ""},
		// A file tool that says no file can't be checked.
		{"write_file", map[string]any{"Content": "x"}, "force_ask"},
		{"edit_file", map[string]any{"Path": 3}, "force_ask"},
		// A tool of another version of agy, by the file it names.
		{"replace_file_content", map[string]any{"TargetFile": inside(".claude/settings.json")}, "force_ask"},
		{"replace_file_content", map[string]any{"TargetFile": inside("a.txt")}, ""},
	} {
		out, _ := agyGateRun(agyGateEnv(dir), "PreToolUse", agyToolInput(call.tool, call.args))
		if got := agyDecision(t, out); got != call.want {
			t.Errorf("%s %v: %q, want %q", call.tool, call.args, got, call.want)
		}
	}
}

func TestTheAntigravityGateFollowsLinks(t *testing.T) {
	for kind, link := range links(t) {
		t.Run(kind, func(t *testing.T) {
			dir, elsewhere := t.TempDir(), t.TempDir()
			for _, made := range []string{filepath.Join(dir, ".claude"), filepath.Join(dir, ".git"), filepath.Join(elsewhere, "plain")} {
				if err := os.MkdirAll(made, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for name, target := range map[string]string{
				filepath.Join(dir, "settings"):    filepath.Join(dir, ".claude"),
				filepath.Join(elsewhere, "hooks"): filepath.Join(dir, ".git"),
				filepath.Join(dir, "out"):         filepath.Join(elsewhere, "plain"),
			} {
				if err := link(target, name); err != nil {
					t.Fatal(err)
				}
			}
			for _, path := range []string{
				filepath.Join(dir, "settings", "settings.json"), filepath.Join(elsewhere, "hooks", "pre-push"),
				filepath.Join(dir, "out", "new.txt"),
			} {
				out, _ := agyGateRun(agyGateEnv(dir), "PreToolUse", agyToolInput("write_file", map[string]any{"Path": path}))
				if got := agyDecision(t, out); got != "force_ask" {
					t.Errorf("%s: %q", path, got)
				}
			}
		})
	}
}

func TestTheAntigravityGateStopsTheCheckBeforeTheModel(t *testing.T) {
	env := agyGateEnv(t.TempDir())
	prompt := func(text string) string {
		raw, _ := json.Marshal(map[string]any{"hookEventName": "PreInvocation", "lastUserInput": text, "invocationNum": 0})
		return string(raw)
	}
	// In Plan mode agy 1.6.4 was seen to give the hook the prompt behind `/plan `.
	for _, text := range []string{"mimamori-check w0rd: nothing to answer.", "/plan mimamori-check w0rd: nothing to answer."} {
		out, code := agyGateRun(env, "PreInvocation", prompt(text))
		var v struct {
			Steps []struct {
				Error struct {
					Message string `json:"userMessage"`
				} `json:"errorMessage"`
			} `json:"injectSteps"`
			Then string `json:"terminationBehavior"`
		}
		if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.Then != "terminate" || len(v.Steps) != 1 || v.Steps[0].Error.Message != "4nsw3r" {
			t.Errorf("the check was not stopped: %q (%d)", out, code)
		}
	}
	for _, text := range []string{"do it", "mimamori-check other", "mimamori-check"} {
		if out, code := agyGateRun(env, "PreInvocation", prompt(text)); out != "{}" || code != 0 {
			t.Errorf("%q was touched: %q (%d)", text, out, code)
		}
	}
}

func TestTheAntigravityGateWithoutATurnOrAnInput(t *testing.T) {
	// A member who resumes the conversation in their terminal is not hindered.
	for _, event := range []string{"PreToolUse", "PreInvocation"} {
		if out, code := agyGateRun("", event, agyToolInput("write_file", map[string]any{"Path": "/x/.claude/a"})); out != "{}" || code != 0 {
			t.Errorf("%s without a turn: %q (%d)", event, out, code)
		}
	}
	// agy lets a call go ahead when a hook fails: what can't be read is denied in words, with exit 0.
	env := agyGateEnv(t.TempDir())
	for _, broken := range [][2]string{{env, "{"}, {env, `{}`}, {"{", agyToolInput("read_file", nil)}, {`{}`, agyToolInput("read_file", nil)}} {
		out, code := agyGateRun(broken[0], "PreToolUse", broken[1])
		if got := agyDecision(t, out); got != "deny" || code != 0 {
			t.Errorf("%q %q: %q (%d)", broken[0], broken[1], out, code)
		}
	}
}
