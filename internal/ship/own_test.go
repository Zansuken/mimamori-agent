package ship

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/changes"
)

// A false token, in a throwaway home: never the machine's own folder.
const falseToken = "mima_FALSE_token_209"

// homePlace is a home folder kept in Git: the repository holds its `.mimamori`, with a token and another thread's file.
func homePlace(t *testing.T) (place, string) {
	t.Helper()
	p := newPlace(t)
	p.put(".mimamori/credentials.json", `{"token":"`+falseToken+`"}`+"\n")
	p.put(".mimamori/files/other/log.txt", falseToken+"\n")
	return p, filepath.Join(p.dir, ".mimamori")
}

func (p place) put(name, text string) {
	p.t.Helper()
	file := filepath.Join(p.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// noToken fails if any object of the repository at dir holds the false token, reachable or not.
func (p place) noToken(dir string) {
	p.t.Helper()
	out, err := exec.Command("git", "-C", dir, "cat-file", "--batch-all-objects", "--batch").Output()
	if err != nil {
		p.t.Fatal(err)
	}
	if bytes.Contains(out, []byte(falseToken)) {
		p.t.Errorf("an object of %s holds the token", filepath.Base(dir))
	}
}

// Whatever the repository ignores or tracks of it, the folder is in no commit of mima's, and what is pushed has no
// token. What the member committed of it themselves stays as they left it.
func TestCommitLeavesOwnFolderOut(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		set  func(p place)
		// kept is what HEAD has of the member's own file after mima's commit, "" for none.
		kept string
	}{
		{"untracked", func(place) {}, ""},
		{"ignored", func(p place) { p.put(".gitignore", ".mimamori/\n") }, ""},
		{"ignored from above", func(p place) { p.put(".gitignore", "/.*\n!/.gitignore\n") }, ""},
		{"tracked and changed", func(p place) {
			p.put(".mimamori/credentials.json", "old\n")
			p.put(".mimamori/files/other/log.txt", "old\n")
			p.git(p.dir, "add", "-A")
			p.git(p.dir, "commit", "-q", "-m", "the member's own")
			p.put(".mimamori/credentials.json", falseToken+"\n")
			p.put(".mimamori/files/other/log.txt", falseToken+"\n")
		}, "old"},
		{"tracked and deleted", func(p place) {
			p.put(".mimamori/credentials.json", "old\n")
			p.put(".mimamori/files/other/log.txt", "old\n")
			p.git(p.dir, "add", "-A")
			p.git(p.dir, "commit", "-q", "-m", "the member's own")
			if err := os.Remove(filepath.Join(p.dir, ".mimamori", "credentials.json")); err != nil {
				t.Fatal(err)
			}
			p.put(".mimamori/files/other/log.txt", falseToken+"\n")
		}, "old"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, own := homePlace(t)
			c.set(p)
			p.write("a.txt", "two\n")
			p.put("sub/new.txt", "new\n")
			// From a folder of the repository, as a project that is not its top.
			hash, failure := Commit(ctx, filepath.Join(p.dir, "sub"), own, "Fix it")
			ok(t, failure)
			if got := p.git(p.dir, "show", "--format=", "--name-only", hash); strings.Contains(got, ".mimamori") ||
				!strings.Contains(got, "a.txt") || !strings.Contains(got, "sub/new.txt") {
				t.Errorf("the commit has %q", got)
			}
			kept, _ := exec.Command("git", "-C", p.dir, "show", "HEAD:.mimamori/credentials.json").Output()
			if got := strings.TrimSpace(string(kept)); got != c.kept {
				t.Errorf("HEAD has %q of the member's file, want %q", got, c.kept)
			}
			_, failure = Push(ctx, p.dir, "origin", "mimamori/1")
			ok(t, failure)
			p.noToken(p.dir)
			p.noToken(p.remote)
			// Nothing more to commit, though the folder still differs.
			again, failure := Commit(ctx, p.dir, own, "Again")
			ok(t, failure)
			if again != hash {
				t.Errorf("a second commit: %s after %s", again, hash)
			}
		})
	}
}

// The member staged something of the folder themselves: mima commits nothing, says why without a name, and leaves their
// index as it was.
func TestCommitRefusesWhatTheMemberStagedOfOwnFolder(t *testing.T) {
	ctx := context.Background()
	p, own := homePlace(t)
	p.git(p.dir, "add", ".mimamori/credentials.json")
	p.write("a.txt", "two\n")
	index, err := os.ReadFile(filepath.Join(p.dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	head := p.git(p.dir, "rev-parse", "HEAD")
	_, failure := Commit(ctx, p.dir, own, "Fix it")
	is(t, failure, CommitRefused, "~/.mimamori")
	if failure != nil && (strings.Contains(failure.Detail, "credentials") || strings.Contains(failure.Detail, filepath.Base(p.dir))) {
		t.Errorf("the refusal names a file or a path: %s", failure.Detail)
	}
	if got := p.git(p.dir, "rev-parse", "HEAD"); got != head {
		t.Error("a commit was made")
	}
	if after, _ := os.ReadFile(filepath.Join(p.dir, ".git", "index")); !bytes.Equal(after, index) {
		t.Error("the member's index changed")
	}
	// Once they unstaged it, the rest is committed.
	p.git(p.dir, "rm", "-q", "--cached", ".mimamori/credentials.json")
	hash, failure := Commit(ctx, p.dir, own, "Fix it")
	ok(t, failure)
	if got := p.git(p.dir, "show", "--format=", "--name-only", hash); got != "a.txt" {
		t.Errorf("the commit has %q", got)
	}
	p.noToken(p.remote)
}

// A repository that is the folder itself can't be told from it: no commit.
func TestCommitRefusesARepositoryInOwnFoldersPlace(t *testing.T) {
	p := newPlace(t)
	p.write("a.txt", "two\n")
	head := p.git(p.dir, "rev-parse", "HEAD")
	_, failure := Commit(context.Background(), p.dir, p.dir, "Fix it")
	is(t, failure, CommitRefused, "~/.mimamori")
	if got := p.git(p.dir, "rev-parse", "HEAD"); got != head {
		t.Error("a commit was made")
	}
}

// A thread's own worktree is inside the folder: all of it is committed.
func TestCommitInAWorktreeInsideOwnFolder(t *testing.T) {
	p, own := homePlace(t)
	tree := filepath.Join(own, "worktrees", "0b9d6c1e")
	p.git(p.dir, "worktree", "add", "-q", "-b", "mimamori/2", tree)
	if err := os.WriteFile(filepath.Join(tree, "made.txt"), []byte("made\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	guard, err := changes.Unasked(context.Background(), tree, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, failure := CommitUnasked(context.Background(), tree, own, "Made", guard)
	ok(t, failure)
	if got := p.git(tree, "show", "--format=", "--name-only", hash); got != "made.txt" {
		t.Errorf("the commit has %q", got)
	}
}

// The member's Git goes on past a file it can't add (add.ignoreErrors, under either spelling) and answers 1, as it does
// for an ignored folder: mima must not commit a part of the work as if it were all. An empty repository in the way can't
// be added on any system.
func TestCommitFailsOnAFileThatCannotBeAdded(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{"add.ignoreErrors", "add.ignore-errors"} {
		t.Run(key, func(t *testing.T) {
			p, own := homePlace(t)
			p.git(p.dir, "config", key, "true")
			p.write("a.txt", "two\n")
			p.git(p.dir, "init", "-q", filepath.Join(p.dir, "broken"))
			head := p.git(p.dir, "rev-parse", "HEAD")
			if _, failure := Commit(ctx, p.dir, own, "Fix it"); failure == nil || failure.Code != Failed {
				t.Errorf("failure %+v", failure)
			}
			if got := p.git(p.dir, "rev-parse", "HEAD"); got != head {
				t.Error("a part of the work was committed")
			}
			// An ignored folder still passes with that setting.
			if err := os.RemoveAll(filepath.Join(p.dir, "broken")); err != nil {
				t.Fatal(err)
			}
			p.put(".gitignore", ".mimamori/\n")
			hash, failure := Commit(ctx, p.dir, own, "Fix it")
			ok(t, failure)
			if got := p.git(p.dir, "show", "--format=", "--name-only", hash); !strings.Contains(got, "a.txt") {
				t.Errorf("the commit has %q", got)
			}
		})
	}
}

// junction makes name in the project lead to the folder target, as Windows does it.
func (p place) junction(target, name string) {
	p.t.Helper()
	if runtime.GOOS != "windows" {
		p.t.Skip("Git walks into no link here")
	}
	file := filepath.Join(p.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", file, target).CombinedOutput(); err != nil {
		p.t.Fatalf("mklink: %v %s", err, out)
	}
	// The link alone, before the folders it is in or leads to go.
	p.t.Cleanup(func() { _ = os.Remove(file) })
}

// ownElsewhere is mima's own folder in a throwaway home, out of the project.
func ownElsewhere(t *testing.T) string {
	t.Helper()
	own := filepath.Join(t.TempDir(), ".mimamori")
	if err := os.MkdirAll(filepath.Join(own, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"credentials.json", "files/a.txt"} {
		if err := os.WriteFile(filepath.Join(own, filepath.FromSlash(name)), []byte(falseToken+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return own
}

// A junction that leads to the folder brings nothing of it into the member's commit, nor into a helper's, and nothing
// that is pushed.
func TestCommitGoesThroughNoJunctionToOwnFolder(t *testing.T) {
	ctx := context.Background()
	for _, unasked := range []bool{false, true} {
		p, own := newPlace(t), ownElsewhere(t)
		p.junction(own, "sub/deep/lead")
		p.junction(filepath.Dir(own), "home")
		p.junction(filepath.Join(own, "files"), "files")
		p.write("a.txt", "two\n")
		p.put("sub/new.txt", "new\n")
		var guard *changes.Guard
		if unasked {
			// A filter the repository sets is off, and leaves files of its own out.
			p.put(".git/info/attributes", "credentials.json filter=f\n")
			p.git(p.dir, "config", "filter.f.clean", "cat")
			var err error
			if guard, err = changes.Unasked(ctx, p.dir, t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
		}
		hash, failure := commit(ctx, filepath.Join(p.dir, "sub"), own, "Fix it", guard)
		ok(t, failure)
		if got := p.git(p.dir, "show", "--format=", "--name-only", hash); got != "a.txt\nsub/new.txt" {
			t.Errorf("the commit has %q", got)
		}
		if !changes.Clean(ctx, p.dir, own) {
			t.Error("the folder counts as a change")
		}
		if unasked && (guard.Left() || !guard.Clean(ctx, p.dir, own)) {
			t.Error("the helper's lead is told of files left")
		}
		_, failure = Push(ctx, p.dir, "origin", "mimamori/1")
		ok(t, failure)
		p.noToken(p.dir)
		p.noToken(p.remote)
	}
}

// Staged through a junction, by the member or their agent, it is refused without a name. So is a junction that can't be
// followed.
func TestCommitRefusesWhatAJunctionStaged(t *testing.T) {
	ctx := context.Background()
	p, own := newPlace(t), ownElsewhere(t)
	p.junction(own, "lead")
	p.git(p.dir, "add", "lead")
	head := p.git(p.dir, "rev-parse", "HEAD")
	_, failure := Commit(ctx, p.dir, own, "Fix it")
	is(t, failure, CommitRefused, "~/.mimamori")
	if failure != nil && (strings.Contains(failure.Detail, "lead ") || strings.Contains(failure.Detail, "credentials")) {
		t.Errorf("the refusal names a file: %s", failure.Detail)
	}

	q := newPlace(t)
	q.put("data/x.txt", "x\n")
	q.git(q.dir, "add", "-A")
	q.git(q.dir, "commit", "-q", "-m", "data")
	if err := os.RemoveAll(filepath.Join(q.dir, "data")); err != nil {
		t.Fatal(err)
	}
	q.junction(filepath.Join(q.dir, "round"), "data")
	q.junction(filepath.Join(q.dir, "data"), "round")
	_, failure = Commit(ctx, q.dir, own, "Fix it")
	is(t, failure, CommitRefused, "~/.mimamori")
	if got := p.git(p.dir, "rev-parse", "HEAD"); got != head {
		t.Error("a commit was made")
	}
}
