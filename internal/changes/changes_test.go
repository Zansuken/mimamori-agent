package changes

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

type repository struct {
	t   *testing.T
	dir string
}

func (r repository) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r repository) write(path, text string) {
	r.t.Helper()
	file := filepath.Join(r.dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r repository) commit(message string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", message)
}

func newRepository(t *testing.T) repository {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	r := repository{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.git("config", "core.autocrlf", "false")
	return r
}

const numbered = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n"

func compare(t *testing.T, r repository, from string) Changes {
	t.Helper()
	got, err := Compare(context.Background(), r.dir, "", from, false, &mask.Masker{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func file(t *testing.T, c Changes, path string) File {
	t.Helper()
	for _, f := range c.Files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("no %s in %+v", path, c.Files)
	return File{}
}

// What was there before the snapshot, uncommitted or not, stays out; what comes after is in, committed or not, and the
// member's index is untouched.
func TestOnlyWhatChangedSinceTheSnapshot(t *testing.T) {
	r := newRepository(t)
	r.write(".gitignore", "node_modules/\n")
	r.write("a.txt", numbered)
	r.write("gone.txt", "bye\n")
	r.write("old name.txt", numbered)
	r.commit("init")
	r.write("mine.txt", "my own work\n")
	r.write("a.txt", "zero\n"+numbered)
	r.git("add", "a.txt")
	before := r.git("status", "--porcelain")

	from, err := Snapshot(context.Background(), r.dir, "", "refs/mimamori/0b9d6c1e")
	if err != nil {
		t.Fatal(err)
	}
	if after := r.git("status", "--porcelain"); after != before {
		t.Errorf("the index moved:\n%s\nthen\n%s", before, after)
	}
	if c := compare(t, r, from); len(c.Files) != 0 {
		t.Errorf("nothing changed yet: %+v", c.Files)
	}
	if kept := r.git("rev-parse", "refs/mimamori/0b9d6c1e"); kept != from {
		t.Errorf("kept %s, want %s", kept, from)
	}

	r.write("a.txt", "zero\n"+strings.Replace(numbered, "four", "FOUR", 1))
	r.write("new/é.txt", "hello\n")
	r.write("node_modules/x.js", "ignored\n")
	if err := os.Remove(filepath.Join(r.dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	r.git("mv", "old name.txt", "new name.txt")
	r.commit("the agent's")
	r.write("late.txt", "x\n")

	c := compare(t, r, from)
	var all []string
	for _, f := range c.Files {
		all = append(all, fmt.Sprintf("%s %s +%d -%d", f.State, f.Path, f.Added, f.Removed))
	}
	want := "modified a.txt +1 -1|deleted gone.txt +0 -1|added late.txt +1 -0|renamed new name.txt +0 -0|added new/é.txt +1 -0"
	if got := strings.Join(all, "|"); got != want {
		t.Errorf("files\n got %s\nwant %s", got, want)
	}
	if c.Added != 3 || c.Removed != 2 || c.More != 0 || c.Masked {
		t.Errorf("totals %+v", c)
	}
	if f := file(t, c, "new name.txt"); f.From != "old name.txt" || f.Patch == nil || *f.Patch != "" {
		t.Errorf("rename %+v", f)
	}
	patch := *file(t, c, "a.txt").Patch
	if !strings.HasPrefix(patch, "@@ -2,7 +2,7 @@") || !strings.Contains(patch, "\n-four\n+FOUR\n") {
		t.Errorf("patch %q", patch)
	}
	if patch := *file(t, c, "late.txt").Patch; patch != "@@ -0,0 +1 @@\n+x\n" {
		t.Errorf("added patch %q", patch)
	}
}

// A comparison leaves nothing behind in the member's repository.
func TestComparingWritesNoObject(t *testing.T) {
	r := newRepository(t)
	r.write("a.txt", numbered)
	r.commit("init")
	r.write("b.txt", "new\n")
	before := r.git("count-objects")
	if c := compare(t, r, "HEAD"); len(c.Files) != 1 {
		t.Fatalf("files %+v", c.Files)
	}
	if after := r.git("count-objects"); after != before {
		t.Errorf("objects %s, then %s", before, after)
	}
}

func TestWhatHasNoPatch(t *testing.T) {
	r := newRepository(t)
	r.write(".env", "DB=old\n")
	r.write("config.ts", "export {}\n")
	r.commit("init")
	r.write(".env", "DB=SECRET-HOST\n")
	r.write("app/.env.local", "KEY=SECRET-LOCAL\n")
	r.write("logo.bin", "\x00\x01\x02")
	r.write("large.txt", strings.Repeat("a line of text\n", MaxPatch/10))
	r.write("minified.js", strings.Repeat("x", MaxPatch+1))
	r.write("config.ts", "export const apiKey = \"SECRET-KEY-1\"\n")
	c := compare(t, r, "HEAD")
	for path, omitted := range map[string]string{".env": OmittedSecret, "app/.env.local": OmittedSecret, "logo.bin": OmittedBinary,
		"large.txt": OmittedLarge, "minified.js": OmittedLarge} {
		if f := file(t, c, path); f.Patch != nil || f.Omitted != omitted {
			t.Errorf("%s: omitted %q, patch %v", path, f.Omitted, f.Patch != nil)
		}
	}
	if f := file(t, c, ".env"); f.Added != 1 || f.Removed != 1 {
		t.Errorf(".env keeps its counts: %+v", f)
	}
	f := file(t, c, "config.ts")
	if !c.Masked || f.Patch == nil || !strings.Contains(*f.Patch, `apiKey = "[masked]"`) {
		t.Errorf("masked %v %+v", c.Masked, f)
	}
	for _, f := range c.Files {
		if f.Patch != nil && strings.Contains(*f.Patch, "SECRET-") {
			t.Errorf("a secret leaked in %s", f.Path)
		}
	}
}

// 512 KB in all, then names and counts; 300 files, then a number.
func TestLimits(t *testing.T) {
	r := newRepository(t)
	r.commit("init")
	const lines = 3_500 // of 17 bytes in a patch: a little under 60 KB
	for i := range 12 {
		r.write(fmt.Sprintf("big-%02d.txt", i), strings.Repeat("0123456789abcde\n", lines))
	}
	for i := range MaxFiles {
		r.write(fmt.Sprintf("small/%03d.txt", i), "x\n")
	}
	c := compare(t, r, "HEAD")
	if len(c.Files) != MaxFiles || c.More != 12 || c.Added != 12*lines+MaxFiles {
		t.Errorf("%d files, %d more, +%d", len(c.Files), c.More, c.Added)
	}
	total, large := 0, 0
	for _, f := range c.Files {
		if f.Patch != nil {
			total += len(*f.Patch)
		} else if f.Omitted == OmittedLarge {
			large++
		}
	}
	if total > MaxTotal || large != 4 {
		t.Errorf("%d bytes of patches, %d left out", total, large)
	}
}

// Content that looks like a diff's own headers stays content, and an empty line keeps its mark.
func TestAPatchOfAPatch(t *testing.T) {
	r := newRepository(t)
	r.git("config", "diff.suppressBlankEmpty", "true")
	r.git("config", "diff.noprefix", "true")
	r.write("a.diff", "\nx\n")
	r.commit("init")
	r.write("a.diff", "\nx\ndiff --git a/a b/b\n@@ -1 +1 @@\n")
	r.write("b.txt", "b\n")
	c := compare(t, r, "HEAD")
	if len(c.Files) != 2 || *c.Files[0].Patch != "@@ -1,2 +1,4 @@\n \n x\n+diff --git a/a b/b\n+@@ -1 +1 @@\n" || *c.Files[1].Patch != "@@ -0,0 +1 @@\n+b\n" {
		t.Errorf("files %q %q", *c.Files[0].Patch, *c.Files[1].Patch)
	}
}

// The start is where the branch left its base, or the remote's copy of it when the branch follows that one.
func TestStart(t *testing.T) {
	ctx := context.Background()
	r := newRepository(t)
	r.commit("one")
	first := r.git("rev-parse", "HEAD")
	if got := Branch(ctx, r.dir); got != "main" {
		t.Errorf("branch %q", got)
	}
	r.git("checkout", "-q", "-b", "work")
	r.commit("two")
	if got := Start(ctx, r.dir, "main", "fallback"); got != first {
		t.Errorf("start %s, want %s", got, first)
	}
	// The remote's main moved on, and the branch was rebased on it.
	second := r.git("rev-parse", "HEAD")
	r.git("update-ref", "refs/remotes/origin/main", second)
	r.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	r.commit("three")
	if got := Start(ctx, r.dir, "main", "fallback"); got != second {
		t.Errorf("start %s, want %s", got, second)
	}
	if got := Start(ctx, r.dir, "deleted", "fallback"); got != "fallback" {
		t.Errorf("start %s", got)
	}
	if got := strings.Join(Into(ctx, r.dir, "dev"), ","); got != "dev,main" {
		t.Errorf("into %s", got)
	}
	if got := strings.Join(Into(ctx, r.dir, "main"), ","); got != "main" {
		t.Errorf("into %s", got)
	}
	r.git("checkout", "-q", "--detach")
	if got := Branch(ctx, r.dir); got != "" {
		t.Errorf("detached %q", got)
	}
}

func TestSettled(t *testing.T) {
	ctx := context.Background()
	r := newRepository(t)
	r.write(".gitignore", "dist\n")
	r.commit("one")
	r.git("checkout", "-q", "-b", "work")
	check := func(what string, want bool) {
		t.Helper()
		if got := Settled(ctx, r.dir, "", "main"); got != want {
			t.Errorf("%s: settled %v", what, got)
		}
	}
	check("nothing done", true)
	r.write("dist/x", "built")
	check("an ignored file", true)
	r.write("new.txt", "x")
	check("an untracked file", false)
	r.commit("work")
	check("a commit of its own", false)
	r.git("update-ref", "refs/remotes/origin/work", "HEAD")
	check("pushed", true)
	r.write("new.txt", "edited")
	check("edited", false)
	if Settled(ctx, t.TempDir(), "", "main") {
		t.Error("no repository: never settled")
	}
}

func TestNoRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	if InRepository(context.Background(), dir) {
		t.Error("not a repository")
	}
	if _, err := Snapshot(context.Background(), dir, "", ""); err == nil {
		t.Error("a snapshot of no repository")
	}
}

// A secret is known by the name it is given in one file: its value alone in another, even listed before, is masked too.
func TestASecretIsMaskedInEveryFile(t *testing.T) {
	r := newRepository(t)
	r.commit("init")
	r.write("a.txt", "secret-demo-12345\n")
	r.write("b.ts", "export const apiKey = \"secret-demo-12345\"\n")
	c := compare(t, r, "HEAD")
	if patch := *file(t, c, "a.txt").Patch; patch != "@@ -0,0 +1 @@\n+[masked]\n" {
		t.Errorf("patch %q", patch)
	}
}

func TestGitHubRepo(t *testing.T) {
	const ours = "github.com/acme/api"
	for url, want := range map[string]string{
		"https://github.com/acme/api.git": ours, "git@github.com:acme/api.git": ours, "ssh://git@ssh.github.com:443/acme/api.git": ours,
		"git@github.com-work:acme/api.git": ours, "https://me:x@github.com/acme/api/": ours,
		"https://github.acme.com/acme/api": "github.acme.com/acme/api", "https://acme.ghe.com/acme/api": "acme.ghe.com/acme/api",
		"https://gitlab.com/github.com/api": "", "git@gitlab.com:acme/api.git": "", "/srv/github.com/api.git": "",
		"C:/code/github.com/api": "", "https://github.com/acme": "", "": "",
	} {
		if got := gitHubRepo(url); got != want {
			t.Errorf("%q: %q", url, got)
		}
	}
}

func TestUnshipped(t *testing.T) {
	r, ctx := newRepository(t), context.Background()
	r.commit("init")
	bare := t.TempDir()
	r.git("init", "-q", "--bare", bare)
	if got := Remote(ctx, r.dir, "mimamori/1"); got != "" {
		t.Errorf("no remote: %q", got)
	}
	r.git("remote", "add", "origin", bare)
	base := Branch(ctx, r.dir)
	r.git("switch", "-q", "-c", "mimamori/1")
	remote := Remote(ctx, r.dir, "mimamori/1")
	step := func(what string, want bool) {
		t.Helper()
		if got := Unshipped(ctx, r.dir, "", remote, "mimamori/1", base); got != want {
			t.Errorf("%s: %v", what, got)
		}
	}
	step("nothing yet", false)
	r.write("a.txt", "x\n")
	step("a change", true)
	r.commit("one")
	step("a commit", true)
	r.git("push", "-q", "origin", "HEAD:refs/heads/mimamori/1")
	step("pushed", false)
	r.write("a.txt", "y\n")
	r.commit("two")
	step("a later commit", true)
}
