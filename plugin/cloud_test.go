package plugin

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// The cloud plugin (MIM-57) lives outside Files: it is not written by mima install but published from the mirror's
// root, at ../.claude-plugin and ../cloud-plugin, for people to add to their claude.ai account.

type hooksFile struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func readHooks(t *testing.T, path string) hooksFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var h hooksFile
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return h
}

func cloudCommand(t *testing.T) string {
	t.Helper()
	h := readHooks(t, filepath.Join("..", "cloud-plugin", "hooks", "hooks.json"))
	return h.Hooks["Stop"][0].Hooks[0].Command
}

func TestCloudPluginHooksMatchTheLocalPlugin(t *testing.T) {
	local := readHooks(t, filepath.Join("claude", "plugins", "mimamori", "hooks", "hooks.json"))
	cloud := readHooks(t, filepath.Join("..", "cloud-plugin", "hooks", "hooks.json"))
	if len(local.Hooks) != len(cloud.Hooks) {
		t.Fatalf("cloud plugin has %d events, local %d", len(cloud.Hooks), len(local.Hooks))
	}
	want := cloudCommand(t)
	for event, groups := range local.Hooks {
		got, ok := cloud.Hooks[event]
		if !ok || len(got) != len(groups) {
			t.Fatalf("event %s: cloud plugin differs", event)
		}
		for i, group := range groups {
			if got[i].Matcher != group.Matcher {
				t.Errorf("event %s: matcher %q, want %q", event, got[i].Matcher, group.Matcher)
			}
			for _, hook := range got[i].Hooks {
				if hook.Type != "command" || hook.Command != want {
					t.Errorf("event %s: hook %q", event, hook.Command)
				}
			}
		}
	}
}

func TestCloudMarketplaceListsThePlugin(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", ".claude-plugin", "marketplace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(m.Plugins, func(p struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	}) bool {
		return p.Name == "mimamori-cloud"
	})
	if i < 0 {
		t.Fatal("marketplace does not list mimamori-cloud")
	}
	manifest := filepath.Join("..", filepath.FromSlash(m.Plugins[i].Source), ".claude-plugin", "plugin.json")
	raw, err = os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Name != "mimamori-cloud" {
		t.Fatalf("%s: name %q, %v", manifest, p.Name, err)
	}
}

// The hook must never break an agent (ironclad rule 2): on a computer, or where mima is missing, it does nothing,
// prints nothing and exits 0. Where both hold, it runs mima's hook.
func TestCloudHookCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cloud sessions run on Linux")
	}
	command := cloudCommand(t)
	withMima := t.TempDir()
	bin := filepath.Join(withMima, ".mimamori", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(withMima, "ran")
	script := "#!/bin/sh\necho \"$@\" > " + marker + "\n"
	if err := os.WriteFile(filepath.Join(bin, "mima"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		home   string
		remote string
		runs   bool
	}{
		{"computer", withMima, "", false},
		{"cloud without mima", t.TempDir(), "true", false},
		{"cloud with mima", withMima, "true", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(marker)
			cmd := exec.Command("sh", "-c", command)
			cmd.Env = []string{"HOME=" + tc.home, "PATH=/usr/bin:/bin"}
			if tc.remote != "" {
				cmd.Env = append(cmd.Env, "CLAUDE_CODE_REMOTE="+tc.remote)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || len(out) != 0 {
				t.Fatalf("exit %v, output %q", err, out)
			}
			got, readErr := os.ReadFile(marker)
			if tc.runs != (readErr == nil) {
				t.Fatalf("mima ran: %v, want %v", readErr == nil, tc.runs)
			}
			if tc.runs && string(got) != "hook --via claude\n" {
				t.Fatalf("mima got %q", got)
			}
		})
	}
}
