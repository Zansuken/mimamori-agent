package changes

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	turnRef = "refs/mimamori/turn/0b9d6c1e/3"
	backRef = "refs/mimamori/back/0b9d6c1e/9"
)

func (r repository) read(path string) string {
	raw, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(path)))
	if err != nil {
		return "<none>"
	}
	return string(raw)
}

func (r repository) has(want map[string]string) {
	r.t.Helper()
	for path, text := range want {
		if got := r.read(path); got != text {
			r.t.Errorf("%s holds %q, want %q", path, got, text)
		}
	}
}

func (r repository) remove(path string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(path))); err != nil {
		r.t.Fatal(err)
	}
}

func (r repository) snapshot(ref string) string {
	r.t.Helper()
	tree, err := Snapshot(context.Background(), r.dir, "", ref)
	if err != nil {
		r.t.Fatal(err)
	}
	return tree
}

func (r repository) restore(tree string) string {
	r.t.Helper()
	kept, err := Restore(context.Background(), r.dir, "", backRef, tree, true)
	if err != nil {
		r.t.Fatal(err)
	}
	return kept
}

// What a turn did: an edit, a new file, a deletion, a commit, and something staged.
func TestRestorePutsTheFilesBackAndNothingElse(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write(".gitignore", "*.log\n")
	r.write("kept.txt", "kept")
	r.write("edited.txt", "as committed")
	r.write("deleted.txt", "here")
	r.commit("first")
	r.write("edited.txt", "as it was")
	r.write("new before.txt", "new before")
	r.write("run.log", "a log")
	before := r.snapshot(turnRef)

	r.write("edited.txt", "by the turn")
	r.remove("deleted.txt")
	r.remove("new before.txt")
	r.write("dir/é new.txt", "by the turn")
	r.commit("by the turn")
	r.write("staged.txt", "staged")
	r.git("add", "staged.txt")
	r.write("run.log", "a longer log")
	head, index, refs := r.git("rev-parse", "HEAD"), r.git("ls-files", "-s"), r.git("for-each-ref", "refs/heads", "refs/remotes")

	kept := r.restore(before)

	r.has(map[string]string{"kept.txt": "kept", "edited.txt": "as it was", "deleted.txt": "here",
		"new before.txt": "new before", "dir/é new.txt": "<none>", "staged.txt": "<none>", "run.log": "a longer log"})
	if r.git("rev-parse", "HEAD") != head || r.git("symbolic-ref", "HEAD") != "refs/heads/main" {
		t.Error("the branch moved")
	}
	if r.git("ls-files", "-s") != index {
		t.Error("the member's index changed")
	}
	if r.git("for-each-ref", "refs/heads", "refs/remotes") != refs {
		t.Error("a branch or a remote changed")
	}
	if !strings.Contains(r.git("status", "--porcelain"), "edited.txt") {
		t.Error("the difference does not show as changes")
	}

	// And back to what was there right before.
	if got := r.git("rev-parse", backRef); got != kept {
		t.Errorf("%s holds %s, want %s", backRef, got, kept)
	}
	r.restore(kept)
	r.has(map[string]string{"edited.txt": "by the turn", "deleted.txt": "<none>", "new before.txt": "<none>",
		"dir/é new.txt": "by the turn", "staged.txt": "staged", "run.log": "a longer log"})
}

// The rules of what Git ignores changed between the two: no file is lost either way.
func TestRestoreAcrossIgnoreRules(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write(".gitignore", ".env\n")
	r.write("a.txt", "a")
	r.commit("first")
	r.write(".env", "KEY=1")
	r.write("notes.txt", "my notes")
	before := r.snapshot(turnRef)
	r.write(".gitignore", "notes.txt\nout\n")
	r.write("notes.txt", "longer notes")
	r.write("a.txt", "b")

	kept := r.restore(before)

	r.has(map[string]string{".gitignore": ".env\n", ".env": "KEY=1", "notes.txt": "my notes", "a.txt": "a"})
	if got := r.git("show", kept+":notes.txt"); got != "longer notes" {
		t.Errorf("the present holds %q: a file was written over without being kept", got)
	}
	r.restore(kept)
	r.has(map[string]string{".env": "KEY=1", "notes.txt": "longer notes", "a.txt": "b"})
}

// Where the snapshot has a folder, an ignored file is there now.
func TestRestoreKeepsAnIgnoredFileInTheWay(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("out/a.txt", "a")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.remove("out/a.txt")
	_ = os.Remove(filepath.Join(r.dir, "out"))
	r.write(".gitignore", "out\n")
	r.write("out", "a file now")

	kept := r.restore(before)

	r.has(map[string]string{"out/a.txt": "a", ".gitignore": "<none>"})
	if got := r.git("show", kept+":out"); got != "a file now" {
		t.Errorf("the present holds %q", got)
	}
	r.restore(kept)
	r.has(map[string]string{"out": "a file now", ".gitignore": "out\n"})
}

// A file renamed by its case only: two names, one file on some disks.
func TestRestoreAChangeOfCase(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("Name.txt", "before")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.git("mv", "Name.txt", "name.txt")
	r.write("name.txt", "after")
	kept := r.restore(before)
	r.has(map[string]string{"Name.txt": "before"})
	r.restore(kept)
	r.has(map[string]string{"name.txt": "after"})
}

func TestRestoreWithLineEndingsConverted(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.git("config", "core.autocrlf", "true")
	r.write("a.txt", "one\r\ntwo\r\n")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.write("a.txt", "one\r\n")
	r.restore(before)
	r.has(map[string]string{"a.txt": "one\r\ntwo\r\n"})
}

// A program holds a file open: Windows lets nothing replace it. Everything is then as it was.
func TestRestoreIsAllOrNothing(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to replace an open file")
	}
	r := newRepository(t)
	r.write("a.txt", "a")
	r.write("m.txt", "m")
	r.write("z.txt", "z")
	r.commit("first")
	before := r.snapshot(turnRef)
	for _, name := range []string{"a.txt", "m.txt", "z.txt"} {
		r.write(name, "by the turn")
	}
	r.write("new.txt", "new")
	r.remove("z.txt")
	held, err := os.Open(filepath.Join(r.dir, "m.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()

	if _, err := Restore(context.Background(), r.dir, "", backRef, before, true); err == nil || err == ErrHalfway {
		t.Fatalf("it says %v", err)
	}
	r.has(map[string]string{"a.txt": "by the turn", "m.txt": "by the turn", "z.txt": "<none>", "new.txt": "new"})

	_ = held.Close()
	r.restore(before)
	r.has(map[string]string{"a.txt": "a", "m.txt": "m", "z.txt": "z", "new.txt": "<none>"})

	// A new file of the turn's, held open: it can't be deleted.
	r.write("new.txt", "new")
	r.write("a.txt", "by the turn")
	opened, err := os.Open(filepath.Join(r.dir, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	if _, err := Restore(context.Background(), r.dir, "", backRef, before, true); err == nil || err == ErrHalfway {
		t.Fatalf("it says %v", err)
	}
	r.has(map[string]string{"a.txt": "by the turn", "new.txt": "new"})
}

func TestForgetAllUnderAPrefix(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("a.txt", "a")
	r.commit("first")
	r.snapshot(turnRef)
	r.snapshot("refs/mimamori/turn/0b9d6c1e/12")
	r.snapshot("refs/mimamori/turn/1b9d6c1e/3")
	r.snapshot("refs/mimamori/0b9d6c1e")
	ForgetUnder(context.Background(), r.dir, "refs/mimamori/turn/0b9d6c1e/")
	if got := r.git("for-each-ref", "--format=%(refname)", "refs/mimamori"); got != "refs/mimamori/0b9d6c1e\nrefs/mimamori/turn/1b9d6c1e/3" {
		t.Errorf("left %q", got)
	}
}

// Where the snapshot has a file, a folder is there now, with files Git ignores in it: they are kept before the folder
// goes, and Undo brings them back.
func TestRestoreKeepsWhatIsIgnoredInAFolderInTheWay(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("out", "a file")
	r.write("a/b", "a file")
	r.write("a/z.txt", "z")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.remove("out")
	r.remove("a/b")
	r.write(".gitignore", "out/\nignored\n")
	r.write("out/secret", "a secret")
	r.write("out/deep/er/secret", "another")
	r.write("a/b/c/ignored", "ignored")
	r.write("a/b/seen.txt", "seen")
	now := map[string]string{"out/secret": "a secret", "out/deep/er/secret": "another", "a/b/c/ignored": "ignored",
		"a/b/seen.txt": "seen", "a/z.txt": "z", ".gitignore": "out/\nignored\n"}

	kept := r.restore(before)
	r.has(map[string]string{"out": "a file", "a/b": "a file", "a/z.txt": "z", ".gitignore": "<none>"})
	r.restore(kept)
	r.has(now)

	// The same, stopped on the way.
	if runtime.GOOS != "windows" {
		return
	}
	held, err := os.Open(filepath.Join(r.dir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if _, err := Restore(context.Background(), r.dir, "", backRef, before, true); err == nil || err == ErrHalfway {
		t.Fatalf("it says %v", err)
	}
	r.has(now)
}

// Such a folder holds a repository, whose files can't be kept: nothing changes.
func TestRestoreLeavesARepositoryInTheWay(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("out", "a file")
	r.write("a.txt", "a")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.remove("out")
	r.write(".gitignore", "out/\n")
	r.write("out/lib/x.txt", "x")
	r.write("a.txt", "b")
	r.git("init", "-q", filepath.Join(r.dir, "out", "lib"))
	if _, err := Restore(context.Background(), r.dir, "", backRef, before, true); err == nil || err == ErrHalfway {
		t.Fatalf("it says %v", err)
	}
	r.has(map[string]string{"out/lib/x.txt": "x", "a.txt": "b", ".gitignore": "out/\n"})
	if r.read("out/lib/.git/HEAD") == "<none>" {
		t.Error("the repository in it is gone")
	}
}

// A worktree that lost its .git is a plain folder, maybe in another repository, which is not to be touched.
func TestOnlyAWorktreesOwnFilesMove(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("a.txt", "a")
	r.write("tree/b.txt", "b")
	r.commit("first")
	before := r.snapshot(turnRef)
	r.write("a.txt", "the member's")
	tree := filepath.Join(r.dir, "tree")
	if _, err := Restore(context.Background(), tree, "", backRef, before, true); err == nil {
		t.Error("it put back the files of the repository around it")
	}
	if _, err := SnapshotWorktree(context.Background(), tree, "", "refs/mimamori/turn/0b9d6c1e/4"); err == nil {
		t.Error("it kept the files of the repository around it")
	}
	r.has(map[string]string{"a.txt": "the member's"})
	if got := r.git("for-each-ref", "--format=%(refname)", "refs/mimamori"); got != turnRef {
		t.Errorf("refs %q", got)
	}
	if _, err := SnapshotWorktree(context.Background(), r.dir, "", turnRef); err != nil {
		t.Errorf("at its root: %v", err)
	}
}

// None of the repository's hooks runs: an agent may have written them (decision 0113).
func TestSnapshotsRunNoHook(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.write("a.txt", "a")
	r.write("out", "a file")
	r.commit("first")
	for _, name := range []string{"reference-transaction", "post-index-change", "post-checkout"} {
		r.write(".git/hooks/"+name, "#!/bin/sh\necho "+name+" >> \"$(git rev-parse --git-common-dir)/ran\"\n")
		if err := os.Chmod(filepath.Join(r.dir, ".git", "hooks", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := r.snapshot(turnRef)
	r.write("a.txt", "b")
	r.remove("out")
	r.write("out/x", "x")
	r.restore(r.restore(before))
	ForgetUnder(context.Background(), r.dir, "refs/mimamori/turn/")
	if got := r.read(".git/ran"); got != "<none>" {
		t.Errorf("hooks ran: %s", got)
	}
}
