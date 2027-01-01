package install

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openCodePluginFile(m *testMachine) string {
	return filepath.Join(m.home, ".config", "opencode", "plugins", "mimamori.js")
}

func openCodeCheck(m *testMachine) Tool {
	for _, tool := range Check(m.opts(false)) {
		if tool.Name == OpenCode {
			return tool
		}
	}
	return Tool{}
}

// The member's own files, which install and uninstall leave byte for byte.
func memberOpenCodeFiles(t *testing.T, m *testMachine) map[string]string {
	t.Helper()
	dir := filepath.Join(m.home, ".config", "opencode")
	files := map[string]string{
		filepath.Join(dir, "opencode.jsonc"):        "{ // mine\r\n}\r\n",
		filepath.Join(dir, "package.json"):          `{"dependencies":{}}`,
		filepath.Join(dir, "plugins", "notify.js"):  "export const Notify = async () => ({})\n",
		filepath.Join(dir, "plugin", "mimamori.js"): "// the member's own, in the other folder\n",
	}
	for path, raw := range files {
		writeFile(t, path, raw)
	}
	return files
}

func unchanged(t *testing.T, files map[string]string) {
	t.Helper()
	for path, want := range files {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s changed: %q %v", path, got, err)
		}
	}
}

func TestInstallWritesOpenCodesPluginOnceAndUninstallRemovesOnlyIt(t *testing.T) {
	m := newMachine(t, "opencode")
	mine := memberOpenCodeFiles(t, m)
	out := m.install(t, true)
	if !strings.Contains(out, "Write the OpenCode plugin ~/.config/opencode/plugins/mimamori.js") || !strings.Contains(out, "OpenCode: restart it") {
		t.Errorf("output:\n%s", out)
	}
	raw, err := os.ReadFile(openCodePluginFile(m))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(openCodeMarker)) || bytes.Contains(raw, []byte("__MIMA__")) ||
		!bytes.Contains(raw, []byte("const MIMA = "+quoted(BinPath(m.home, "darwin")))) {
		t.Errorf("plugin:\n%s", raw)
	}
	if state := openCodeCheck(m); state.State != Installed {
		t.Errorf("check: %+v", state)
	}
	if out := m.install(t, false); !strings.Contains(out, "Nothing to add") {
		t.Errorf("second run:\n%s", out)
	}
	unchanged(t, mine)
	m.uninstall(t, true)
	if exists(openCodePluginFile(m)) {
		t.Error("plugin left behind")
	}
	unchanged(t, mine)
}

func TestOpenCodeAPluginThatIsNotMimasIsNeverWrittenOrRemoved(t *testing.T) {
	m := newMachine(t, "opencode")
	writeFile(t, openCodePluginFile(m), "export const Mine = async () => ({})\n")
	mine := map[string]string{openCodePluginFile(m): "export const Mine = async () => ({})\n"}
	out := m.install(t, true)
	if !strings.Contains(out, "is not Mimamori's: left as it is") {
		t.Errorf("output:\n%s", out)
	}
	unchanged(t, mine)
	if state := openCodeCheck(m); state.State != Missing {
		t.Errorf("check: %+v", state)
	}
	if _, err := Refresh(context.Background(), m.opts(false)); err != nil {
		t.Fatal(err)
	}
	m.uninstall(t, true)
	unchanged(t, mine)
}

func TestOpenCodesOlderPluginIsReplaced(t *testing.T) {
	m := newMachine(t, "opencode")
	m.install(t, true)
	writeFile(t, openCodePluginFile(m), openCodeMarker+" an older one\n")
	if state := openCodeCheck(m); state.State != OutOfDate {
		t.Errorf("check: %+v", state)
	}
	refreshed, err := Refresh(context.Background(), m.opts(false))
	if err != nil || len(refreshed) != 1 || refreshed[0] != OpenCode {
		t.Fatalf("refreshed %v %v", refreshed, err)
	}
	if state := openCodeCheck(m); state.State != Installed {
		t.Errorf("check after: %+v", state)
	}
}

func TestOpenCodeFollowsXDGConfigHomeAndIsFoundByItsCommand(t *testing.T) {
	m := newMachine(t)
	if state := openCodeCheck(m); state.State != NotFound {
		t.Errorf("check: %+v", state)
	}
	xdg := t.TempDir()
	opts := m.opts(true)
	opts.Getenv = func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	}
	opts.LookPath = func(name string) (string, error) {
		if name == "opencode" {
			return "/usr/local/bin/opencode", nil
		}
		return "", os.ErrNotExist
	}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(xdg, "opencode", "plugins", "mimamori.js")) || exists(openCodePluginFile(m)) {
		t.Error("plugin not written under XDG_CONFIG_HOME")
	}
}

// The plugin is made for version 1 (decision 0106 as amended): on a version 2, nothing is added, and a plugin of mima's
// that is there stays as it is.
func TestOpenCode2GetsNoPlugin(t *testing.T) {
	for _, old := range []string{"", openCodeMarker + " an older one\n"} {
		m := newMachine(t, "opencode")
		if old != "" {
			writeFile(t, openCodePluginFile(m), old)
		}
		opts := m.opts(true)
		opts.LookPath = func(name string) (string, error) {
			if name == "opencode" {
				return "/usr/local/bin/opencode", nil
			}
			return "", os.ErrNotExist
		}
		said := "opencode v2.7.0\n"
		opts.Run = func(_ context.Context, _, name string, args ...string) ([]byte, error) {
			if name != "/usr/local/bin/opencode" || strings.Join(args, " ") != "--version" {
				t.Errorf("ran %s %v", name, args)
			}
			return []byte(said), nil
		}
		state := func() State {
			for _, tool := range Check(opts) {
				if tool.Name == OpenCode {
					return tool.State
				}
			}
			return ""
		}
		if err := Install(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
		refreshed, err := Refresh(context.Background(), opts)
		if got, _ := os.ReadFile(openCodePluginFile(m)); string(got) != old || err != nil || len(refreshed) > 0 || state() != NotShown {
			t.Errorf("plugin %q, refreshed %v %v, state %s", got, refreshed, err, state())
		}
		if out := m.out.String(); !strings.Contains(out, "the live view doesn't show OpenCode 2 yet") {
			t.Errorf("output:\n%s", out)
		}
		// Back on version 1, it is installed as before, and removed from any.
		said = "1.19.6\n"
		if err := Install(context.Background(), opts); err != nil || state() != Installed {
			t.Errorf("state %s %v", state(), err)
		}
		said = "opencode v10.0.1\n"
		if err := Uninstall(context.Background(), opts); err != nil || exists(openCodePluginFile(m)) {
			t.Errorf("not removed: %v", err)
		}
	}
}

func quoted(path string) string {
	raw, _ := json.Marshal(path)
	return string(raw)
}
