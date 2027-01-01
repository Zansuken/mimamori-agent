package install

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// fakeClaude records the claude commands and does to settings.json what the real command does (checked with Claude
// Code 2.1 on 2026-12-07): `marketplace add` writes extraKnownMarketplaces, `install` writes enabledPlugins, and
// their opposites remove them.
type fakeClaude struct {
	t        *testing.T
	settings string
	calls    [][]string
	// older: a claude before 2.1, which records an added marketplace in plugins/known_marketplaces.json only.
	older bool
}

func (f *fakeClaude) run(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
	if name != "/usr/local/bin/claude" {
		f.t.Errorf("ran %s, want the claude found on the PATH", name)
	}
	f.calls = append(f.calls, args)
	s := readJSON(f.t, f.settings)
	section := func(key string) map[string]any {
		m, _ := s[key].(map[string]any)
		if m == nil {
			m = map[string]any{}
			s[key] = m
		}
		return m
	}
	known := filepath.Join(filepath.Dir(f.settings), "plugins", "known_marketplaces.json")
	switch strings.Join(args[:2], " ") {
	case "plugin marketplace":
		if f.older {
			record := readJSON(f.t, known)
			if args[2] == "add" {
				record["mimamori"] = map[string]any{"source": map[string]any{"source": "directory", "path": args[3]}, "installLocation": args[3]}
			} else {
				delete(record, "mimamori")
			}
			writeJSON(f.t, known, record)
			break
		}
		if args[2] == "add" {
			section("extraKnownMarketplaces")["mimamori"] = map[string]any{"source": map[string]any{"source": "directory", "path": args[3]}}
		} else {
			delete(section("extraKnownMarketplaces"), "mimamori")
		}
	case "plugin install":
		section("enabledPlugins")["mimamori@mimamori"] = true
	case "plugin uninstall":
		delete(section("enabledPlugins"), "mimamori@mimamori")
	}
	writeJSON(f.t, f.settings, s)
	return nil, nil
}

type testMachine struct {
	home   string
	exe    string
	claude *fakeClaude
	out    bytes.Buffer
	asked  []string
	answer bool
	hasCLI bool
	editor *fakeEditor
}

// newMachine is a home with the tools given: "claude" (the command and ~/.claude), "claude-dir" (~/.claude only),
// "cursor" (~/.cursor), "codex" (~/.codex), "gemini" (~/.gemini/tmp), "antigravity" (~/.gemini/antigravity-cli),
// "editor" (~/.cursor and the Grok Build editor's command), "opencode" (~/.config/opencode).
func newMachine(t *testing.T, tools ...string) *testMachine {
	home := t.TempDir()
	m := &testMachine{home: home, answer: true}
	for _, tool := range tools {
		switch tool {
		case "claude":
			m.hasCLI = true
			mkdir(t, filepath.Join(home, ".claude"))
		case "claude-dir":
			mkdir(t, filepath.Join(home, ".claude"))
		case "cursor":
			mkdir(t, filepath.Join(home, ".cursor"))
		case "codex":
			mkdir(t, filepath.Join(home, ".codex"))
		case "gemini":
			mkdir(t, filepath.Join(home, ".gemini", "tmp"))
		case "antigravity":
			mkdir(t, filepath.Join(home, ".gemini", "antigravity-cli"))
		case "opencode":
			mkdir(t, filepath.Join(home, ".config", "opencode"))
		case "editor":
			mkdir(t, filepath.Join(home, ".cursor"))
			m.editor = &fakeEditor{t: t, cli: filepath.Join(home, "Apps", "Grok Build.app", "bin", "cursor"), home: home}
			writeFile(t, m.editor.cli, "#!/bin/sh\n")
		}
	}
	m.exe = filepath.Join(t.TempDir(), "mima")
	if err := os.WriteFile(m.exe, []byte("mima binary v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.claude = &fakeClaude{t: t, settings: filepath.Join(home, ".claude", "settings.json")}
	return m
}

func (m *testMachine) opts(yes bool) Options {
	return Options{
		Home:   m.home,
		Exe:    m.exe,
		GOOS:   "darwin",
		Getenv: func(string) string { return "" },
		LookPath: func(name string) (string, error) {
			if name == "claude" && m.hasCLI {
				return "/usr/local/bin/claude", nil
			}
			return "", os.ErrNotExist
		},
		Run: func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
			if filepath.Base(name) == "opencode" {
				return []byte("1.19.6"), nil
			}
			if m.editor != nil && name == m.editor.cli {
				return m.editor.run(args...)
			}
			return m.claude.run(ctx, dir, name, args...)
		},
		EditorApps: m.editorApps(),
		Out:        &m.out,
		Confirm:    func(q string) bool { m.asked = append(m.asked, q); return m.answer },
		Yes:        yes,
		Now:        func() time.Time { return t0 },
	}
}

func (m *testMachine) editorApps() []string {
	if m.editor == nil {
		return []string{"/nowhere/cursor"}
	}
	return []string{"/nowhere/cursor", m.editor.cli}
}

func (m *testMachine) install(t *testing.T, yes bool) string {
	t.Helper()
	m.out.Reset()
	if err := Install(context.Background(), m.opts(yes)); err != nil {
		t.Fatalf("Install: %v\n%s", err, m.out.String())
	}
	return m.out.String()
}

func (m *testMachine) uninstall(t *testing.T, yes bool) string {
	t.Helper()
	m.out.Reset()
	if err := Uninstall(context.Background(), m.opts(yes)); err != nil {
		t.Fatalf("Uninstall: %v\n%s", err, m.out.String())
	}
	return m.out.String()
}

// hookBin is the installed mima as the hooks' command lines call it. These tests install for macOS, whose quoting
// touches a Windows test folder's path: TestAPathWithASpaceIsQuoted checks the quoting itself.
func hookBin(home string) string { return shellWord(BinPath(home, "darwin"), "darwin") }

func TestPluginFilesCallTheInstalledBinaryOnEveryHook(t *testing.T) {
	home := "/Users/ada"
	bin := hookBin(home)

	claude := renderClaude(home, "darwin")
	for path, raw := range claude {
		if !json.Valid(raw) || bytes.Contains(raw, []byte("__")) {
			t.Errorf("claude %s: invalid or unfilled:\n%s", path, raw)
		}
	}
	var hooks struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	mustUnmarshal(t, claude["plugins/mimamori/hooks/hooks.json"], &hooks)
	want := []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse",
		"PostToolUseFailure", "Notification", "PermissionRequest", "Stop", "StopFailure", "SubagentStart", "SubagentStop", "PreCompact"}
	if got := sortedKeys(hooks.Hooks); !reflect.DeepEqual(got, sorted(want)) {
		t.Errorf("Claude Code hooks = %v, want %v", got, sorted(want))
	}
	for name, entries := range hooks.Hooks {
		if len(entries) != 1 || len(entries[0].Hooks) != 1 || entries[0].Hooks[0].Type != "command" ||
			entries[0].Hooks[0].Command != bin+" hook --via claude" {
			t.Errorf("%s: %+v", name, entries)
		}
	}
	if m := hooks.Hooks["Notification"][0].Matcher; m != "permission_prompt|elicitation_dialog|elicitation_url_dialog" {
		t.Errorf("Notification matcher = %q", m)
	}

	cursor := renderCursor(home, "darwin")
	if got := sortedKeys(cursor); !reflect.DeepEqual(got, []string{".cursor-plugin/plugin.json", "hooks/hooks.json"}) {
		t.Errorf("Cursor plugin files = %v, want MIM-16's layout", got)
	}
	var cursorHooks struct {
		Version int
		Hooks   map[string][]struct{ Command string }
	}
	mustUnmarshal(t, cursor["hooks/hooks.json"], &cursorHooks)
	wantCursor := []string{"sessionStart", "sessionEnd", "beforeSubmitPrompt", "preToolUse", "postToolUse",
		"postToolUseFailure", "stop", "subagentStart", "subagentStop", "preCompact"}
	if cursorHooks.Version != 1 || !reflect.DeepEqual(sortedKeys(cursorHooks.Hooks), sorted(wantCursor)) {
		t.Errorf("Cursor hooks: version %d, %v", cursorHooks.Version, sortedKeys(cursorHooks.Hooks))
	}
	for name, entries := range cursorHooks.Hooks {
		if len(entries) != 1 || entries[0].Command != bin+" hook --via cursor" {
			t.Errorf("%s: %+v", name, entries)
		}
	}
}

func TestAPathWithASpaceIsQuoted(t *testing.T) {
	raw := renderCursor("/Users/Ada Lovelace", "darwin")["hooks/hooks.json"]
	var hooks struct {
		Hooks map[string][]struct{ Command string }
	}
	mustUnmarshal(t, raw, &hooks)
	path := strings.ReplaceAll(filepath.FromSlash("/Users/Ada Lovelace/.mimamori/bin/mima"), `\`, `\\`)
	if got := hooks.Hooks["stop"][0].Command; got != `"`+path+`" hook --via cursor` {
		t.Errorf("command = %s", got)
	}
}

// On Windows the hooks call mima with forward slashes, which both Git Bash and cmd read.
func TestAWindowsPathIsWrittenWithForwardSlashes(t *testing.T) {
	for path, want := range map[string]string{
		`C:\Users\ada\.mimamori\bin\mima.exe`:          `C:/Users/ada/.mimamori/bin/mima.exe`,
		`C:\Users\Ada Lovelace\.mimamori\bin\mima.exe`: `"C:/Users/Ada Lovelace/.mimamori/bin/mima.exe"`,
	} {
		if got := shellWord(path, "windows"); got != want {
			t.Errorf("shellWord(%s) = %s, want %s", path, got, want)
		}
	}
}

func TestInstallListsWhatItAddsAndWritesNothingOnNo(t *testing.T) {
	m := newMachine(t, "claude", "cursor")
	m.answer = false
	out := m.install(t, false)
	for _, want := range []string{"~/.mimamori/bin/mima", "~/.mimamori/plugin", "claude plugin marketplace add",
		"claude plugin install mimamori@mimamori", "~/.cursor/plugins/local/mimamori", "Nothing changed."} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(m.asked) != 1 || len(m.claude.calls) != 0 {
		t.Errorf("asked %v, ran %v", m.asked, m.claude.calls)
	}
	for _, path := range []string{BinPath(m.home, "darwin"), filepath.Join(m.home, ".mimamori", "plugin"),
		filepath.Join(m.home, ".cursor", "plugins"), filepath.Join(m.home, ".claude", "settings.json")} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s written after a no", path)
		}
	}
}

func TestInstallTwiceAddsNothingMore(t *testing.T) {
	m := newMachine(t, "claude", "cursor")
	m.install(t, false)

	marketplace := filepath.Join(m.home, ".mimamori", "plugin")
	wantCalls := [][]string{
		{"plugin", "marketplace", "add", marketplace, "--scope", "user"},
		{"plugin", "install", "mimamori@mimamori", "--scope", "user"},
	}
	if !reflect.DeepEqual(m.claude.calls, wantCalls) {
		t.Errorf("claude calls = %v", m.claude.calls)
	}
	if raw, err := os.ReadFile(BinPath(m.home, "darwin")); err != nil || string(raw) != "mima binary v1" {
		t.Errorf("binary not copied: %q %v", raw, err)
	}
	if info, err := os.Stat(BinPath(m.home, "darwin")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Errorf("binary not executable: %v", err)
	}
	assertTree(t, marketplace, renderClaude(m.home, "darwin"))
	assertTree(t, filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori"), renderCursor(m.home, "darwin"))

	m.asked = nil
	out := m.install(t, false)
	if !strings.Contains(out, "Nothing to add") || len(m.asked) != 0 || len(m.claude.calls) != 2 {
		t.Errorf("second run: asked %v, %d calls:\n%s", m.asked, len(m.claude.calls), out)
	}
}

func TestInstallTwiceWithAnOlderClaudeCodeAddsNothingMore(t *testing.T) {
	m := newMachine(t, "claude")
	m.claude.older = true
	m.install(t, true)
	if out := m.install(t, true); !strings.Contains(out, "Nothing to add") || len(m.claude.calls) != 2 {
		t.Errorf("second run ran %v:\n%s", m.claude.calls, out)
	}
	if got := Check(m.opts(false)); got[0].State != Installed {
		t.Errorf("Check = %+v", got)
	}
	m.claude.calls = nil
	m.uninstall(t, true)
	if len(m.claude.calls) != 2 || m.claude.calls[1][2] != "remove" {
		t.Errorf("uninstall ran %v", m.claude.calls)
	}
}

func TestInstallWithYesDoesNotAsk(t *testing.T) {
	m := newMachine(t, "cursor")
	m.install(t, true)
	if len(m.asked) != 0 {
		t.Errorf("asked %v despite --yes", m.asked)
	}
	assertTree(t, filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori"), renderCursor(m.home, "darwin"))
}

func TestInstallOffersOnlyTheToolsFound(t *testing.T) {
	m := newMachine(t, "cursor")
	m.answer = false
	out := m.install(t, false)
	if strings.Contains(out, "claude plugin") || strings.Contains(out, "settings.json") {
		t.Errorf("offered Claude Code on a machine without it:\n%s", out)
	}
	if !strings.Contains(out, "Claude Code: not found") {
		t.Errorf("does not say Claude Code is missing:\n%s", out)
	}
}

const userSettings = `{
  "theme": "dark",
  "enabledPlugins": { "other@market": true },
  "hooks": { "Stop": [{ "hooks": [{ "type": "command", "command": "say done" }] }] },
  "model": "opus"
}`

// Without the claude command: the two entries, a backup first, and every other key kept in its place.
func TestInstallWithoutClaudeWritesTheTwoSettingsEntries(t *testing.T) {
	m := newMachine(t, "claude-dir")
	settings := filepath.Join(m.home, ".claude", "settings.json")
	writeFile(t, settings, userSettings)
	m.install(t, true)

	backup := filepath.Join(m.home, ".claude", "settings.json.mimamori-20261207-120000.bak")
	if raw, err := os.ReadFile(backup); err != nil || string(raw) != userSettings {
		t.Errorf("backup: %v\n%s", err, raw)
	}
	got := readJSON(t, settings)
	if !reflect.DeepEqual(topKeys(t, settings), []string{"theme", "enabledPlugins", "hooks", "model", "extraKnownMarketplaces"}) {
		t.Errorf("keys = %v", topKeys(t, settings))
	}
	plugins := got["enabledPlugins"].(map[string]any)
	if plugins["other@market"] != true || plugins["mimamori@mimamori"] != true {
		t.Errorf("enabledPlugins = %v", plugins)
	}
	source := got["extraKnownMarketplaces"].(map[string]any)["mimamori"].(map[string]any)["source"].(map[string]any)
	if source["source"] != "directory" || source["path"] != filepath.Join(m.home, ".mimamori", "plugin") {
		t.Errorf("marketplace source = %v", source)
	}
	if got["model"] != "opus" || got["hooks"] == nil {
		t.Errorf("other settings changed: %v", got)
	}

	out := m.install(t, false)
	if !strings.Contains(out, "Nothing to add") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestInstallRefusesABrokenSettingsFile(t *testing.T) {
	m := newMachine(t, "claude-dir")
	settings := filepath.Join(m.home, ".claude", "settings.json")
	writeFile(t, settings, "{ not json")
	if err := Install(context.Background(), m.opts(true)); err == nil {
		t.Fatal("installed into a settings.json it cannot read")
	}
	if raw, _ := os.ReadFile(settings); string(raw) != "{ not json" {
		t.Errorf("settings.json changed: %s", raw)
	}
}

func TestInstallRefreshesWhatIsOutOfDate(t *testing.T) {
	m := newMachine(t, "claude", "editor", "codex", "gemini", "antigravity", "opencode")
	m.install(t, true)
	installed, _ := filepath.Glob(filepath.Join(m.home, ".cursor", "extensions", ExtensionID+"-*"))
	if len(installed) != 1 || os.Rename(installed[0], filepath.Join(filepath.Dir(installed[0]), ExtensionID+"-1.0.1")) != nil {
		t.Fatalf("extension folders: %v", installed)
	}
	writeFile(t, filepath.Join(m.home, ".mimamori", "plugin", "plugins", "mimamori", "hooks", "hooks.json"), "{}")
	writeFile(t, filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori", "hooks", "hooks.json"), "{}")
	writeFile(t, openCodePluginFile(m), openCodeMarker+" an older one\n")
	if err := os.WriteFile(m.exe, []byte("mima binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range Check(m.opts(false)) {
		if tool.State != OutOfDate {
			t.Errorf("%s: %s, want out of date", tool.Name, tool.State)
		}
	}
	m.claude.calls = nil
	out := m.install(t, true)
	if !strings.Contains(out, "Update") {
		t.Errorf("output:\n%s", out)
	}
	if !reflect.DeepEqual(m.claude.calls, [][]string{{"plugin", "update", "mimamori@mimamori", "--scope", "user"}}) {
		t.Errorf("claude calls = %v", m.claude.calls)
	}
	if raw, _ := os.ReadFile(BinPath(m.home, "darwin")); string(raw) != "mima binary v2" {
		t.Errorf("binary not replaced: %s", raw)
	}
	for _, tool := range Check(m.opts(false)) {
		if tool.State != Installed {
			t.Errorf("%s: %s after the refresh", tool.Name, tool.State)
		}
	}
}

func TestInstallFromTheInstalledBinaryCopiesNothing(t *testing.T) {
	m := newMachine(t, "cursor")
	m.install(t, true)
	m.exe = BinPath(m.home, "darwin")
	m.answer = false
	if out := m.install(t, false); !strings.Contains(out, "Nothing to add") {
		t.Errorf("output:\n%s", out)
	}
}

func TestCheckReadsEachTool(t *testing.T) {
	m := newMachine(t, "cursor")
	got := Check(m.opts(false))
	if len(got) != 7 || got[6].State != NotFound || got[0].State != NotFound || got[1].State != Missing || got[2].State != NotFound || got[3].State != NotFound ||
		got[4].State != NotFound || got[5].State != NotFound {
		t.Errorf("before: %+v", got)
	}
	m.install(t, true)
	if got := Check(m.opts(false)); got[1].State != Installed {
		t.Errorf("after: %+v", got)
	}
}

func TestUninstallRemovesOnlyMimamorisEntries(t *testing.T) {
	m := newMachine(t, "claude", "cursor")
	m.install(t, true)
	other := filepath.Join(m.home, ".cursor", "plugins", "local", "other")
	writeFile(t, filepath.Join(other, "hooks", "hooks.json"), `{"version":1}`)
	writeFile(t, filepath.Join(m.home, ".mimamori", "credentials.json"), `{"api":"x","token":"y"}`)

	m.answer = false
	m.uninstall(t, false)
	if _, err := os.Stat(filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori")); err != nil {
		t.Error("removed after a no")
	}

	m.claude.calls = nil
	m.uninstall(t, true)
	want := [][]string{
		{"plugin", "uninstall", "mimamori@mimamori", "--scope", "user"},
		{"plugin", "marketplace", "remove", "mimamori"},
	}
	if !reflect.DeepEqual(m.claude.calls, want) {
		t.Errorf("claude calls = %v", m.claude.calls)
	}
	for _, gone := range []string{filepath.Join(m.home, ".mimamori", "plugin"), filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori")} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s still there", gone)
		}
	}
	for _, kept := range []string{other, BinPath(m.home, "darwin"), filepath.Join(m.home, ".mimamori", "credentials.json")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s removed", kept)
		}
	}
	if out := m.uninstall(t, false); !strings.Contains(out, "Nothing to remove") {
		t.Errorf("second run:\n%s", out)
	}
}

func TestUninstallWithoutClaudeLeavesTheSettingsAsTheyWere(t *testing.T) {
	m := newMachine(t, "claude-dir")
	settings := filepath.Join(m.home, ".claude", "settings.json")
	writeFile(t, settings, userSettings)
	m.install(t, true)
	m.uninstall(t, true)

	var want, got bytes.Buffer
	_ = json.Compact(&want, []byte(userSettings))
	raw, _ := os.ReadFile(settings)
	_ = json.Compact(&got, raw)
	if got.String() != want.String() {
		t.Errorf("settings.json after install and uninstall:\n%s\nwant\n%s", got.String(), want.String())
	}
	if len(m.claude.calls) != 0 {
		t.Errorf("ran claude: %v", m.claude.calls)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	s := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		mustUnmarshal(t, raw, &s)
	}
	return s
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	raw, _ := json.MarshalIndent(v, "", "  ")
	writeFile(t, path, string(raw))
}

func mustUnmarshal(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%v:\n%s", err, raw)
	}
}

// topKeys lists a JSON file's top-level keys in their order.
func topKeys(t *testing.T, path string) []string {
	t.Helper()
	raw, _ := os.ReadFile(path)
	var doc object
	mustUnmarshal(t, raw, &doc)
	return doc.keys
}

func assertTree(t *testing.T, dir string, want map[string][]byte) {
	t.Helper()
	for path, content := range want {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("%s/%s differs: %v", dir, path, err)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return sorted(keys)
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// MIM-52: after a self-update, the plugins already installed follow the new mima, without a question.
func TestRefreshUpdatesTheInstalledPluginsWithoutAsking(t *testing.T) {
	m := newMachine(t, "claude", "editor", "codex", "gemini", "antigravity", "opencode")
	m.install(t, true)
	installed, _ := filepath.Glob(filepath.Join(m.home, ".cursor", "extensions", ExtensionID+"-*"))
	if len(installed) != 1 || os.Rename(installed[0], filepath.Join(filepath.Dir(installed[0]), ExtensionID+"-1.0.1")) != nil {
		t.Fatalf("extension folders: %v", installed)
	}
	writeFile(t, filepath.Join(m.home, ".mimamori", "plugin", "plugins", "mimamori", "hooks", "hooks.json"), "{}")
	writeFile(t, filepath.Join(m.home, ".cursor", "plugins", "local", "mimamori", "hooks", "hooks.json"), "{}")
	writeFile(t, openCodePluginFile(m), openCodeMarker+" an older one\n")
	// An older mima followed fewer Codex events.
	writeFile(t, filepath.Join(m.home, ".codex", "hooks.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/old/mima hook --via codex"}]}]}}`)
	// And fewer Gemini CLI events.
	writeFile(t, filepath.Join(m.home, ".gemini", "settings.json"), `{"theme":"Dracula","hooks":{"AfterAgent":[{"hooks":[{"type":"command","command":"/old/mima hook --via gemini"}]}]}}`)
	// And fewer Antigravity events.
	writeFile(t, filepath.Join(m.home, ".gemini", "config", "hooks.json"), `{"mimamori":{"Stop":[{"type":"command","command":"/old/mima hook --via antigravity"}]}}`)
	if err := os.WriteFile(m.exe, []byte("mima binary v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.claude.calls, m.editor.calls, m.asked = nil, nil, nil
	refreshed, err := Refresh(context.Background(), m.opts(false))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(refreshed, []string{ClaudeCode, Cursor, EditorExtension, Codex, Gemini, Antigravity, OpenCode}) {
		t.Errorf("refreshed = %v", refreshed)
	}
	if len(m.asked) != 0 {
		t.Errorf("asked %v", m.asked)
	}
	if !reflect.DeepEqual(m.claude.calls, [][]string{{"plugin", "update", "mimamori@mimamori", "--scope", "user"}}) {
		t.Errorf("claude calls = %v", m.claude.calls)
	}
	if len(m.editor.calls) != 1 || m.editor.calls[0][0] != "--install-extension" {
		t.Errorf("editor calls = %v", m.editor.calls)
	}
	if raw, _ := os.ReadFile(BinPath(m.home, "darwin")); string(raw) != "mima binary v2" {
		t.Errorf("binary not replaced: %s", raw)
	}
	for _, tool := range Check(m.opts(false)) {
		if tool.State != Installed {
			t.Errorf("%s: %s after the refresh", tool.Name, tool.State)
		}
	}
}

func TestRefreshNeverAddsAMissingPlugin(t *testing.T) {
	m := newMachine(t, "claude", "cursor")
	// Nothing installed yet: the tools are there, Mimamori's plugins are not, and neither is the hooks' binary.
	refreshed, err := Refresh(context.Background(), m.opts(false))
	if err != nil || len(refreshed) != 0 || len(m.claude.calls) != 0 {
		t.Fatalf("refreshed %v, calls %v, err %v", refreshed, m.claude.calls, err)
	}
	for _, dir := range []string{filepath.Join(m.home, ".mimamori"), filepath.Join(m.home, ".cursor", "plugins")} {
		if exists(dir) {
			t.Errorf("%s was written", dir)
		}
	}
}

func TestRefreshChangesNothingWhenUpToDate(t *testing.T) {
	m := newMachine(t, "claude", "cursor")
	m.install(t, true)
	m.claude.calls = nil
	refreshed, err := Refresh(context.Background(), m.opts(false))
	if err != nil || len(refreshed) != 0 || len(m.claude.calls) != 0 {
		t.Errorf("refreshed %v, calls %v, err %v", refreshed, m.claude.calls, err)
	}
}
