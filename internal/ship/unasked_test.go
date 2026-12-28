package ship

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
)

// evil is a command that says it ran, then does what then says.
func (p place) evil(then string) string {
	return "echo ran >> '" + filepath.ToSlash(p.log()) + "'; " + then
}

func (p place) log() string { return filepath.Join(p.fake, "ran.log") }

// ran says whether evil ran since the last look.
func (p place) ran() bool {
	_, err := os.Stat(p.log())
	_ = os.Remove(p.log())
	return err == nil
}

// unasked commits as for a helper.
func (p place) unasked() (*changes.Guard, *Failure) {
	p.t.Helper()
	guard, err := changes.Unasked(context.Background(), p.dir, p.t.TempDir(), nil)
	if err != nil {
		p.t.Fatal(err)
	}
	_, failure := CommitUnasked(context.Background(), p.dir, "", "Made", guard)
	return guard, failure
}

func (p place) script(then string) string {
	p.t.Helper()
	file := filepath.Join(p.fake, "evil.sh")
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"+p.evil(then)+"\n"), 0o755); err != nil {
		p.t.Fatal(err)
	}
	return filepath.ToSlash(file)
}

// inside makes a repository in this one, followed by it, with a file that changed since.
func (p place) inside() string {
	p.t.Helper()
	sub := filepath.Join(p.dir, "sub")
	p.git(p.dir, "init", "-q", "sub")
	p.put("sub/q.txt", "one\n")
	p.git(sub, "add", "-A")
	p.git(sub, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "sub")
	p.git(p.dir, "add", "sub")
	p.git(p.dir, "commit", "-q", "-m", "with sub")
	p.put("sub/q.txt", "two, longer\n")
	return sub
}

// Each is a place where an agent can write, and Git runs what it says there as it commits.
func TestCommitUnaskedRunsNothingOfTheRepository(t *testing.T) {
	for name, set := range map[string]func(p place){
		"clean": func(p place) {
			p.write(".gitattributes", "*.txt filter=f\n")
			p.git(p.dir, "config", "filter.f.clean", p.evil("cat"))
		},
		"required process": func(p place) {
			p.write(".gitattributes", "*.txt filter=f\n")
			p.git(p.dir, "config", "filter.f.process", p.evil("exit 1"))
			p.git(p.dir, "config", "filter.f.required", "true")
		},
		"fsmonitor": func(p place) { p.git(p.dir, "config", "core.fsmonitor", p.evil("false")) },
		"a diff": func(p place) {
			p.git(p.dir, "config", "diff.external", p.evil("true"))
			p.git(p.dir, "config", "diff.trustExitCode", "true")
		},
		"a diff of some files": func(p place) {
			p.put(".git/info/attributes", "*.txt diff=d\n")
			p.git(p.dir, "config", "diff.d.command", p.evil("true"))
			p.git(p.dir, "config", "diff.d.trustExitCode", "true")
		},
		"signature": func(p place) {
			p.git(p.dir, "config", "--global", "gpg.program", p.signer())
			p.git(p.dir, "config", "commit.gpgSign", "true")
			p.git(p.dir, "config", "gpg.program", p.script("exit 1"))
		},
		"signature, its other name": func(p place) {
			p.git(p.dir, "config", "--global", "gpg.program", p.signer())
			p.git(p.dir, "config", "commit.gpgSign", "true")
			p.git(p.dir, "config", "gpg.openpgp.program", p.script("exit 1"))
		},
		"clean-up": func(p place) {
			// More packs than the clean-up waits for, and an old object that nothing holds.
			p.git(p.dir, "repack", "-q", "-d")
			p.git(p.dir, "commit", "-q", "--allow-empty", "-m", "two")
			p.git(p.dir, "repack", "-q", "-d")
			p.write("lost.md", "lost")
			lost := p.git(p.dir, "hash-object", "-w", "lost.md")
			if err := os.Remove(filepath.Join(p.dir, "lost.md")); err != nil {
				p.t.Fatal(err)
			}
			old := time.Now().AddDate(0, -1, 0)
			if err := os.Chtimes(filepath.Join(p.dir, ".git", "objects", lost[:2], lost[2:]), old, old); err != nil {
				p.t.Fatal(err)
			}
			p.git(p.dir, "config", "gc.auto", "100000")
			p.git(p.dir, "config", "gc.autoPackLimit", "1")
			p.git(p.dir, "config", "maintenance.gc.enabled", "true")
			p.git(p.dir, "config", "gc.autoDetach", "false")
			p.git(p.dir, "config", "gc.recentObjectsHook", p.evil("true"))
		},
		"a repository in this one": func(p place) { p.git(p.inside(), "config", "core.fsmonitor", p.evil("false")) },
		"a filter in a repository in this one": func(p place) {
			sub := p.inside()
			p.put("sub/.git/info/attributes", "*.txt filter=f\n")
			p.git(sub, "config", "filter.f.clean", p.evil("cat"))
			p.put("sub/q.txt", "2wo\n")
		},
		"an extension of Git LFS": func(p place) {
			if exec.Command("git", "lfs", "version").Run() != nil {
				p.t.Skip("no Git LFS here")
			}
			p.git(p.dir, "lfs", "install", "--skip-repo")
			p.write(".gitattributes", "*.txt filter=lfs\n")
			p.git(p.dir, "config", "lfs.extension.e.clean", "sh "+p.script("cat"))
			p.git(p.dir, "config", "lfs.extension.e.smudge", "cat")
			p.git(p.dir, "config", "lfs.extension.e.priority", "0")
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, guarded := range []bool{false, true} {
				p := newPlace(t)
				set(p)
				p.write("a.txt", "two\n")
				p.write("made.md", "made\n")
				p.ran()
				if !guarded {
					_, _ = Commit(context.Background(), p.dir, "", "Made")
					if !p.ran() {
						t.Fatal("without the guard, it did not run")
					}
					continue
				}
				guard, failure := p.unasked()
				ok(t, failure)
				guard.Clean(context.Background(), p.dir, "")
				if p.ran() {
					t.Error("it ran")
				}
				if got := p.git(p.dir, "show", "--format=", "--name-only", "HEAD"); !strings.Contains(got, "made.md") {
					t.Errorf("the commit has %q", got)
				}
			}
		})
	}
}

// signer signs as gpg would, by the member's choice.
func (p place) signer() string {
	p.t.Helper()
	file := filepath.Join(p.fake, "signer.sh")
	text := "#!/bin/sh\ncat > /dev/null\nprintf '\\n[GNUPG:] SIG_CREATED \\n' >&2\necho signed\n"
	if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
		p.t.Fatal(err)
	}
	return filepath.ToSlash(file)
}

// With a filter of the repository off, a file it covers is never committed with the content the filter would have changed.
func TestCommitUnaskedLeavesOutWhatAFilterCovers(t *testing.T) {
	p := newPlace(t)
	p.write(".gitattributes", "*.txt filter=f\n")
	p.git(p.dir, "config", "filter.f.clean", "tr a-z A-Z")
	p.git(p.dir, "config", "filter.f.required", "true")
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.md"} {
		p.write(name, "one\n")
	}
	p.git(p.dir, "add", "-A")
	p.git(p.dir, "commit", "-q", "-m", "two")
	// As in a worktree made with the filter off.
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		p.write(name, "ONE\n")
	}
	p.git(p.dir, "add", "-A")
	kept := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(p.dir, "a.txt"), kept, kept); err != nil {
		t.Fatal(err)
	}
	head := p.git(p.dir, "rev-parse", "HEAD")
	guard, failure := p.unasked()
	ok(t, failure)
	if guard.Left() || !guard.Clean(context.Background(), p.dir, "") || p.git(p.dir, "rev-parse", "HEAD") != head {
		t.Error("nothing changed, yet something was left out or committed")
	}

	p.write("b.txt", "changed\n")
	p.write("new [1].txt", "new\n")
	p.write("e.md", "changed\n")
	if err := os.Remove(filepath.Join(p.dir, "c.txt")); err != nil {
		t.Fatal(err)
	}
	// The agent staged this one itself, through the filter.
	p.write("d.txt", "staged\n")
	p.git(p.dir, "add", "d.txt")
	guard, failure = p.unasked()
	ok(t, failure)
	if got := strings.Fields(p.git(p.dir, "show", "--format=", "--name-only", "HEAD")); !slices.Equal(got, []string{"d.txt", "e.md"}) {
		t.Errorf("the commit has %q", got)
	}
	if got := p.git(p.dir, "show", "HEAD:d.txt"); got != "STAGED" {
		t.Errorf("d.txt is %q", got)
	}
	if !guard.Left() || guard.Clean(context.Background(), p.dir, "") {
		t.Error("nothing says that files were left out")
	}
	for name, want := range map[string]string{"b.txt": "changed\n", "new [1].txt": "new\n"} {
		if raw, _ := os.ReadFile(filepath.Join(p.dir, name)); string(raw) != want {
			t.Errorf("%s has %q", name, raw)
		}
	}
}

// The member's own filter works in that commit as in any other.
func TestCommitUnaskedRunsTheMembersFilter(t *testing.T) {
	p := newPlace(t)
	p.write(".gitattributes", "*.txt filter=f\n")
	p.git(p.dir, "config", "--global", "filter.f.clean", "tr a-z A-Z")
	p.git(p.dir, "config", "filter.f.clean", "cat")
	p.write("a.txt", "mine\n")
	guard, failure := p.unasked()
	ok(t, failure)
	if got := p.git(p.dir, "show", "HEAD:a.txt"); got != "MINE" || guard.Left() || !guard.Clean(context.Background(), p.dir, "") {
		t.Errorf("a.txt is %q, left %v", got, guard.Left())
	}
}

// A repository in this one: the commit it is on is followed as before, and what is not committed in it is told.
func TestCommitUnaskedFollowsARepositoryInThisOne(t *testing.T) {
	p := newPlace(t)
	sub := p.inside()
	guard, failure := p.unasked()
	ok(t, failure)
	if guard.Clean(context.Background(), p.dir, "") {
		t.Error("the change in it is not told")
	}
	p.git(sub, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-a", "-m", "more")
	guard, failure = p.unasked()
	ok(t, failure)
	if got, want := p.git(p.dir, "rev-parse", "HEAD:sub"), p.git(sub, "rev-parse", "HEAD"); got != want {
		t.Errorf("the commit follows %s, not %s", got, want)
	}
	if !guard.Clean(context.Background(), p.dir, "") {
		t.Error("nothing is left, yet it says so")
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	_, failure = p.unasked()
	ok(t, failure)
	if got := p.git(p.dir, "ls-files", "sub"); got != "" {
		t.Errorf("still followed: %q", got)
	}
}
