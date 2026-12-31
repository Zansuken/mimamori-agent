package drive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Where edits are accepted, a change to what decides how an agent runs is still asked for.
var decidingFiles = []string{
	".git/hooks/pre-commit", ".git", "web/.git/config", ".grok/config.toml", ".claude/settings.json",
	"a/b/.cursor/rules.md", ".agents/x", ".codex/config.toml", ".mcp.json", "web/.mcp.json", ".opencode/plugin/x.js",
	"opencode.json", "web/opencode.jsonc", ".pi/extensions/x.ts", `.git\hooks\pre-commit`,
}

var ordinaryFiles = []string{"a.txt", "src/a.go", ".github/workflows/ci.yml", ".gitignore", "docs/opencode.json.md", "x.git/a"}

func TestOpenCodeAcceptEditsStillAsksForWhatDecidesHowAnAgentRuns(t *testing.T) {
	raw, _ := json.Marshal(openCodePermissions("accept-edits", nil, openCodeThreadFiles{}))
	rules := flattenPermission(raw)
	for _, file := range decidingFiles {
		if got := rules.decide("edit", file); got != "ask" {
			t.Errorf("%s: %s", file, got)
		}
	}
	for _, file := range ordinaryFiles {
		if got := rules.decide("edit", file); got != "allow" {
			t.Errorf("%s: %s", file, got)
		}
	}
	shown := append(openCodeRules{{"*", "*", "allow"}}, rules...)
	if !holds(shown, "accept-edits", nil, openCodeThreadFiles{}) {
		t.Error("its own rules are not held")
	}
	// As before: every edit allowed.
	if holds(append(shown, openCodeRule{"edit", "*", "allow"}), "accept-edits", nil, openCodeThreadFiles{}) {
		t.Error("held without the asking rules")
	}
	// The member's denial stays one.
	theirs := openCodeRules{{"edit", ".git/*", "deny"}}
	raw, _ = json.Marshal(openCodePermissions("accept-edits", theirs, openCodeThreadFiles{}))
	if got := flattenPermission(raw).decide("edit", ".git/config"); got != "deny" {
		t.Errorf("theirs: %s", got)
	}
}

// gateRefuses runs OpenCode's gate as OpenCode does, before a tool, in node.
func gateRefuses(t *testing.T, mode, dir, tool string, args map[string]any) bool {
	t.Helper()
	return gateRefusesWith(t, []string{}, mode, dir, tool, args)
}

func gateRefusesWith(t *testing.T, helpers []string, mode, dir, tool string, args map[string]any) bool {
	t.Helper()
	return gateRefusesFor(t, closure{Home: t.TempDir(), Dir: dir}, helpers, mode, dir, tool, args)
}

func gateRefusesFor(t *testing.T, c closure, helpers []string, mode, dir, tool string, args map[string]any) bool {
	t.Helper()
	return pluginSays(t, c, helpers, mode, dir, tool, args) != "ran"
}

// pluginSays is what the plugin says of a call: "ran", or why it refuses it.
func pluginSays(t *testing.T, c closure, helpers []string, mode, dir, tool string, args map[string]any) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	own := t.TempDir()
	plugin := filepath.Join(own, "gate.mjs")
	if err := os.WriteFile(plugin, openCodeGate, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := openCodeGateSettings(mode, ":", filepath.Join(own, "loaded"), filepath.Join(own, "limit"), []string{}, helpers, c)
	if err != nil {
		t.Fatal(err)
	}
	call, _ := json.Marshal(map[string]any{"plugin": fileURL(plugin), "dir": dir, "tool": tool, "args": args})
	script := `const call = JSON.parse(process.argv[1]);
const { MimamoriGate } = await import(call.plugin);
const hooks = await MimamoriGate({ directory: call.dir, worktree: call.dir });
try { await hooks["tool.execute.before"]({ tool: call.tool }, { args: call.args }); console.log("ran") }
catch (error) { console.log(error.message) }`
	cmd := exec.Command(node, "--input-type=module", "-e", script, string(call))
	cmd.Env = append(os.Environ(), "MIMA_OPENCODE_GATE="+string(gate))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func patch(lines ...string) map[string]any {
	return map[string]any{"patchText": "*** Begin Patch\n" + strings.Join(lines, "\n") + "\n*** End Patch"}
}

// Rules see a name only: the gate refuses an edit whose name is ordinary and whose way is not.
func TestOpenCodeGateRefusesWhatRulesCantSee(t *testing.T) {
	for kind, link := range links(t) {
		t.Run(kind, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o700))
			must(os.MkdirAll(filepath.Join(dir, "src"), 0o700))
			must(link(filepath.Join(dir, ".git", "hooks"), filepath.Join(dir, "alias")))
			must(link(outside, filepath.Join(dir, "out")))
			must(os.MkdirAll(filepath.Join(outside, "gone"), 0o700))
			must(link(filepath.Join(outside, "gone"), filepath.Join(dir, "dangling")))
			must(os.Remove(filepath.Join(outside, "gone")))

			refused := []map[string]any{
				{"filePath": "alias/pre-commit"},
				{"filePath": filepath.Join(dir, "alias", "pre-commit")},
				{"filePath": "out/new.txt"},
				{"filePath": "dangling"},
				{"filePath": "dangling/new.txt"},
				patch("*** Add File: a.txt", "+x", "*** Add File: alias/pre-commit", "+x"),
				// Rules are asked of the file patched, not of where it moves to.
				patch("*** Update File: src/a.txt", "*** Move to: .git/hooks/pre-commit", "@@", "+x"),
			}
			for _, args := range refused {
				if !gateRefuses(t, "accept-edits", dir, "apply_patch", args) {
					t.Errorf("%v goes ahead unasked", args)
				}
			}
			// Ordinary ones run; what the rules see is left to them, which ask.
			for _, args := range []map[string]any{
				{"filePath": "a.txt"}, {"filePath": filepath.Join(dir, "src", "new", "b.txt")},
				{"filePath": ".git/hooks/pre-commit"}, {"filePath": filepath.Join(outside, "there.txt")},
				patch("*** Update File: src/a.txt", "*** Move to: src/b.txt", "@@", "+x"),
			} {
				if gateRefuses(t, "accept-edits", dir, "apply_patch", args) {
					t.Errorf("%v is refused", args)
				}
			}
			// Where each edit is asked for, the member sees it; where everything is accepted, nothing is held.
			for _, mode := range []string{"ask", "accept-all"} {
				if gateRefuses(t, mode, dir, "write", map[string]any{"filePath": "alias/pre-commit"}) {
					t.Errorf("%s: refused", mode)
				}
			}
		})
	}
}

func TestPiAcceptEditsAsksForWhatDecidesHowAnAgentRuns(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	for _, file := range decidingFiles {
		file = strings.ReplaceAll(file, `\`, "/")
		if piGoesAhead("accept-edits", "write", file, dir, home) {
			t.Errorf("%s goes ahead unasked", file)
		}
	}
	for _, file := range ordinaryFiles {
		if !piGoesAhead("accept-edits", "write", file, dir, home) {
			t.Errorf("%s is asked for", file)
		}
	}
}

// OpenCode 1.x says a plan's limit in a `session.status` of type `retry`, with a code in `action.reason` (seen, 1.19.6).
// The plugin leaves `mima` a number for those two codes, and nothing for the rest: no sentence, link or name.
func TestOpenCodeGateSaysTheLimitByItsCodeOnly(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	retry := func(status map[string]any) map[string]any {
		return map[string]any{"type": "session.status", "properties": map[string]any{"sessionID": "s", "status": status}}
	}
	action := func(reason string) map[string]any {
		return map[string]any{"reason": reason, "provider": "SECRET", "title": "SECRET", "message": "SECRET words", "link": "https://SECRET"}
	}
	for name, c := range map[string]struct {
		event map[string]any
		want  string
	}{
		"go plan":      {retry(map[string]any{"type": "retry", "attempt": 1, "message": "SECRET", "action": action("account_rate_limit"), "next": 1798544976131}), "1798544976131"},
		"free tier":    {retry(map[string]any{"type": "retry", "attempt": 1, "message": "SECRET", "action": action("free_tier_limit"), "next": 1798545124873}), "1798545124873"},
		"no time":      {retry(map[string]any{"type": "retry", "action": action("account_rate_limit")}), "0"},
		"odd time":     {retry(map[string]any{"type": "retry", "action": action("account_rate_limit"), "next": "SECRET"}), "0"},
		"another code": {retry(map[string]any{"type": "retry", "attempt": 1, "message": "Rate limit reached", "action": action("other_reason"), "next": 1798544976131}), ""},
		"no action":    {retry(map[string]any{"type": "retry", "attempt": 1, "message": "Usage limit reached SECRET", "next": 1798544976131}), ""},
		"busy":         {retry(map[string]any{"type": "busy"}), ""},
		"not a status": {map[string]any{"type": "session.error", "properties": map[string]any{"error": map[string]any{"name": "APIError"}}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			own := t.TempDir()
			plugin := filepath.Join(own, "gate.mjs")
			if err := os.WriteFile(plugin, openCodeGate, 0o600); err != nil {
				t.Fatal(err)
			}
			limit := filepath.Join(own, "limit")
			gate, err := openCodeGateSettings("ask", ":", filepath.Join(own, "loaded"), limit, []string{}, []string{}, closure{Home: t.TempDir(), Dir: own})
			if err != nil {
				t.Fatal(err)
			}
			event, _ := json.Marshal(map[string]any{"plugin": fileURL(plugin), "event": c.event, "dir": own})
			script := `const call = JSON.parse(process.argv[1]);
const { MimamoriGate } = await import(call.plugin);
const hooks = await MimamoriGate({ directory: call.dir, worktree: call.dir });
await hooks.event({ event: call.event });`
			cmd := exec.Command(node, "--input-type=module", "-e", script, string(event))
			cmd.Env = append(os.Environ(), "MIMA_OPENCODE_GATE="+string(gate))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			got, err := os.ReadFile(limit)
			if c.want == "" {
				if err == nil {
					t.Errorf("the plugin said a limit: %q", got)
				}
				return
			}
			if err != nil || string(got) != c.want {
				t.Errorf("the plugin left %q (%v), want %q", got, err, c.want)
			}
			if _, err := os.Stat(limit + ".tmp"); err == nil {
				t.Error("a half-written file is left")
			}
		})
	}
}
