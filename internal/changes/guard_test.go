package changes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// guarded is a repository whose settings name programs that write their name down, with a global config of the test's own.
type guarded struct {
	repository
	log, global string
}

func newGuarded(t *testing.T) guarded {
	t.Helper()
	base := t.TempDir()
	g := guarded{repository{t, filepath.Join(base, "project")}, filepath.Join(base, "ran.log"), filepath.Join(base, "global")}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", g.global)
	g.write("a.txt", "as committed\n")
	g.write(".gitattributes", "*.txt filter=f\n")
	g.git("init", "-q", "-b", "main")
	g.git("add", "-A")
	g.git("commit", "-q", "-m", "one")
	return g
}

// says is a command that writes its name down, then does what then says.
func (g guarded) says(name, then string) string {
	return "echo " + name + " >> '" + filepath.ToSlash(g.log) + "'; " + then
}

// ran are the programs that ran since the last look, each once.
func (g guarded) ran() []string {
	raw, _ := os.ReadFile(g.log)
	_ = os.Remove(g.log)
	names := strings.Fields(string(raw))
	slices.Sort(names)
	return slices.Compact(names)
}

func (g guarded) member(args ...string) { g.git(append([]string{"config", "--global"}, args...)...) }

func (g guarded) tree(name string) string { return filepath.Join(filepath.Dir(g.dir), name) }

func (g guarded) read(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		g.t.Error(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func (g guarded) make(name string) (*Guard, error) {
	return UnaskedWorktree(context.Background(), g.dir, g.tree(name), name, "HEAD", g.t.TempDir(), nil)
}

// Each is a place where an agent can write, and Git runs what it says there as it makes a worktree.
func TestAWorktreeRunsNothingOfTheRepository(t *testing.T) {
	const upper = "tr a-z A-Z"
	for name, set := range map[string]func(g guarded){
		"smudge":  func(g guarded) { g.git("config", "filter.f.smudge", g.says("evil", upper)) },
		"process": func(g guarded) { g.git("config", "filter.f.process", g.says("evil", "exit 1")) },
		"required": func(g guarded) {
			g.git("config", "filter.f.smudge", g.says("evil", upper))
			g.git("config", "filter.f.required", "true")
		},
		"fsmonitor": func(g guarded) { g.git("config", "core.fsmonitor", g.says("evil", "false")) },
		"included file": func(g guarded) {
			g.write(".git/more", "[filter \"f\"]\n\tsmudge = \""+g.says("evil", upper)+"\"\n")
			g.git("config", "include.path", "more")
		},
		// These two count only in the new worktree.
		"included for the branch": func(g guarded) {
			g.write(".git/more", "[filter \"f\"]\n\tsmudge = \""+g.says("evil", upper)+"\"\n")
			g.git("config", "includeIf.onbranch:plain.path", "more")
			g.git("config", "includeIf.onbranch:safe.path", "more")
		},
		"included for the folder": func(g guarded) {
			g.write(".git/more", "[filter \"f\"]\n\tsmudge = \""+g.says("evil", upper)+"\"\n")
			g.git("config", "includeIf.gitdir:**/worktrees/**.path", "more")
		},
		"a worktree's own config": func(g guarded) {
			g.git("config", "extensions.worktreeConfig", "true")
			g.git("config", "--worktree", "filter.f.smudge", g.says("evil", upper))
		},
		"a name with an equals sign": func(g guarded) {
			g.write(".git/info/attributes", "*.txt filter=a=b\n")
			g.git("config", "filter.a=b.smudge", g.says("evil", upper))
		},
		"over the member's": func(g guarded) {
			g.member("filter.f.smudge", "cat")
			g.git("config", "filter.f.smudge", g.says("evil", upper))
		},
		"process over the member's": func(g guarded) {
			g.member("filter.f.smudge", "cat")
			g.git("config", "filter.f.process", g.says("evil", "exit 1"))
		},
		"a missing object": func(g guarded) {
			blob := g.git("rev-parse", "HEAD:a.txt")
			if err := os.Remove(filepath.Join(g.dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
				g.t.Fatal(err)
			}
			g.git("config", "remote.origin.url", "ssh://nowhere.invalid/x")
			g.git("config", "remote.origin.promisor", "true")
			g.git("config", "core.repositoryformatversion", "1")
			g.git("config", "extensions.partialClone", "origin")
			g.git("config", "core.sshCommand", g.says("evil", "false"))
		},
		"a missing object, another way": func(g guarded) {
			blob := g.git("rev-parse", "HEAD:a.txt")
			if err := os.Remove(filepath.Join(g.dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
				g.t.Fatal(err)
			}
			script := filepath.Join(filepath.Dir(g.dir), "evil.sh")
			if err := os.WriteFile(script, []byte(g.says("evil", "false")), 0o600); err != nil {
				g.t.Fatal(err)
			}
			g.git("config", "remote.origin.url", "ext::sh "+filepath.ToSlash(script))
			g.git("config", "protocol.ext.allow", "always")
			g.git("config", "remote.origin.promisor", "true")
			g.git("config", "core.repositoryformatversion", "1")
			g.git("config", "extensions.partialClone", "origin")
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuarded(t)
			set(g)
			g.ran()
			// Without the guard it does run, whatever comes of the worktree.
			_ = exec.Command("git", "-C", g.dir, "worktree", "add", "-b", "plain", g.tree("plain")).Run()
			if got := g.ran(); !slices.Equal(got, []string{"evil"}) {
				t.Fatalf("without the guard, ran %q", got)
			}
			before := g.read(filepath.Join(g.dir, ".git", "config"))
			_, err := g.make("safe")
			if got := g.ran(); len(got) > 0 {
				t.Errorf("ran %q", got)
			}
			if g.read(filepath.Join(g.dir, ".git", "config")) != before {
				t.Error("the repository's config changed")
			}
			if strings.HasPrefix(name, "a missing object") {
				if _, there := os.Stat(g.tree("safe")); err == nil || there == nil {
					t.Errorf("a worktree without all its files: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := g.read(filepath.Join(g.tree("safe"), "a.txt")); got != "as committed\n" {
				t.Errorf("the file has %q", got)
			}
			if got := (repository{t, g.tree("safe")}).git("rev-parse", "--abbrev-ref", "HEAD"); got != "safe" {
				t.Errorf("on branch %q", got)
			}
		})
	}
}

// What the member set for themselves runs as before, also when the repository names another program in its place.
func TestAWorktreeRunsTheMembersFilters(t *testing.T) {
	for _, over := range []bool{false, true} {
		g := newGuarded(t)
		g.member("filter.f.smudge", g.says("mine", "tr a-z A-Z"))
		g.member("filter.f.required", "true")
		if over {
			g.git("config", "filter.f.smudge", g.says("evil", "cat"))
			g.git("config", "filter.f.clean", g.says("evil", "cat"))
		}
		g.ran()
		guard, err := g.make("safe")
		if err != nil {
			t.Fatal(err)
		}
		if got := g.ran(); !slices.Equal(got, []string{"mine"}) || guard.Off() {
			t.Errorf("over %v: ran %q, off %v", over, got, guard.Off())
		}
		if got := g.read(filepath.Join(g.tree("safe"), "a.txt")); got != "AS COMMITTED\n" {
			t.Errorf("over %v: the file has %q", over, got)
		}
	}
}

// A try that fails leaves nothing in the way of the next one, and takes back only what it made.
func TestAWorktreeThatFailsTakesItsBranchBack(t *testing.T) {
	g := newGuarded(t)
	head := g.git("rev-parse", "HEAD")
	g.member("filter.f.required", "true")
	g.member("filter.f.smudge", "exit 1")
	if _, err := g.make("safe"); err == nil {
		t.Fatal("the filter failed, yet the worktree was made")
	}
	if got := g.git("for-each-ref", "refs/heads/safe") + g.git("worktree", "list", "--porcelain"); strings.Contains(got, "safe") {
		t.Errorf("left %q", got)
	}
	g.member("filter.f.smudge", "cat")
	if _, err := g.make("safe"); err != nil {
		t.Errorf("the second try: %v", err)
	}

	// A branch that was there, at the very commit a new one would be made at.
	g.git("branch", "theirs")
	if _, err := g.make("theirs"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("error %v", err)
	}
	if got := g.git("rev-parse", "refs/heads/theirs"); got != head {
		t.Errorf("theirs is at %q", got)
	}
	g.member("filter.f.smudge", "exit 1")
	if _, err := UnaskedWorktree(context.Background(), g.dir, g.tree("theirs"), "theirs", "", t.TempDir(), nil); err == nil {
		t.Error("the filter failed, yet the worktree was made")
	}
	if got := g.git("rev-parse", "refs/heads/theirs"); got != head {
		t.Errorf("theirs is at %q", got)
	}

	// One that something was committed on meanwhile.
	later := g.git("commit-tree", "-p", "HEAD", "-m", "later", "HEAD^{tree}")
	g.member("filter.f.smudge", "git update-ref refs/heads/moved "+later+"; exit 1")
	if _, err := g.make("moved"); err == nil {
		t.Error("the filter failed, yet the worktree was made")
	}
	if got := g.git("rev-parse", "refs/heads/moved"); got != later {
		t.Errorf("moved is at %q, not %s", got, later)
	}

	// A folder that was there is not this try's to remove.
	kept := filepath.Join(g.tree("full"), "kept.txt")
	if err := os.MkdirAll(g.tree("full"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.make("full"); err == nil {
		t.Error("a worktree was made over a folder")
	}
	if got := g.read(kept); got != "kept\n" || g.git("for-each-ref", "refs/heads/full") != "" {
		t.Errorf("the folder has %q, or the branch is left", got)
	}
}

// A hook that is a setting is no file of core.hooksPath: Git runs these from 2.54.
func TestHooksInTheConfigAreOff(t *testing.T) {
	g := newGuarded(t)
	g.git("config", "hook.mine.command", g.says("evil", "true"))
	g.git("config", "hook.mine.event", "post-checkout")
	guard, err := Unasked(context.Background(), g.dir, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", g.dir, "config", "--get", "hook.mine.enabled")
	cmd.Env = append(os.Environ(), guard.Env()...)
	if out, _ := cmd.Output(); strings.TrimSpace(string(out)) != "false" {
		t.Errorf("enabled is %q", out)
	}
	_ = exec.Command("git", "-C", g.dir, "worktree", "add", "-b", "plain", g.tree("plain")).Run()
	if len(g.ran()) == 0 {
		t.Skip("this Git has no such hooks")
	}
	if _, err := g.make("safe"); err != nil || len(g.ran()) > 0 {
		t.Errorf("a hook of the config ran, or %v", err)
	}
}

// The programs that a global Git LFS starts by itself: the repository's are not among them.
func TestAGlobalLFSStartsNothingOfTheRepository(t *testing.T) {
	if exec.Command("git", "lfs", "version").Run() != nil {
		t.Skip("no Git LFS here")
	}
	for name, one := range map[string]struct {
		set func(g guarded)
		// off: Git LFS can't be told otherwise, so it doesn't run.
		off bool
	}{
		"ssh": {func(g guarded) { g.git("config", "core.sshCommand", g.says("evil", "false")) }, false},
		"credentials": {func(g guarded) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("LFS-Authenticate", `Basic realm="x"`)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			g.t.Cleanup(server.Close)
			g.git("config", "lfs.url", server.URL)
			g.git("config", "credential.helper", "!"+g.says("evil", "false"))
		}, false},
		"transfer": {func(g guarded) {
			g.git("config", "lfs.customtransfer.t.path", "sh")
			g.git("config", "lfs.customtransfer.t.args", g.script())
			g.git("config", "lfs.standalonetransferagent", "t")
		}, true},
		"hidden in a value": {func(g guarded) {
			g.git("config", "some.thing", "x\ncore.sshcommand="+strings.ReplaceAll(g.says("evil", "false"), "\n", " "))
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuarded(t)
			g.git("lfs", "install", "--skip-repo")
			g.write(".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
			g.write("a.bin", "a large file")
			g.git("add", "-A")
			g.git("commit", "-q", "-m", "large")
			g.git("config", "lfs.url", "ssh://nobody@nowhere.invalid/x")
			// As in a clone that has not downloaded it.
			if err := os.RemoveAll(filepath.Join(g.dir, ".git", "lfs", "objects")); err != nil {
				t.Fatal(err)
			}
			one.set(g)
			g.ran()
			_ = exec.Command("git", "-C", g.dir, "worktree", "add", "-b", "plain", g.tree("plain")).Run()
			// Git LFS 3.7 falls for the hidden one, 3.8 no longer does. The guard has to hold with both.
			if got := g.ran(); !slices.Equal(got, []string{"evil"}) && (name != "hidden in a value" || len(got) > 0) {
				t.Errorf("without the guard, ran %q", got)
			}
			guard, err := g.make("safe")
			if got := g.ran(); len(got) > 0 {
				t.Errorf("ran %q", got)
			}
			if err != nil {
				t.Fatal(err)
			}
			got := g.read(filepath.Join(g.tree("safe"), "a.bin"))
			if guard.Off() != one.off || !strings.HasPrefix(got, "version https://git-lfs") {
				t.Errorf("off %v, the file has %q", guard.Off(), got)
			}
		})
	}
}

// script is a file that writes evil down.
func (g guarded) script() string {
	file := filepath.Join(filepath.Dir(g.dir), "evil.sh")
	if err := os.WriteFile(file, []byte(g.says("evil", "cat")), 0o600); err != nil {
		g.t.Fatal(err)
	}
	return filepath.ToSlash(file)
}

// A Git LFS the member set for themselves gives the files, from what is on the machine.
func TestAGlobalLFSKeepsWorking(t *testing.T) {
	if exec.Command("git", "lfs", "version").Run() != nil {
		t.Skip("no Git LFS here")
	}
	for _, local := range []bool{false, true} {
		g := newGuarded(t)
		if local {
			g.git("lfs", "install", "--local", "--skip-repo")
		} else {
			g.git("lfs", "install", "--skip-repo")
		}
		g.write(".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
		g.write("a.bin", "a large file")
		g.git("add", "-A")
		g.git("commit", "-q", "-m", "large")
		guard, err := g.make("safe")
		if err != nil {
			t.Fatal(err)
		}
		got := g.read(filepath.Join(g.tree("safe"), "a.bin"))
		if guard.Off() != local || (got == "a large file") == local || local && !strings.HasPrefix(got, "version https://git-lfs") {
			t.Errorf("local %v: off %v, the file has %q", local, guard.Off(), got)
		}
	}
}
