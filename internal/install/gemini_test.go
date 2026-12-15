package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func geminiSettingsFile(m *testMachine) string {
	return filepath.Join(m.home, ".gemini", "settings.json")
}

func readGeminiSettings(t *testing.T, m *testMachine) (map[string]json.RawMessage, map[string][]map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(geminiSettingsFile(m))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var hooks map[string][]map[string]any
	if raw, ok := doc["hooks"]; ok {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			t.Fatal(err)
		}
	}
	return doc, hooks
}

func TestInstallAddsGeminiHooksOnce(t *testing.T) {
	m := newMachine(t, "gemini")
	out := m.install(t, true)
	if !strings.Contains(out, "Add Mimamori's hooks in ~/.gemini/settings.json") {
		t.Errorf("output:\n%s", out)
	}
	// Hooks in the user's own settings run without a trust step: nothing to say about /hooks.
	if strings.Contains(out, "Gemini CLI: run /hooks") {
		t.Errorf("asked to trust the hooks:\n%s", out)
	}
	_, hooks := readGeminiSettings(t, m)
	want := BinPath(m.home, "darwin") + " hook --via gemini"
	for _, h := range geminiHooks {
		if got := commandsOf(hooks[h.event]); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %v", h.event, got)
		}
		handler := hooks[h.event][0]["hooks"].([]any)[0].(map[string]any)
		if handler["name"] != "mimamori" {
			t.Errorf("%s: handler %v", h.event, handler)
		}
	}
	if len(hooks) != 8 {
		t.Errorf("events: %v", hooks)
	}
	if state := geminiCheck(m); state.State != Installed {
		t.Errorf("check: %+v", state)
	}
	if out := m.install(t, false); !strings.Contains(out, "Nothing to add") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestInstallKeepsThePersonsOwnGeminiSettingsAndHooks(t *testing.T) {
	m := newMachine(t, "gemini")
	own := `{"theme":"Dracula","security":{"auth":{"selectedType":"oauth-personal"}},"hooks":{` +
		`"AfterAgent":[{"hooks":[{"type":"command","command":"notify.sh","timeout":5000}]}],` +
		`"BeforeTool":[{"matcher":"run_shell_command","hooks":[{"type":"command","command":"/old/mima hook --via gemini"},{"type":"command","command":"guard.sh"}]}]},` +
		`"hooksConfig":{"notifications":false}}`
	writeFile(t, geminiSettingsFile(m), own)
	m.install(t, true)
	doc, hooks := readGeminiSettings(t, m)
	if string(doc["theme"]) != `"Dracula"` || !strings.Contains(string(doc["security"]), "oauth-personal") ||
		!strings.Contains(string(doc["hooksConfig"]), "notifications") {
		t.Errorf("settings lost: %v", doc)
	}
	mine := BinPath(m.home, "darwin") + " hook --via gemini"
	if got := commandsOf(hooks["AfterAgent"]); len(got) != 2 || got[0] != "notify.sh" || got[1] != mine {
		t.Errorf("AfterAgent: %v", got)
	}
	if got := commandsOf(hooks["BeforeTool"]); len(got) != 2 || got[0] != "guard.sh" || got[1] != mine {
		t.Errorf("BeforeTool: %v", got)
	}
	backups, _ := filepath.Glob(geminiSettingsFile(m) + ".mimamori-*.bak")
	if len(backups) != 1 {
		t.Errorf("backups: %v", backups)
	}
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	doc, hooks = readGeminiSettings(t, m)
	if string(doc["theme"]) != `"Dracula"` {
		t.Errorf("settings lost on uninstall: %v", doc)
	}
	if got := commandsOf(hooks["AfterAgent"]); len(got) != 1 || got[0] != "notify.sh" {
		t.Errorf("AfterAgent after uninstall: %v", got)
	}
	if got := commandsOf(hooks["BeforeTool"]); len(got) != 1 || got[0] != "guard.sh" {
		t.Errorf("BeforeTool after uninstall: %v", got)
	}
	if _, ok := hooks["SessionStart"]; ok {
		t.Errorf("SessionStart left: %v", hooks)
	}
}

func TestUninstallRemovesAGeminiSettingsFileMimaWroteAlone(t *testing.T) {
	m := newMachine(t, "gemini")
	m.install(t, true)
	if err := Uninstall(context.Background(), m.opts(true)); err != nil {
		t.Fatal(err)
	}
	if exists(geminiSettingsFile(m)) {
		t.Error("settings.json left behind")
	}
	if state := geminiCheck(m); state.State != Missing {
		t.Errorf("check: %+v", state)
	}
}

func TestGeminiFollowsGeminiCLIHome(t *testing.T) {
	m := newMachine(t)
	dir := filepath.Join(m.home, "elsewhere")
	mkdir(t, filepath.Join(dir, ".gemini", "tmp"))
	opts := m.opts(true)
	opts.Getenv = func(key string) string {
		if key == "GEMINI_CLI_HOME" {
			return dir
		}
		return ""
	}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dir, ".gemini", "settings.json")) {
		t.Error("settings.json not written under GEMINI_CLI_HOME")
	}
}

func TestInstallRefusesABrokenGeminiSettingsFile(t *testing.T) {
	m := newMachine(t, "gemini")
	writeFile(t, geminiSettingsFile(m), "{ // a comment Gemini allows\n}")
	if err := Install(context.Background(), m.opts(true)); err == nil {
		t.Fatal("installed into a settings.json it cannot read")
	}
	if raw, _ := os.ReadFile(geminiSettingsFile(m)); !strings.Contains(string(raw), "a comment") {
		t.Errorf("the file was changed: %s", raw)
	}
}

func geminiCheck(m *testMachine) Tool {
	for _, tool := range Check(m.opts(false)) {
		if tool.Name == Gemini {
			return tool
		}
	}
	return Tool{}
}
