package changes

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// A false token, in a throwaway home: never the machine's own folder.
const falseToken = "mima_FALSE_token_209"

// homeInGit is a home folder kept in Git: the repository holds its `.mimamori`, with a token and another thread's file.
func homeInGit(t *testing.T) (repository, string) {
	t.Helper()
	r := newRepository(t)
	r.write("notes.txt", "one\n")
	r.commit("init")
	r.write(".mimamori/credentials.json", `{"token":"`+falseToken+`"}`+"\n")
	r.write(".mimamori/files/other/log.txt", falseToken+"\n")
	return r, filepath.Join(r.dir, ".mimamori")
}

// noToken fails if any object of the repository holds the false token, reachable or not.
func (r repository) noToken() {
	r.t.Helper()
	cmd := exec.Command("git", "-C", r.dir, "cat-file", "--batch-all-objects", "--batch")
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatal(err)
	}
	if bytes.Contains(out, []byte(falseToken)) {
		r.t.Error("an object of the repository holds the token")
	}
}

func (r repository) index() string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.dir, ".git", "index"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.t.Fatal(err)
	}
	return string(data)
}

// names are the files of a tree.
func (r repository) names(tree string) string {
	r.t.Helper()
	return r.git("ls-tree", "-r", "--name-only", tree)
}

// link makes name lead to the folder target: a junction on Windows, which needs no right, else a symbolic link.
func link(t *testing.T, target, name string) {
	t.Helper()
	// The link alone, before the folders it is in or leads to go.
	t.Cleanup(func() { _ = os.Remove(name) })
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// Whatever the repository ignores, tracks or has staged of it, the folder is in no tree and no diff of mima's, and the
// member's index stays as it was.
func TestOwnFolderIsInNoSnapshotAndNoDiff(t *testing.T) {
	cases := []struct {
		name string
		// theirs says the member put the token in the repository themselves: only mima's trees are looked at then.
		theirs bool
		set    func(r repository)
	}{
		{"untracked", false, func(repository) {}},
		{"ignored", false, func(r repository) { r.write(".gitignore", ".mimamori/\n") }},
		{"ignored from above", false, func(r repository) { r.write(".gitignore", "/.*\n!/.gitignore\n") }},
		{"tracked and changed", false, func(r repository) {
			r.write(".mimamori/credentials.json", "old\n")
			r.write(".mimamori/files/other/log.txt", "old\n")
			r.commit("the member's own")
			r.write(".mimamori/credentials.json", falseToken+"\n")
		}},
		{"tracked and deleted", false, func(r repository) {
			r.write(".mimamori/credentials.json", "old\n")
			r.write(".mimamori/files/other/log.txt", "old\n")
			r.commit("the member's own")
			r.remove(".mimamori/credentials.json")
			r.write(".mimamori/files/other/log.txt", falseToken+"\n")
		}},
		{"staged by the member", true, func(r repository) { r.git("add", ".mimamori") }},
		{"committed by the member since", true, func(r repository) { r.commit("the member's own") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, own := homeInGit(t)
			start := r.git("rev-parse", "HEAD")
			c.set(r)
			r.write("notes.txt", "two\n")
			r.write("new.txt", "new\n")
			before := r.index()

			tree, err := Snapshot(context.Background(), r.dir, own, "refs/mimamori/0b9d6c1e")
			if err != nil {
				t.Fatal(err)
			}
			if names := r.names(tree); strings.Contains(names, ".mimamori") || !strings.Contains(names, "new.txt") {
				t.Errorf("the snapshot has %q", names)
			}
			for _, from := range []string{start, "HEAD"} {
				got, err := Compare(context.Background(), r.dir, own, from, false, &mask.Masker{})
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range got.Files {
					if strings.Contains(f.Path+f.From, ".mimamori") || f.Patch != nil && strings.Contains(*f.Patch, falseToken) {
						t.Errorf("the diff from %s has %s", from, f.Path)
					}
				}
				if from == start {
					file(t, got, "new.txt")
					file(t, got, "notes.txt")
				}
			}
			if r.index() != before {
				t.Error("the member's index changed")
			}
			if !c.theirs {
				r.noToken()
			}
			if got := r.read(".mimamori/files/other/log.txt"); got == "<none>" {
				t.Error("a file of the folder is gone")
			}
		})
	}
}

// A folder of that name that is not mima's own is a project's: it is taken as before.
func TestAFolderThatIsNotOwnIsTaken(t *testing.T) {
	r, _ := homeInGit(t)
	tree, err := Snapshot(context.Background(), r.dir, filepath.Join(t.TempDir(), ".mimamori"), "refs/mimamori/0b9d6c1e")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.names(tree), ".mimamori/credentials.json") {
		t.Error("an ordinary folder of that name is left out")
	}
}

func TestOwnFolderInAnEmptyRepository(t *testing.T) {
	r := newRepository(t)
	r.write(".mimamori/credentials.json", falseToken+"\n")
	r.write("a.txt", "a\n")
	own := filepath.Join(r.dir, ".mimamori")
	tree, err := Snapshot(context.Background(), r.dir, own, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.names(tree); got != "a.txt" {
		t.Errorf("the snapshot has %q", got)
	}
	r.noToken()
}

// The member's environment can't turn the exclusion into a file's name.
func TestOwnFolderWhateverTheEnvironmentSays(t *testing.T) {
	for _, name := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(name, func(t *testing.T) {
			if name == "GIT_GLOB_PATHSPECS" {
				t.Setenv("GIT_NOGLOB_PATHSPECS", "0")
			}
			t.Setenv(name, "1")
			r, own := homeInGit(t)
			r.write("new.txt", "new\n")
			tree, err := Snapshot(context.Background(), r.dir, own, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := r.names(tree); got != "new.txt\nnotes.txt" {
				t.Errorf("the snapshot has %q", got)
			}
			r.noToken()
		})
	}
}

// The home folder is deeper in the repository, under a name Git would read as a pattern, and the thread's folder is
// not the repository's top.
func TestOwnFolderDeepUnderAStrangeName(t *testing.T) {
	r := newRepository(t)
	r.write("h[o]me/.mimamori/credentials.json", falseToken+"\n")
	r.write("h[o]me/a.txt", "a\n")
	r.write("home/.mimamori/kept.txt", "another folder\n")
	own := filepath.Join(r.dir, "h[o]me", ".mimamori")
	tree, err := Snapshot(context.Background(), filepath.Join(r.dir, "h[o]me"), own, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.names(tree); got != "h[o]me/a.txt\nhome/.mimamori/kept.txt" {
		t.Errorf("the snapshot has %q", got)
	}
	r.noToken()
}

// The same folder under another spelling: a link to the home folder, and another case where the disk has none.
func TestOwnFolderByAnotherName(t *testing.T) {
	spell := map[string]func(t *testing.T, home string) string{
		"a linked home": func(t *testing.T, home string) string {
			name := filepath.Join(t.TempDir(), "linked")
			link(t, home, name)
			return name
		},
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		spell["another case"] = func(_ *testing.T, home string) string { return strings.ToUpper(home) }
	}
	if runtime.GOOS == "windows" {
		spell["a short name"] = func(t *testing.T, home string) string {
			out, err := exec.Command("cmd", "/c", "for %I in ("+home+") do @echo %~sI").Output()
			short := strings.TrimSpace(string(out))
			if err != nil || short == "" || strings.EqualFold(short, home) {
				t.Skip("this disk gives no short names")
			}
			return short
		}
	}
	for name, as := range spell {
		t.Run(name, func(t *testing.T) {
			r, _ := homeInGit(t)
			own := filepath.Join(as(t, r.dir), ".mimamori")
			if name == "another case" {
				own = filepath.Join(as(t, r.dir), ".MIMAMORI")
			}
			tree, err := Snapshot(context.Background(), r.dir, own, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := r.names(tree); got != "notes.txt" {
				t.Errorf("the snapshot has %q", got)
			}
			r.noToken()
		})
	}
}

// The folder itself is a link to somewhere else: Git would keep the link, and going back could remove it.
func TestOwnFolderThatIsALink(t *testing.T) {
	r := newRepository(t)
	r.write("notes.txt", "one\n")
	r.commit("init")
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "credentials.json"), []byte(falseToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(r.dir, ".mimamori")
	// An older mima took what was there then.
	r.write(".mimamori/credentials.json", "old\n")
	older := r.snapshotWith("", "refs/mimamori/older")
	if err := os.RemoveAll(own); err != nil {
		t.Fatal(err)
	}
	link(t, elsewhere, own)
	tree, err := Snapshot(context.Background(), r.dir, own, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.names(tree); got != "notes.txt" {
		t.Errorf("the snapshot has %q", got)
	}
	r.noToken()
	if _, err := Restore(context.Background(), r.dir, own, backRef, older, true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(elsewhere, "credentials.json")); err != nil || string(got) != falseToken+"\n" {
		t.Errorf("the folder behind the link changed: %q %v", got, err)
	}
	if got := r.read(".mimamori/credentials.json"); got != falseToken+"\n" {
		t.Errorf("the link is gone: %q", got)
	}
}

func (r repository) snapshotWith(own, ref string) string {
	r.t.Helper()
	tree, err := Snapshot(context.Background(), r.dir, own, ref)
	if err != nil {
		r.t.Fatal(err)
	}
	return tree
}

// A thread's own worktree is inside the folder: nothing of it is left out, also when the home folder is the repository.
func TestAWorktreeInsideOwnFolderIsWhole(t *testing.T) {
	r, own := homeInGit(t)
	tree := filepath.Join(own, "worktrees", "0b9d6c1e")
	r.git("worktree", "add", "-q", "-b", "mimamori/0b9d6c1e", tree)
	w := repository{t, tree}
	w.write("made.txt", "made\n")
	w.write(".mimamori/inside.txt", "a project may have a folder of that name\n")
	held, err := OwnAt(tree, own)
	if err != nil || held.Held() || held.Rest() != nil {
		t.Fatalf("a worktree holds the folder: %+v %v", held, err)
	}
	got, err := SnapshotWorktree(context.Background(), tree, own, "refs/mimamori/turn/0b9d6c1e/1")
	if err != nil {
		t.Fatal(err)
	}
	if names := w.names(got); names != ".mimamori/inside.txt\nmade.txt\nnotes.txt" {
		t.Errorf("the worktree's snapshot has %q", names)
	}
	w.remove("made.txt")
	if _, err := Restore(context.Background(), tree, own, backRef, got, true); err != nil {
		t.Fatal(err)
	}
	w.has(map[string]string{"made.txt": "made\n", ".mimamori/inside.txt": "a project may have a folder of that name\n"})
}

func TestAnOrdinaryProjectRunsTheSameCommands(t *testing.T) {
	r := newRepository(t)
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".mimamori"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, own := range []string{filepath.Join(home, ".mimamori"), filepath.Join(t.TempDir(), "none", ".mimamori"), ""} {
		held, err := OwnAt(r.dir, own)
		if err != nil || held.Held() || held.Rest() != nil {
			t.Errorf("an ordinary project holds %q: %+v %v", own, held, err)
		}
		if held.Added(errors.New("exit status 1")) == nil {
			t.Error("an add that failed passes")
		}
	}
}

// A repository that is the folder itself can't be told from it: no tree.
func TestARepositoryInOwnFoldersPlace(t *testing.T) {
	r := newRepository(t)
	r.write("credentials.json", falseToken+"\n")
	if _, err := OwnAt(r.dir, r.dir); !errors.Is(err, ErrOwn) {
		t.Errorf("got %v", err)
	}
	if _, err := Snapshot(context.Background(), r.dir, r.dir, ""); !errors.Is(err, ErrOwn) {
		t.Errorf("a snapshot: %v", err)
	}
	if _, err := Compare(context.Background(), r.dir, r.dir, "HEAD", false, &mask.Masker{}); err == nil {
		t.Error("a diff")
	}
	r.noToken()
}

// Going back to a tree an older mima took with the folder in it: nothing of the folder is written, written over or
// removed, and the tree kept first has nothing of it either.
func TestRestoreNeverTouchesOwnFolder(t *testing.T) {
	r, own := homeInGit(t)
	r.write(".mimamori/credentials.json", "older\n")
	r.write(".mimamori/gone-since.txt", "older\n")
	r.write("work.txt", "older\n")
	older := r.snapshotWith("", "refs/mimamori/older")
	if !strings.Contains(r.names(older), ".mimamori/credentials.json") {
		t.Fatal("the older tree has no folder")
	}
	r.write(".mimamori/credentials.json", falseToken+"\n")
	r.remove(".mimamori/gone-since.txt")
	r.write(".mimamori/files/new/made-since.txt", falseToken+"\n")
	r.write("work.txt", "newer\n")
	r.write("made-since.txt", "newer\n")
	before := r.index()

	kept, err := Restore(context.Background(), r.dir, own, backRef, older, true)
	if err != nil {
		t.Fatal(err)
	}
	r.has(map[string]string{
		"work.txt": "older\n", "made-since.txt": "<none>",
		".mimamori/credentials.json": falseToken + "\n", ".mimamori/gone-since.txt": "<none>",
		".mimamori/files/new/made-since.txt": falseToken + "\n", ".mimamori/files/other/log.txt": falseToken + "\n",
	})
	if names := r.names(kept); strings.Contains(names, ".mimamori") || !strings.Contains(names, "made-since.txt") {
		t.Errorf("what was kept has %q", names)
	}
	if r.index() != before {
		t.Error("the member's index changed")
	}
	// And forth again, to what was kept.
	if _, err := Restore(context.Background(), r.dir, own, backRef, kept, true); err != nil {
		t.Fatal(err)
	}
	r.has(map[string]string{"work.txt": "newer\n", "made-since.txt": "newer\n", ".mimamori/credentials.json": falseToken + "\n"})
}

// The tree has a file where the folder that holds mima's own is: going back would remove it all, so it is refused.
func TestRestoreRefusesATreeThatNeedsOwnFoldersPlace(t *testing.T) {
	r := newRepository(t)
	r.write("home", "a file, once\n")
	r.write("work.txt", "older\n")
	older := r.snapshotWith("", "refs/mimamori/older")
	r.remove("home")
	r.write("home/.mimamori/credentials.json", falseToken+"\n")
	r.write("home/notes.txt", "notes\n")
	r.write("work.txt", "newer\n")
	own := filepath.Join(r.dir, "home", ".mimamori")
	if _, err := Restore(context.Background(), r.dir, own, backRef, older, true); err == nil || errors.Is(err, ErrHalfway) {
		t.Fatalf("got %v", err)
	}
	r.has(map[string]string{"home/.mimamori/credentials.json": falseToken + "\n", "home/notes.txt": "notes\n", "work.txt": "newer\n"})
	r.noToken()
}

// The member's Git goes on past a file it can't add (add.ignoreErrors, under either spelling) and answers 1, as it does
// for an ignored folder: mima's add must not take a part of the work for all of it. An empty repository in the way can't
// be added on any system.
func TestOwnFolderWithAFileThatCannotBeAdded(t *testing.T) {
	for _, key := range []string{"add.ignoreErrors", "add.ignore-errors"} {
		t.Run(key, func(t *testing.T) {
			r, own := homeInGit(t)
			r.git("config", key, "true")
			r.write("new.txt", "new\n")
			r.git("init", "-q", filepath.Join(r.dir, "broken"))
			if tree, err := Snapshot(context.Background(), r.dir, own, ""); err == nil {
				t.Errorf("a snapshot of a part of the work: %q", r.names(tree))
			}
			if _, err := Compare(context.Background(), r.dir, own, "HEAD", false, &mask.Masker{}); err == nil {
				t.Error("a diff of a part of the work")
			}
			if _, err := Restore(context.Background(), r.dir, own, backRef, "HEAD^{tree}", true); err == nil {
				t.Error("going back with a part of the work kept")
			}
			r.has(map[string]string{"new.txt": "new\n"})
			// An ignored folder still passes with that setting.
			if err := os.RemoveAll(filepath.Join(r.dir, "broken")); err != nil {
				t.Fatal(err)
			}
			r.write(".gitignore", ".mimamori/\n")
			if tree, err := Snapshot(context.Background(), r.dir, own, ""); err != nil || !strings.Contains(r.names(tree), "new.txt") {
				t.Errorf("an ignored folder: %v", err)
			}
		})
	}
}
