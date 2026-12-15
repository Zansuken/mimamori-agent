package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agyHooksFile(m *testMachine) string {
	return filepath.Join(m.home, ".gemini", "config", "hooks.json")
}

func readAgyHooks(t *testing.T, m *testMachine) map[string]map[string][]map[string]any {
	t.Helper()
	raw, err := os.ReadFile(agyHooksFile(m))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string][]map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func agyCheck(m *testMachine) Tool {
	for _, tool := range Check(m.opts(false)) {
		if tool.Name == Antigravity {
			return tool
		}
	}
	return Tool{}
}

func TestInstallAddsAntigravitysHookOnce(t *testing.T) {
	m := newMachine(t, "antigravity")
	out := m.install(t, true)
	if !strings.Contains(out, "Add Mimamori's hook in ~/.gemini/config/hooks.json") || strings.Contains(out, "Gemini CLI: start") {
		t.Errorf("output:\n%s", out)
	}
	entry := readAgyHooks(t, m)["mimamori"]
	want := BinPath(m.home, "darwin") + " hook --via antigravity"
	if len(entry) != 5 {
		t.Errorf("events: %v", entry)
	}
	for _, e := range []string{"SessionStart", "PreInvocation", "Stop"} {
		if h := entry[e]; len(h) != 1 || h[0]["command"] != want || h[0]["type"] != "command" || h[0]["timeout"] != float64(5) {
			t.Errorf("%s: %v", e, h)
		}
	}
	for _, e := range []string{"PreToolUse", "PostToolUse"} {
		g := entry[e]
		if len(g) != 1 || g[0]["matcher"] != ".*" {
			t.Fatalf("%s: %v", e, g)
		}
		if h := g[0]["hooks"].([]any); len(h) != 1 || h[0].(map[string]any)["command"] != want {
			t.Errorf("%s: %v", e, h)
		}
	}
	if state := agyCheck(m); state.State != Installed {
		t.Errorf("check: %+v", state)
	}
	if out := m.install(t, false); !strings.Contains(out, "Nothing to add") {
		t.Errorf("second run:\n%s", out)
	}
	// Antigravity's own folder is not Gemini CLI.
	if exists(filepath.Join(m.home, ".gemini", "settings.json")) {
		t.Error("wrote Gemini CLI's settings.json")
	}
}

func TestAntigravityUninstallKeepsThePersonsOwnHooks(t *testing.T) {
	m := newMachine(t, "antigravity")
	writeFile(t, agyHooksFile(m), `{"guard":{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"guard.sh"}]}]}}`)
	m.install(t, true)
	doc := readAgyHooks(t, m)
	if _, ok := doc["guard"]; !ok || doc["mimamori"] == nil {
		t.Fatalf("after install: %v", doc)
	}
	if backups, _ := filepath.Glob(agyHooksFile(m) + ".mimamori-*.bak"); len(backups) != 1 {
		t.Errorf("backups %v", backups)
	}
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	doc = readAgyHooks(t, m)
	if _, ok := doc["mimamori"]; ok || doc["guard"] == nil {
		t.Errorf("after uninstall: %v", doc)
	}
}

func TestAntigravityUninstallRemovesAFileMimaWroteAlone(t *testing.T) {
	m := newMachine(t, "antigravity")
	m.install(t, true)
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	if exists(agyHooksFile(m)) {
		t.Error("hooks.json left behind")
	}
	if state := agyCheck(m); state.State != Missing {
		t.Errorf("check: %+v", state)
	}
}

func TestAntigravityIsFoundByItsCommand(t *testing.T) {
	m := newMachine(t)
	writeFile(t, filepath.Join(m.home, ".local", "bin", "agy"), "#!/bin/sh\n")
	if state := agyCheck(m); state.State != Missing {
		t.Errorf("check: %+v", state)
	}
}
