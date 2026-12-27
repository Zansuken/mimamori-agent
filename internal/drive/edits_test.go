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
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	own := t.TempDir()
	plugin := filepath.Join(own, "gate.mjs")
	if err := os.WriteFile(plugin, openCodeGate, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := openCodeGateSettings(mode, ":", filepath.Join(own, "loaded"), []string{}, helpers, c)
	if err != nil {
		t.Fatal(err)
	}
	call, _ := json.Marshal(map[string]any{"plugin": fileURL(plugin), "dir": dir, "tool": tool, "args": args})
	script := `const call = JSON.parse(process.argv[1]);
const { MimamoriGate } = await import(call.plugin);
const hooks = await MimamoriGate({ directory: call.dir, worktree: call.dir });
try { await hooks["tool.execute.before"]({ tool: call.tool }, { args: call.args }); console.log("ran") }
catch { console.log("refused") }`
	cmd := exec.Command(node, "--input-type=module", "-e", script, string(call))
	cmd.Env = append(os.Environ(), "MIMA_OPENCODE_GATE="+string(gate))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out)) == "refused"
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
