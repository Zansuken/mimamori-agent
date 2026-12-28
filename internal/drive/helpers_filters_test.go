package drive

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// ownConfig gives the test a global Git config of its own.
func ownConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "global"))
}

// A filter an agent could have written runs neither when the helper's worktree is made, nor when it is made again, and
// what it covers is left out of the commit, which the lead is told.
func TestHelperFilters(t *testing.T) {
	ownConfig(t)
	l := newLed(t)
	lead, log := l.tree(id), filepath.ToSlash(filepath.Join(t.TempDir(), "smudged"))
	for name, text := range map[string]string{".gitattributes": "edited.txt filter=f\n", "edited.txt": "AS COMMITTED\n"} {
		if err := os.WriteFile(filepath.Join(lead, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l.git(lead, "add", "-A")
	l.git(lead, "commit", "-q", "-m", "lead")
	l.git(l.folder, "config", "filter.f.smudge", "echo ran >> '"+log+"'; tr A-Z a-z")
	l.git(l.folder, "config", "filter.f.clean", "tr a-z A-Z")
	l.git(l.folder, "config", "filter.f.required", "true")
	key := l.works("accept-all")
	if got := l.starts(key, otherID, 1, "claude-code", "edit the parser", "accept-all"); got.Failed {
		t.Fatalf("reply %+v", got)
	}
	l.until("a result", func() bool { return len(l.state(id).Results) == 1 })
	tree := l.tree(otherID)
	if raw, _ := os.ReadFile(filepath.Join(tree, "edited.txt")); !strings.HasPrefix(string(raw), "AS COMMITTED\n") {
		t.Errorf("the file has %q", raw)
	}
	if got := l.git(tree, "log", "-1", "--format=%s"); got != "lead" {
		t.Errorf("commit %q", got)
	}
	r := l.state(id).Results[0]
	if !r.Loose || !r.Filtered || !strings.Contains(r.report("x"), "Git filter") {
		t.Errorf("result %+v", r)
	}
	l.until("the helper to be idle", func() bool { return !l.busy(otherID) })
	l.quiet(otherID)
	l.git(l.folder, "worktree", "remove", "--force", tree)
	if failure := l.m.restore(otherID, l.state(otherID)); failure != "" {
		t.Fatal(failure)
	}
	if raw, _ := os.ReadFile(filepath.Join(tree, "edited.txt")); string(raw) != "AS COMMITTED\n" {
		t.Errorf("made again, the file has %q", raw)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("the repository's filter ran")
	}
	// Its branch was there before: a try that fails leaves it, and the next one works.
	l.git(l.folder, "worktree", "remove", "--force", tree)
	head := l.git(l.folder, "rev-parse", "mimamori/"+otherID[:8])
	l.git(l.folder, "config", "--global", "filter.f.smudge", "exit 1")
	l.git(l.folder, "config", "--global", "filter.f.required", "true")
	if failure := l.m.restore(otherID, l.state(otherID)); failure == "" {
		t.Error("a filter of the member's failed, yet the worktree was made")
	}
	if got := l.git(l.folder, "rev-parse", "mimamori/"+otherID[:8]); got != head {
		t.Errorf("the branch is at %s, not %s", got, head)
	}
	l.git(l.folder, "config", "--global", "--remove-section", "filter.f")
	if failure := l.m.restore(otherID, l.state(otherID)); failure != "" {
		t.Error(failure)
	}
	l.m.Stop(id)
}

// A filter that waits ends with the time its command has, and so does what it started. No half-made worktree is left.
func TestAFilterThatWaitsEnds(t *testing.T) {
	for _, which := range []string{"smudge", "clean"} {
		t.Run(which, func(t *testing.T) {
			ownConfig(t)
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			l := &led{newSetup(t)}
			l.repo()
			for name, text := range map[string]string{".gitattributes": "*.txt filter=f\n", "a.txt": "a\n"} {
				if err := os.WriteFile(filepath.Join(l.folder, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			l.git(l.folder, "add", "-A")
			l.git(l.folder, "commit", "-q", "-m", "one")
			pid := filepath.Join(t.TempDir(), "pid")
			t.Setenv("MIMA_FAKE_PID", pid)
			l.git(l.folder, "config", "--global", "filter.f."+which, "MIMA_FAKE_ROLE=sleeper '"+filepath.ToSlash(self)+"'")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			began, tree := time.Now(), filepath.Join(t.TempDir(), "tree")
			if which == "smudge" {
				_, err := changes.UnaskedWorktree(ctx, l.folder, tree, "helper", "HEAD", t.TempDir(), runWhole)
				if err == nil || !strings.Contains(err.Error(), "too long") {
					t.Errorf("error %v", err)
				}
				if _, err := os.Stat(tree); err == nil {
					t.Error("a worktree without its files is left")
				}
				if changes.HasBranch(context.Background(), l.folder, "helper") {
					t.Error("its branch is left: a second try can't make it")
				}
			} else {
				guard, err := changes.Unasked(ctx, l.folder, t.TempDir(), runWhole)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(l.folder, "a.txt"), []byte("changed\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, failure := ship.CommitUnasked(ctx, l.folder, "", "Made", guard); failure == nil || !strings.Contains(failure.Detail, "too long") {
					t.Errorf("failure %+v", failure)
				}
			}
			if took := time.Since(began); took > 20*time.Second {
				t.Errorf("it took %s", took)
			}
			raw, _ := os.ReadFile(pid)
			started, _ := strconv.Atoi(string(raw))
			if started == 0 {
				t.Fatal("the filter did not start")
			}
			l.until("the filter to end", func() bool { return !alive(started) })
		})
	}
}
