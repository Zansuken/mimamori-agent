package changes

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// detached builds what MIM-244 saw: a remote whose `main` is behind its `dev`, a clone left on an old commit with no
// branch, and a thread's worktree whose branch was made from that commit and then moved to the remote's latest `dev`.
type detached struct {
	remote, clone, tree repository
	old, main, dev      string
}

func newDetached(t *testing.T) detached {
	t.Helper()
	seed := newRepository(t)
	seed.commit("old")
	old := seed.git("rev-parse", "HEAD")
	seed.commit("main moves")
	main := seed.git("rev-parse", "HEAD")
	seed.git("checkout", "-q", "-b", "dev")
	seed.write("dev/one.txt", "1\n")
	seed.commit("dev one")
	seed.write("dev/two.txt", "2\n")
	seed.commit("dev two")
	dev := seed.git("rev-parse", "HEAD")
	remote := repository{t, filepath.Join(t.TempDir(), "origin.git")}
	if out, err := runGit(t, "", "init", "-q", "--bare", remote.dir); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	seed.git("remote", "add", "origin", remote.dir)
	seed.git("push", "-q", "origin", "main", "dev")
	remote.git("symbolic-ref", "HEAD", "refs/heads/main")
	clone := repository{t, filepath.Join(t.TempDir(), "clone")}
	if out, err := runGit(t, "", "clone", "-q", remote.dir, clone.dir); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	clone.git("config", "core.autocrlf", "false")
	clone.git("checkout", "-q", "--detach", old)
	tree := repository{t, filepath.Join(t.TempDir(), "tree")}
	clone.git("worktree", "add", "-q", "-b", "mimamori/aaaaaaaa", tree.dir, old)
	return detached{remote: remote, clone: clone, tree: tree, old: old, main: main, dev: dev}
}

func TestADetachedCloneStartsAtTheLatestCommitOriginShares(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	if Branch(ctx, d.clone.dir) != "" || own != "mimamori/aaaaaaaa" {
		t.Fatalf("branches %q %q", Branch(ctx, d.clone.dir), own)
	}
	// Made from the old commit, which origin's main and dev both hold.
	if got := DetachedStart(ctx, d.tree.dir, own); got != d.old {
		t.Errorf("start %s, want the old commit %s", got, d.old)
	}
	// The agent fetched and put its branch on origin/dev, and wrote nothing: that is no change of the thread's.
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	start := DetachedStart(ctx, d.tree.dir, own)
	if start != d.dev {
		t.Fatalf("start %s, want origin/dev %s", start, d.dev)
	}
	if got := compare(t, d.tree, start); len(got.Files) != 0 || got.More != 0 || got.Added != 0 {
		t.Errorf("files %+v: all that dev gained is shown", got)
	}
	// What the old way (the commit the worktree was made from) said.
	if got := compare(t, d.tree, d.old); len(got.Files) == 0 {
		t.Error("the old start no longer shows dev's files: this test proves nothing")
	}
	// One change of its own, then pushed: its own pushed branch is left out, so the change doesn't vanish.
	d.tree.write("mine.txt", "mine\n")
	d.tree.commit("mine")
	for _, pushed := range []bool{false, true} {
		if pushed {
			d.tree.git("push", "-q", "origin", own)
		}
		start := DetachedStart(ctx, d.tree.dir, own)
		got := compare(t, d.tree, start)
		if start != d.dev || len(got.Files) != 1 || got.Files[0].Path != "mine.txt" {
			t.Errorf("pushed %v: start %s, files %+v", pushed, start, got.Files)
		}
	}
}

func TestADetachedClonesStartCantBeTold(t *testing.T) {
	ctx := context.Background()
	t.Run("no remote", func(t *testing.T) {
		r := newRepository(t)
		r.commit("one")
		if got := DetachedStart(ctx, r.dir, "main"); got != "" {
			t.Errorf("start %q", got)
		}
	})
	t.Run("no origin branch shares a commit", func(t *testing.T) {
		r := newRepository(t)
		r.commit("one")
		// A branch of origin whose history is another's.
		unrelated := r.git("commit-tree", "-m", "alone", r.git("mktree"))
		r.git("update-ref", "refs/remotes/origin/other", unrelated)
		if got := DetachedStart(ctx, r.dir, "main"); got != "" {
			t.Errorf("start %q", got)
		}
	})
	t.Run("only its own pushed branch", func(t *testing.T) {
		d := newDetached(t)
		d.tree.commit("mine")
		d.tree.git("push", "-q", "origin", "mimamori/aaaaaaaa")
		for _, name := range []string{"main", "dev"} {
			d.tree.git("update-ref", "-d", "refs/remotes/origin/"+name)
		}
		if got := DetachedStart(ctx, d.tree.dir, "mimamori/aaaaaaaa"); got != "" {
			t.Errorf("start %q: its own pushed branch counts as shared", got)
		}
	})
}

func TestADetachedClonesPullRequestMayGoIntoDev(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	d.tree.write("mine.txt", "mine\n")
	d.tree.commit("mine")
	d.tree.git("push", "-q", "origin", own)
	start := DetachedStart(ctx, d.tree.dir, own)
	got := DetachedInto(ctx, d.tree.dir, own, start)
	if strings.Join(got, ",") != "dev,main" {
		t.Errorf("into %v, want dev and the default branch main", got)
	}
	// Nothing was ever offered twice, nor more than two, nor the thread's own branch.
	d.tree.git("push", "-q", "origin", "mimamori/aaaaaaaa:refs/heads/other-1", "mimamori/aaaaaaaa:refs/heads/other-2")
	d.tree.git("fetch", "-q", "origin")
	if got := DetachedInto(ctx, d.tree.dir, own, start); len(got) > 2 || slicesContain(got, own) {
		t.Errorf("into %v", got)
	}
}

func slicesContain(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func runGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}
