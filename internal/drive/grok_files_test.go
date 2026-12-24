package drive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// links are the kinds of link this machine can make: a symbolic link, and on Windows a junction, which Go does not
// follow as one.
func links(t *testing.T) map[string]func(target, name string) error {
	t.Helper()
	kinds := map[string]func(target, name string) error{}
	probe := t.TempDir()
	if os.Symlink(probe, filepath.Join(probe, "s")) == nil {
		kinds["symlink"] = os.Symlink
	}
	if runtime.GOOS == "windows" {
		junction := func(target, name string) error { return exec.Command("cmd", "/c", "mklink", "/J", name, target).Run() }
		if junction(probe, filepath.Join(probe, "j")) == nil {
			kinds["junction"] = junction
		}
	}
	if len(kinds) == 0 {
		t.Skip("this machine can make no link")
	}
	return kinds
}

func TestAnEditThroughALinkIsAskedFor(t *testing.T) {
	for kind, link := range links(t) {
		t.Run(kind, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(filepath.Join(dir, "settings"), 0o700))
			must(os.MkdirAll(filepath.Join(dir, "src", ".codex-like"), 0o700))
			must(os.WriteFile(filepath.Join(outside, "there.txt"), nil, 0o600))
			// A protected name that is itself the link, then a link into a protected folder, then links out.
			must(link(filepath.Join(dir, "settings"), filepath.Join(dir, ".grok")))
			must(os.MkdirAll(filepath.Join(dir, ".claude"), 0o700))
			must(link(filepath.Join(dir, ".claude"), filepath.Join(dir, "alias")))
			must(link(outside, filepath.Join(dir, "out")))
			must(os.MkdirAll(filepath.Join(outside, "gone"), 0o700))
			must(link(filepath.Join(outside, "gone"), filepath.Join(dir, "dangling")))
			must(os.Remove(filepath.Join(outside, "gone")))
			for _, file := range []string{
				".grok/config.toml", filepath.Join(dir, ".grok", "config.toml"), ".grok", "alias/settings.json",
				"out/there.txt", "out/new.txt", "out/new/deeper.txt", "dangling", "dangling/new.txt",
				"out/../new.txt",
			} {
				if inProject([]string{file}, dir) {
					t.Errorf("%s goes ahead unasked", file)
				}
			}
			for _, file := range []string{"a.txt", "settings/config.toml", "src/new/b.txt", filepath.Join(dir, "a.txt")} {
				if !inProject([]string{file}, dir) {
					t.Errorf("%s is asked for", file)
				}
			}
		})
	}
}

func TestTheGrokPluginIsWrittenWholeAndOnce(t *testing.T) {
	home := t.TempDir()
	dirs := make([]string, 24)
	var wait sync.WaitGroup
	for i := range dirs {
		wait.Add(1)
		go func() {
			defer wait.Done()
			dir, err := grokPlugin(home)
			if err != nil {
				t.Error(err)
				return
			}
			dirs[i] = dir
			// What a `grok` starting now reads.
			for _, file := range []string{".claude-plugin/plugin.json", "hooks/hooks.json"} {
				raw, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil || !json.Valid(raw) {
					t.Errorf("%s: %q %v", file, raw, err)
				}
			}
		}()
	}
	wait.Wait()
	for _, dir := range dirs {
		if dir != dirs[0] {
			t.Fatalf("two folders: %s and %s", dirs[0], dir)
		}
	}
	hooks := filepath.Join(dirs[0], "hooks", "hooks.json")
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(hooks, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := grokPlugin(home); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(hooks); err != nil || !info.ModTime().Equal(past) {
		t.Errorf("written again with nothing new: %v", err)
	}
	// What is not what it should be is written anew, and nothing is left beside it.
	if err := os.WriteFile(hooks, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := grokPlugin(home); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(hooks)
	left, _ := os.ReadDir(filepath.Dir(hooks))
	if !json.Valid(raw) || len(left) != 1 {
		t.Errorf("%q, %d files", raw, len(left))
	}
}

func TestGrokTurnsStartedTogetherAllRun(t *testing.T) {
	s := newGrokSetup(t)
	threads := []string{id, otherID, "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f"}
	for _, thread := range threads {
		s.m.StartAgent(AgentGrok, thread, "~/code/api", false, "reply please", "grok-4.7", "ask")
	}
	for _, thread := range threads {
		if last := lastOf(s.waitTurns(thread, 1)); last.Status != StatusDone {
			t.Errorf("%s: %s %s", thread, last.Status, *last.Error)
		}
	}
}
