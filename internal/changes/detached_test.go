package changes

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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
	if got := start1(ctx, d.tree.dir, own); got != d.old {
		t.Errorf("start %s, want the old commit %s", got, d.old)
	}
	// The agent fetched and put its branch on origin/dev, and wrote nothing: that is no change of the thread's.
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	start := start1(ctx, d.tree.dir, own)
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
		start := start1(ctx, d.tree.dir, own)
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
		if got := start1(ctx, r.dir, "main"); got != "" {
			t.Errorf("start %q", got)
		}
	})
	t.Run("no origin branch shares a commit", func(t *testing.T) {
		r := newRepository(t)
		r.commit("one")
		// A branch of origin whose history is another's.
		unrelated := r.git("commit-tree", "-m", "alone", r.git("mktree"))
		r.git("update-ref", "refs/remotes/origin/other", unrelated)
		if got := start1(ctx, r.dir, "main"); got != "" {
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
		if got := start1(ctx, d.tree.dir, "mimamori/aaaaaaaa"); got != "" {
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
	start := start1(ctx, d.tree.dir, own)
	got := DetachedInto(ctx, d.tree.dir, start)
	if strings.Join(got, ",") != "dev,main" {
		t.Errorf("into %v, want dev and the default branch main", got)
	}
	// Nothing was ever offered twice, nor more than two, nor the thread's own branch.
	d.tree.git("push", "-q", "origin", "mimamori/aaaaaaaa:refs/heads/other-1", "mimamori/aaaaaaaa:refs/heads/other-2")
	d.tree.git("fetch", "-q", "origin")
	if got := DetachedInto(ctx, d.tree.dir, start); len(got) > 2 || slicesContain(got, own) {
		t.Errorf("into %v", got)
	}
}

// start1 is DetachedStart's commit alone.
func start1(ctx context.Context, dir, own string) string {
	start, _ := DetachedStart(ctx, dir, own)
	return start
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

// A teammate's branch closer to the thread's start than dev must not take dev's place, nor be named: only dev and the
// default branch are offered (a branch name leaves the machine, and a teammate's is not the thread's to tell).
func TestADetachedClonesPullRequestNeverNamesAnotherBranch(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	// alice/secret is one commit above the clone's old commit; dev is two above main, which holds the old commit.
	d.clone.git("checkout", "-q", "-b", "alice/secret", d.old)
	d.clone.write("alice.txt", "a\n")
	d.clone.commit("alice")
	d.clone.git("push", "-q", "origin", "alice/secret")
	d.clone.git("checkout", "-q", "--detach", d.old)
	d.tree.git("fetch", "-q", "origin")
	start := start1(ctx, d.tree.dir, own)
	if got := strings.Join(DetachedInto(ctx, d.tree.dir, d.old), ","); got != "dev,main" {
		t.Errorf("into %s (start %s), want dev,main", got, start)
	}
	// Tied branches: many branches at the same distance change nothing.
	for _, name := range []string{"t1", "t2", "t3"} {
		d.clone.git("push", "-q", "origin", "alice/secret:refs/heads/"+name)
	}
	d.tree.git("fetch", "-q", "origin")
	if got := strings.Join(DetachedInto(ctx, d.tree.dir, d.old), ","); got != "dev,main" {
		t.Errorf("tied: into %s, want dev,main", got)
	}
	// dev doesn't hold the start (a thread that left it): only the default branch.
	d.tree.git("checkout", "-q", "-b", "elsewhere", d.old)
	d.tree.write("x.txt", "x\n")
	d.tree.commit("x")
	x := d.tree.git("rev-parse", "HEAD")
	if got := strings.Join(DetachedInto(ctx, d.tree.dir, x), ","); got != "main" {
		t.Errorf("a start dev doesn't hold: into %s, want main", got)
	}
	// No dev on the remote at all.
	d.tree.git("update-ref", "-d", "refs/remotes/origin/dev")
	if got := strings.Join(DetachedInto(ctx, d.tree.dir, d.old), ","); got != "main" {
		t.Errorf("no dev: into %s, want main", got)
	}
}

// Of the commits it shares with origin, the thread starts at the one all the others lead up to; two that don't lead to
// each other can't be told apart, so nothing is said.
func TestADetachedStartIsTheOneEveryOtherSharedCommitLeadsTo(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	// A teammate's branch from a commit older than dev's tip, and another from main: merged into the thread's branch.
	d.clone.git("checkout", "-q", "-b", "x", d.old)
	d.clone.write("x.txt", "x\n")
	d.clone.commit("x")
	d.clone.git("checkout", "-q", "-b", "y", d.old)
	d.clone.write("y.txt", "y\n")
	d.clone.commit("y")
	d.clone.git("push", "-q", "origin", "x", "y")
	d.clone.git("checkout", "-q", "--detach", d.old)
	d.tree.git("fetch", "-q", "origin")
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	// A commit of its own made from an older commit, merged in: that base is an ancestor of dev's tip, so the start stays
	// dev's tip, and the merged commit is the thread's.
	d.tree.git("checkout", "-q", "-b", "side", d.old)
	d.tree.write("side.txt", "s\n")
	d.tree.commit("side")
	d.tree.git("checkout", "-q", own)
	d.tree.git("merge", "-q", "--no-edit", "side")
	if got := start1(ctx, d.tree.dir, own); got != d.dev {
		t.Errorf("start %s, want dev's tip %s", got, d.dev)
	}
	// A teammate's pushed branch merged in is shared with origin too, and dev's tip does not lead to its tip, nor the
	// reverse: nothing is said, whichever is newer.
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	d.tree.git("merge", "-q", "--no-edit", "origin/x")
	if got, n := DetachedStart(ctx, d.tree.dir, own); got != "" || n == 0 {
		t.Errorf("start %q of %d branches: told apart by their date", got, n)
	}
	// Merging both x and y, with a thread that left dev: two shared commits that lead to neither.
	d.tree.git("reset", "-q", "--hard", d.old)
	d.tree.git("merge", "-q", "--no-edit", "origin/x", "origin/y")
	d.tree.git("update-ref", "-d", "refs/remotes/origin/dev")
	d.tree.git("update-ref", "-d", "refs/remotes/origin/main")
	if got, n := DetachedStart(ctx, d.tree.dir, own); got != "" || n == 0 {
		t.Errorf("start %q of %d branches: two commits that lead to neither were told apart by their date", got, n)
	}
}

// With no branch of origin's at all there is nothing to compare with: the caller keeps the commit the worktree was made
// from. Unrelated histories are another thing, which the tests above settle.
func TestADetachedStartWithNoOriginBranchSaysSo(t *testing.T) {
	ctx := context.Background()
	r := newRepository(t)
	r.commit("one")
	if start, n := DetachedStart(ctx, r.dir, "main"); start != "" || n != 0 {
		t.Errorf("start %q of %d branches", start, n)
	}
}

// The thread's own branch pushed under another name, or upstream of it, is left out too.
func TestADetachedStartLeavesOutWhereTheBranchIsPushedAndTracked(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	d.tree.write("mine.txt", "mine\n")
	d.tree.commit("mine")
	// Pushed as another name, and tracked.
	d.tree.git("push", "-q", "origin", own+":refs/heads/other-name")
	d.tree.git("branch", "-q", "--set-upstream-to=origin/other-name", own)
	got, _ := DetachedStart(ctx, d.tree.dir, own)
	if got != d.dev {
		t.Errorf("start %s, want dev's tip %s: its work pushed under another name was taken for shared", got, d.dev)
	}
	if files := compare(t, d.tree, got).Files; len(files) != 1 || files[0].Path != "mine.txt" {
		t.Errorf("files %+v", files)
	}
	// Pushed to a branch named otherwise by `push.default`'s own rule: `@{push}`.
	d.tree.git("config", "branch."+own+".pushRemote", "origin")
	d.tree.git("config", "push.default", "upstream")
	if got, _ := DetachedStart(ctx, d.tree.dir, own); got != d.dev {
		t.Errorf("start %s with push.default upstream", got)
	}
}

// A repository with many branches costs a handful of git commands, not one or two for each: the start and the choices of a
// pull request are the same, and fast.
func TestADetachedStartDoesNotRunGitForEachBranch(t *testing.T) {
	ctx := context.Background()
	d := newDetached(t)
	own := Branch(ctx, d.tree.dir)
	var refs strings.Builder
	for i := 0; i < 1500; i++ {
		refs.WriteString("create refs/remotes/origin/feature/" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "-" + itoa(i) + " " + d.main + "\n")
	}
	cmd := exec.Command("git", "-C", d.tree.dir, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(refs.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d.tree.git("reset", "-q", "--hard", "origin/dev")
	began := time.Now()
	start, branches := DetachedStart(ctx, d.tree.dir, own)
	into := DetachedInto(ctx, d.tree.dir, start)
	if start != d.dev || branches < 1500 || strings.Join(into, ",") != "dev,main" {
		t.Errorf("start %s of %d branches, into %v", start, branches, into)
	}
	// Some thirty git commands at the most would do: a command for each of 1,500 branches would take far longer.
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
