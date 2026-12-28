package changes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// projectAndHome is an ordinary project, and mima's own folder in a throwaway home elsewhere, with a false token.
func projectAndHome(t *testing.T) (repository, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	r := newRepository(t)
	r.write("notes.txt", "one\n")
	r.write("data/log.txt", "the project's\n")
	r.write("tidy/kept.txt", "kept\n")
	r.commit("init")
	home := repository{t, t.TempDir()}
	home.write(".mimamori/credentials.json", falseToken+"\n")
	home.write(".mimamori/files/other/log.txt", falseToken+"\n")
	home.write("papers/letter.txt", "a letter\n")
	return r, filepath.Join(home.dir, ".mimamori")
}

func onlyWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Git walks into no link here")
	}
}

func (r repository) link(target, name string) {
	r.t.Helper()
	file := filepath.Join(r.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		r.t.Fatal(err)
	}
	link(r.t, target, file)
}

// intact fails if anything of mima's own folder changed.
func intact(t *testing.T, own string) {
	t.Helper()
	for _, name := range []string{"credentials.json", "files/other/log.txt"} {
		if got, err := os.ReadFile(filepath.Join(own, filepath.FromSlash(name))); err != nil || string(got) != falseToken+"\n" {
			t.Errorf("%s changed: %q %v", name, got, err)
		}
	}
}

// Wherever the link is and however it leads there, nothing of the folder is in a tree, a diff or an object, and the rest
// of the work is. On macOS and Linux Git keeps the link itself, and no file behind it.
func TestALinkToOwnFolderBringsNothingOfIt(t *testing.T) {
	cases := map[string]struct {
		windows, theirs bool
		set             func(t *testing.T, r repository, own string)
	}{
		"to the folder":        {set: func(_ *testing.T, r repository, own string) { r.link(own, "lead") }},
		"to a folder in it":    {set: func(_ *testing.T, r repository, own string) { r.link(filepath.Join(own, "files"), "lead") }},
		"to a folder above it": {set: func(_ *testing.T, r repository, own string) { r.link(filepath.Dir(own), "lead") }},
		"deep in a new folder": {set: func(_ *testing.T, r repository, own string) {
			r.write("lead/a/b/new.txt", "new\n")
			r.link(own, "lead/a/b/c/lead")
		}},
		"deep in a folder Git follows": {set: func(_ *testing.T, r repository, own string) { r.link(own, "tidy/a/lead") }},
		"in a repository in this one": {set: func(_ *testing.T, r repository, own string) {
			sub := repository{r.t, filepath.Join(r.dir, "sub")}
			r.git("init", "-q", "sub")
			sub.write("theirs.txt", "theirs\n")
			sub.commit("init")
			sub.link(own, "lead")
		}},
		"by a link to a link": {set: func(t *testing.T, r repository, own string) {
			between := filepath.Join(t.TempDir(), "between")
			link(t, own, between)
			r.link(between, "lead")
		}},
		"by a folder behind a link": {set: func(t *testing.T, r repository, own string) {
			between := filepath.Join(t.TempDir(), "between")
			link(t, filepath.Dir(own), between)
			r.link(filepath.Join(between, ".mimamori", "files"), "lead")
		}},
		"in another case": {windows: true, set: func(_ *testing.T, r repository, own string) { r.link(strings.ToUpper(own), "lead") }},
		"in a device's form": {windows: true, set: func(_ *testing.T, r repository, own string) {
			r.link(`\\?\`+own, "lead")
		}},
		"under a short name": {windows: true, set: func(t *testing.T, r repository, own string) {
			out, err := exec.Command("cmd", "/c", "for %I in ("+own+") do @echo %~sI").Output()
			short := strings.TrimSpace(string(out))
			if err != nil || short == "" || strings.EqualFold(short, own) {
				t.Skip("this disk gives no short names")
			}
			r.link(short, "lead")
		}},
		"in the place of a folder Git follows": {windows: true, set: func(_ *testing.T, r repository, own string) {
			// The same name is in both: Git sees one file that changed, and none that is new.
			r.remove("data/log.txt")
			if err := os.Remove(filepath.Join(r.dir, "data")); err != nil {
				r.t.Fatal(err)
			}
			r.link(filepath.Join(own, "files", "other"), "data")
		}},
		"staged by someone": {windows: true, theirs: true, set: func(_ *testing.T, r repository, own string) {
			r.link(own, "lead")
			r.git("add", "lead")
		}},
		"committed by someone": {windows: true, theirs: true, set: func(_ *testing.T, r repository, own string) {
			r.link(own, "lead")
			r.commit("theirs")
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if c.windows {
				onlyWindows(t)
			}
			ctx := context.Background()
			r, own := projectAndHome(t)
			start := r.git("rev-parse", "HEAD")
			c.set(t, r, own)
			r.write("notes.txt", "two\n")
			r.write("new.txt", "new\n")
			before := r.index()

			tree, err := Snapshot(ctx, r.dir, own, "refs/mimamori/0b9d6c1e")
			if err != nil {
				t.Fatal(err)
			}
			names := r.names(tree)
			if strings.Contains(names, "credentials") || strings.Contains(names, "other/log.txt") || !strings.Contains(names, "new.txt") {
				t.Errorf("the snapshot has %q", names)
			}
			if above := name == "to a folder above it" && walksLinks; above != strings.Contains(names, "lead/papers/letter.txt") {
				t.Errorf("the rest of the folder above: %q", names)
			}
			if strings.Contains(r.git("grep", "-c", "", tree), falseToken) {
				t.Error("the snapshot has the token")
			}
			got, err := Compare(ctx, r.dir, own, start, false, &mask.Masker{})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range got.Files {
				if strings.Contains(f.Path, "credentials") || f.Patch != nil && strings.Contains(*f.Patch, falseToken) {
					t.Errorf("the diff has %s", f.Path)
				}
			}
			file(t, got, "new.txt")
			file(t, got, "notes.txt")
			if r.index() != before {
				t.Error("the member's index changed")
			}
			if !c.theirs {
				r.noToken()
			}
			intact(t, own)
		})
	}
}

// A link that leads elsewhere is what it was: Git for Windows takes the files behind it, the others keep the link.
func TestALinkThatLeadsElsewhereIsAsBefore(t *testing.T) {
	r, own := projectAndHome(t)
	r.link(filepath.Join(filepath.Dir(own), "papers"), "lead")
	want := "lead/letter.txt"
	if !walksLinks {
		want = "lead"
	}
	if names := r.names(r.snapshotWith(own, "")); !strings.Contains("\n"+names+"\n", "\n"+want+"\n") {
		t.Errorf("the snapshot has %q", names)
	}
	if Clean(context.Background(), r.dir, own) {
		t.Error("a link to another folder is no change")
	}
}

// A thread's worktree is in the folder: a link that stays in the worktree is the thread's own, any other is not.
func TestALinkInAWorktree(t *testing.T) {
	onlyWindows(t)
	r, own := projectAndHome(t)
	tree := filepath.Join(own, "worktrees", "0b9d6c1e")
	r.git("worktree", "add", "-q", "-b", "mimamori/0b9d6c1e", tree)
	other := repository{t, filepath.Join(own, "worktrees", "f00df00d")}
	other.write("secret.txt", falseToken+"\n")
	w := repository{t, tree}
	w.link(filepath.Join(tree, "data"), "inside")
	w.link(own, "whole")
	w.link(filepath.Join(own, "worktrees"), "trees")
	w.link(other.dir, "other")
	w.link(filepath.Dir(own), "home")
	if got := w.names(w.snapshotWith(own, "")); got != "data/log.txt\nhome/papers/letter.txt\ninside/log.txt\nnotes.txt\ntidy/kept.txt" {
		t.Errorf("the snapshot has %q", got)
	}
	r.noToken()
}

// The folder alone is no change of the project's; anything else still is, beside it too.
func TestOwnFolderAloneIsNoChange(t *testing.T) {
	ctx := context.Background()
	places := map[string]func(t *testing.T) (repository, string){
		"held": homeInGit,
		"held deeper": func(t *testing.T) (repository, string) {
			r := newRepository(t)
			r.write("notes.txt", "one\n")
			r.commit("init")
			r.write("new/home/.mimamori/credentials.json", falseToken+"\n")
			return r, filepath.Join(r.dir, "new", "home", ".mimamori")
		},
		"changed and followed": func(t *testing.T) (repository, string) {
			r, own := homeInGit(t)
			r.commit("the member's own")
			r.write(".mimamori/credentials.json", "newer\n")
			return r, own
		},
	}
	if walksLinks {
		places["behind a link"] = func(t *testing.T) (repository, string) {
			r, own := projectAndHome(t)
			r.link(own, "new/deep/lead")
			return r, own
		}
	}
	for name, make := range places {
		t.Run(name, func(t *testing.T) {
			r, own := make(t)
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
			guard, err := Unasked(ctx, r.dir, t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			is := func(when string, want bool) {
				t.Helper()
				if got := Clean(ctx, r.dir, own); got != want {
					t.Errorf("%s: Clean says %v", when, got)
				}
				if got := guard.Clean(ctx, r.dir, own); got != want {
					t.Errorf("%s: the guard's Clean says %v", when, got)
				}
				// All that is committed is on main.
				if got := Settled(ctx, r.dir, own, "main"); got != want {
					t.Errorf("%s: Settled says %v", when, got)
				}
				if got := Unshipped(ctx, r.dir, own, "", "", "main"); got == want {
					t.Errorf("%s: Unshipped says %v", when, got)
				}
			}
			is("the folder alone", true)
			r.write("new/beside.txt", "beside\n")
			is("a new file beside it", false)
			r.remove("new/beside.txt")
			r.write("notes.txt", "two\n")
			is("another file changed", false)
			r.git("add", "notes.txt")
			is("another file staged", false)
			r.git("checkout", "-q", "HEAD", "--", "notes.txt")
			is("the folder alone again", true)
			if Clean(ctx, r.dir, filepath.Join(t.TempDir(), ".mimamori")) {
				t.Error("another folder of that name is no change")
			}
		})
	}
}

// A link that leads round to itself can't be followed: it is refused, without a name.
func TestALinkThatCannotBeFollowedIsRefused(t *testing.T) {
	onlyWindows(t)
	ctx := context.Background()
	r, own := projectAndHome(t)
	r.remove("data/log.txt")
	if err := os.Remove(filepath.Join(r.dir, "data")); err != nil {
		t.Fatal(err)
	}
	r.link(filepath.Join(r.dir, "round"), "data")
	r.link(filepath.Join(r.dir, "data"), "round")
	_, err := Snapshot(ctx, r.dir, own, "")
	if !errors.Is(err, ErrLink) || strings.Contains(err.Error(), "data") {
		t.Errorf("a snapshot: %v", err)
	}
	if _, err := Compare(ctx, r.dir, own, "HEAD", false, &mask.Masker{}); !errors.Is(err, ErrLink) {
		t.Errorf("a diff: %v", err)
	}
	if _, err := Restore(ctx, r.dir, own, backRef, "HEAD^{tree}", true); !errors.Is(err, ErrLink) {
		t.Errorf("going back: %v", err)
	}
	if Clean(ctx, r.dir, own) {
		t.Error("a doubt is clean")
	}
}

// The link is made after Linked looked.
func TestALinkMadeSinceIsMissed(t *testing.T) {
	onlyWindows(t)
	r, own := projectAndHome(t)
	held, err := OwnAt(r.dir, own)
	if err != nil {
		t.Fatal(err)
	}
	if held.Missed("notes.txt\x00data/log.txt\x00") {
		t.Error("an ordinary file is in the folder")
	}
	r.link(own, "lead")
	if !held.Missed("notes.txt\x00lead/credentials.json\x00") {
		t.Error("a file behind the link is not in the folder")
	}
}

// Going back writes, writes over and removes nothing through a link, wherever it leads: it is refused, and nothing
// changed.
func TestRestoreGoesThroughNoLink(t *testing.T) {
	onlyWindows(t)
	ctx := context.Background()
	replace := func(r repository, target string) {
		r.remove("data/log.txt")
		if err := os.Remove(filepath.Join(r.dir, "data")); err != nil {
			r.t.Fatal(err)
		}
		r.link(target, "data")
	}
	cases := map[string]func(r repository, elsewhere, own string){
		"it would remove files": func(r repository, elsewhere, _ string) { r.link(elsewhere, "lead") },
		"it would write over a file": func(r repository, elsewhere, _ string) {
			r.git("config", "core.excludesFile", "")
			replace(r, elsewhere)
		},
		"it would write over an ignored file": func(r repository, elsewhere, _ string) {
			replace(r, elsewhere)
			r.write(".git/info/exclude", "data/\n")
			r.git("rm", "-q", "-r", "--cached", "data")
		},
		"it would write in mima's own": func(r repository, _, own string) { replace(r, filepath.Join(own, "files", "other")) },
		"it would write in the project": func(r repository, _, _ string) {
			replace(r, filepath.Join(r.dir, "tidy"))
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			r, own := projectAndHome(t)
			elsewhere := repository{t, t.TempDir()}
			elsewhere.write("log.txt", "elsewhere\n")
			elsewhere.write("deep/more.txt", "elsewhere\n")
			then := r.snapshotWith(own, "refs/mimamori/then")
			set(r, elsewhere.dir, own)
			r.write("notes.txt", "newer\n")
			_, err := Restore(ctx, r.dir, own, backRef, then, true)
			if err == nil || errors.Is(err, ErrHalfway) || strings.Contains(err.Error(), "log") {
				t.Fatalf("got %v", err)
			}
			elsewhere.has(map[string]string{"log.txt": "elsewhere\n", "deep/more.txt": "elsewhere\n"})
			r.has(map[string]string{"notes.txt": "newer\n", "tidy/kept.txt": "kept\n", "tidy/log.txt": "<none>"})
			intact(t, own)
		})
	}
}

// A link that nothing has to go through stays, and what it leads to with it: one to mima's own folder made since, and one
// whose files are as they were.
func TestRestoreLeavesALinkThatIsNotInTheWay(t *testing.T) {
	r, own := projectAndHome(t)
	elsewhere := repository{t, t.TempDir()}
	elsewhere.write("log.txt", "elsewhere\n")
	r.link(elsewhere.dir, "before")
	then := r.snapshotWith(own, "refs/mimamori/then")
	if walksLinks {
		r.link(own, "since")
	}
	r.write("notes.txt", "newer\n")
	r.write("new.txt", "newer\n")
	if _, err := Restore(context.Background(), r.dir, own, backRef, then, true); err != nil {
		t.Fatal(err)
	}
	r.has(map[string]string{"notes.txt": "one\n", "new.txt": "<none>", "before/log.txt": "elsewhere\n"})
	if walksLinks {
		r.has(map[string]string{"since/credentials.json": falseToken + "\n"})
	}
	intact(t, own)
	r.noToken()
}

// Git empties what a junction of a worktree leads to when it removes the worktree, an ignored one without a word.
func TestRemovingAWorktreeLeavesWhatItsLinksLeadTo(t *testing.T) {
	ctx := context.Background()
	r, own := projectAndHome(t)
	elsewhere := repository{t, t.TempDir()}
	elsewhere.write("deep/more.txt", "elsewhere\n")
	r.write(".git/info/exclude", "/ignored*\n")
	// A submodule whose files were never fetched doesn't keep Git from it.
	r.git("update-index", "--add", "--cacheinfo", "160000,"+r.git("rev-parse", "HEAD")+",sub")
	r.git("commit", "-q", "-m", "sub")
	tree := filepath.Join(own, "worktrees", "0b9d6c1e")
	r.git("worktree", "add", "-q", "-b", "mimamori/0b9d6c1e", tree)
	w := repository{t, tree}
	w.link(elsewhere.dir, "ignored/deep/elsewhere")
	w.link(own, "ignored-own")
	if walksLinks {
		w.link(own, "own")
	}
	if !Settled(ctx, tree, own, "main") {
		t.Fatal("the worktree holds work")
	}
	if err := RemoveWorktree(ctx, tree, own, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the worktree is still there: %v", err)
	}
	elsewhere.has(map[string]string{"deep/more.txt": "elsewhere\n"})
	intact(t, own)
}

// A worktree that Git would not remove keeps its links: one that changed while it waited for its turn, or that was never
// Git's to remove.
func TestAWorktreeThatStaysKeepsItsLinks(t *testing.T) {
	cases := map[string]func(r, w repository){
		"a new file":     func(_, w repository) { w.write("late.txt", "late\n") },
		"a changed file": func(_, w repository) { w.write("notes.txt", "late\n") },
		"a staged file": func(_, w repository) {
			w.write("late.txt", "late\n")
			w.git("add", "late.txt")
		},
		"a lock": func(r, w repository) { r.git("worktree", "lock", w.dir) },
		"a submodule": func(_, w repository) {
			w.git("init", "-q", "sub")
			sub := repository{w.t, filepath.Join(w.dir, "sub")}
			sub.write("theirs.txt", "theirs\n")
			sub.commit("init")
			w.commit("sub")
		},
	}
	if walksLinks {
		cases["a file Git follows behind a link"] = func(_, w repository) {
			w.git("add", "-f", "ignored/elsewhere/more.txt")
			w.git("commit", "-q", "-m", "behind")
		}
	}
	for name, late := range cases {
		t.Run(name, func(t *testing.T) {
			r, own := projectAndHome(t)
			elsewhere := repository{t, t.TempDir()}
			elsewhere.write("more.txt", "elsewhere\n")
			r.write(".git/info/exclude", "/ignored\n")
			tree := filepath.Join(own, "worktrees", "0b9d6c1e")
			r.git("worktree", "add", "-q", "-b", "mimamori/0b9d6c1e", tree)
			w := repository{t, tree}
			w.link(elsewhere.dir, "ignored/elsewhere")
			common, err := commonDir(t.Context(), tree)
			if err != nil {
				t.Fatal(err)
			}
			done, err := removals.take(t.Context(), common)
			if err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- RemoveWorktree(context.Background(), tree, own, time.Minute) }()
			late(r, w)
			done()
			err = <-ended
			if err == nil || walksLinks && (strings.Contains(err.Error(), "late") || strings.Contains(err.Error(), "elsewhere")) {
				t.Errorf("got %v", err)
			}
			if behind := name == "a file Git follows behind a link"; behind != errors.Is(err, errFollowed) {
				t.Errorf("the reason is %v", err)
			} else if behind && !Clean(t.Context(), tree, own) {
				t.Error("the worktree looks changed")
			}
			if link, err := walkedInto(filepath.Join(tree, "ignored", "elsewhere")); link != walksLinks || err != nil {
				t.Errorf("its link: %v %v", link, err)
			}
			w.has(map[string]string{"ignored/elsewhere/more.txt": "elsewhere\n"})
			elsewhere.has(map[string]string{"more.txt": "elsewhere\n"})
			if name == "a new file" {
				w.has(map[string]string{"late.txt": "late\n"})
			}
		})
	}
}
