package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func codexHooksFile(m *testMachine) string { return filepath.Join(m.home, ".codex", "hooks.json") }

func readCodexHooks(t *testing.T, m *testMachine) map[string][]map[string]any {
	t.Helper()
	raw, err := os.ReadFile(codexHooksFile(m))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Hooks
}

func commandsOf(groups []map[string]any) []string {
	var commands []string
	for _, g := range groups {
		for _, h := range g["hooks"].([]any) {
			commands = append(commands, h.(map[string]any)["command"].(string))
		}
	}
	return commands
}

func TestInstallAddsCodexHooksOnce(t *testing.T) {
	m := newMachine(t, "codex")
	out := m.install(t, true)
	if !strings.Contains(out, "Add Mimamori's hooks in ~/.codex/hooks.json") || !strings.Contains(out, "/hooks") {
		t.Errorf("output:\n%s", out)
	}
	hooks := readCodexHooks(t, m)
	want := BinPath(m.home, "darwin") + " hook --via codex"
	for _, h := range codexHooks {
		if got := commandsOf(hooks[h.event]); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %v", h.event, got)
		}
	}
	if hooks["SessionEnd"][0]["hooks"].([]any)[0].(map[string]any)["timeout"] != float64(3) {
		t.Errorf("SessionEnd: %v", hooks["SessionEnd"])
	}
	if hooks["PermissionRequest"][0]["matcher"] != "*" {
		t.Errorf("PermissionRequest: %v", hooks["PermissionRequest"])
	}
	if state := codexCheck(m); state.State != Installed {
		t.Errorf("check: %+v", state)
	}
	if out := m.install(t, false); !strings.Contains(out, "Nothing to add") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestInstallKeepsThePersonsOwnCodexHooks(t *testing.T) {
	m := newMachine(t, "codex")
	own := `{"description":"mine","hooks":{"Stop":[{"hooks":[{"type":"command","command":"python3 ~/.codex/hooks/stop.py","timeout":30}]}],` +
		`"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/old/mima hook --via codex"},{"type":"command","command":"lint.sh"}]}]}}`
	writeFile(t, codexHooksFile(m), own)
	m.install(t, true)
	hooks := readCodexHooks(t, m)
	mine := BinPath(m.home, "darwin") + " hook --via codex"
	if got := commandsOf(hooks["Stop"]); len(got) != 2 || got[0] != "python3 ~/.codex/hooks/stop.py" || got[1] != mine {
		t.Errorf("Stop: %v", got)
	}
	// The old mima handler is replaced, the person's lint.sh stays in its group.
	if got := commandsOf(hooks["PreToolUse"]); len(got) != 2 || got[0] != "lint.sh" || got[1] != mine {
		t.Errorf("PreToolUse: %v", got)
	}
	backups, _ := filepath.Glob(codexHooksFile(m) + ".mimamori-*.bak")
	if len(backups) != 1 {
		t.Errorf("backups: %v", backups)
	}
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	hooks = readCodexHooks(t, m)
	if got := commandsOf(hooks["Stop"]); len(got) != 1 || got[0] != "python3 ~/.codex/hooks/stop.py" {
		t.Errorf("Stop after uninstall: %v", got)
	}
	if got := commandsOf(hooks["PreToolUse"]); len(got) != 1 || got[0] != "lint.sh" {
		t.Errorf("PreToolUse after uninstall: %v", got)
	}
	if _, ok := hooks["SessionStart"]; ok {
		t.Errorf("SessionStart left: %v", hooks)
	}
}

func TestUninstallRemovesACodexHooksFileMimaWroteAlone(t *testing.T) {
	m := newMachine(t, "codex")
	m.install(t, true)
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	if exists(codexHooksFile(m)) {
		t.Error("hooks.json left behind")
	}
	if state := codexCheck(m); state.State != Missing {
		t.Errorf("check: %+v", state)
	}
}

func TestCodexFollowsCodexHome(t *testing.T) {
	m := newMachine(t)
	dir := filepath.Join(m.home, "elsewhere")
	mkdir(t, dir)
	opts := m.opts(true)
	opts.Getenv = func(key string) string {
		if key == "CODEX_HOME" {
			return dir
		}
		return ""
	}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dir, "hooks.json")) {
		t.Error("hooks.json not written in CODEX_HOME")
	}
}

func TestInstallRefusesABrokenCodexHooksFile(t *testing.T) {
	m := newMachine(t, "codex")
	writeFile(t, codexHooksFile(m), "{ nope")
	if err := Install(context.Background(), m.opts(true)); err == nil {
		t.Fatal("installed into a hooks.json it cannot read")
	}
}

func codexCheck(m *testMachine) Tool {
	for _, tool := range Check(m.opts(false)) {
		if tool.Name == Codex {
			return tool
		}
	}
	return Tool{}
}
