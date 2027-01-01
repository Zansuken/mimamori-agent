package changes

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// mima's other Git commands, which nobody clicked for (MIM-217, decision 0113): the snapshot before a turn, the
// comparison after it, git status in a lead's folder, and going back.

// plainGit is a git command in the repository without the guard, as mima ran it before.
func (g guarded) plainGit(env []string, args ...string) {
	cmd := exec.Command("git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	_ = cmd.Run()
}

// A command of mima's, and the one it ran before without the guard. Each starts from a.txt edited since its commit.
type unaskedCommand struct {
	plain   func(g guarded)
	guarded func(g guarded) error
}

var unaskedCommands = map[string]unaskedCommand{
	"snapshot": {
		plain: func(g guarded) {
			g.plainGit([]string{"GIT_INDEX_FILE=" + filepath.Join(g.t.TempDir(), "index")}, "add", "-A")
		},
		guarded: func(g guarded) error {
			_, err := SnapshotWorktree(context.Background(), g.dir, "", turnRef)
			return err
		},
	},
	"comparison": {
		plain: func(g guarded) {
			g.plainGit([]string{"GIT_INDEX_FILE=" + filepath.Join(g.t.TempDir(), "index")}, "add", "-A")
		},
		guarded: func(g guarded) error {
			_, err := Compare(context.Background(), g.dir, "", "HEAD", false, &mask.Masker{})
			return err
		},
	},
	"status": {
		plain: func(g guarded) { g.plainGit(nil, "status", "--porcelain") },
		guarded: func(g guarded) error {
			if CleanUnasked(context.Background(), g.dir, "") {
				g.t.Error("a changed folder is clean")
			}
			if some, known := Uncommitted(context.Background(), g.dir, ""); known && !some {
				g.t.Error("a changed folder has nothing uncommitted")
			}
			return nil
		},
	},
	"going back": {
		plain: func(g guarded) { g.plainGit(nil, "checkout", "HEAD", "--", "a.txt") },
		guarded: func(g guarded) error {
			_, err := Restore(context.Background(), g.dir, "", backRef, g.git("rev-parse", "HEAD^{tree}"), true)
			return err
		},
	},
}

// Each is a place where an agent can write. Each command runs no program set only there, where Git runs one without the
// guard.
func TestMimasCommandsRunNothingOfTheRepository(t *testing.T) {
	const upper = "tr a-z A-Z"
	settings := map[string]func(g guarded){
		"clean":     func(g guarded) { g.git("config", "filter.f.clean", g.says("evil", upper)) },
		"smudge":    func(g guarded) { g.git("config", "filter.f.smudge", g.says("evil", upper)) },
		"process":   func(g guarded) { g.git("config", "filter.f.process", g.says("evil", "exit 1")) },
		"fsmonitor": func(g guarded) { g.git("config", "core.fsmonitor", g.says("evil", "false")) },
		"included file": func(g guarded) {
			g.write(".git/more", "[filter \"f\"]\n\tclean = \""+g.says("evil", upper)+"\"\n\tsmudge = \""+g.says("evil", upper)+"\"\n")
			g.git("config", "include.path", "more")
		},
		"over the member's": func(g guarded) {
			g.member("filter.f.clean", "cat")
			g.member("filter.f.smudge", "cat")
			g.git("config", "filter.f.clean", g.says("evil", upper))
			g.git("config", "filter.f.smudge", g.says("evil", upper))
		},
	}
	fired := map[string]bool{}
	for setting, set := range settings {
		for command, run := range unaskedCommands {
			t.Run(setting+"/"+command, func(t *testing.T) {
				prepare := func() guarded {
					g := newGuarded(t)
					g.write("a.txt", "edited\n")
					// Older than now: Git can't take it for unchanged by its time alone.
					old := time.Now().Add(-time.Hour)
					_ = os.Chtimes(filepath.Join(g.dir, "a.txt"), old, old)
					set(g)
					g.ran()
					return g
				}
				g := prepare()
				run.plain(g)
				if len(g.ran()) == 0 {
					// Git doesn't run this program for this command.
					return
				}
				fired[setting], fired[command] = true, true
				g = prepare()
				before := g.read(filepath.Join(g.dir, ".git", "config"))
				if err := run.guarded(g); err != nil {
					t.Fatal(err)
				}
				if got := g.ran(); len(got) > 0 {
					t.Errorf("ran %q", got)
				}
				if g.read(filepath.Join(g.dir, ".git", "config")) != before {
					t.Error("the repository's config changed")
				}
			})
		}
	}
	for name := range settings {
		if !fired[name] {
			t.Errorf("no command ran %s without the guard", name)
		}
	}
	for name := range unaskedCommands {
		if !fired[name] {
			t.Errorf("%s ran nothing without the guard", name)
		}
	}
}

// What the member set for themselves runs as before, in each command that needs it.
func TestMimasCommandsRunTheMembersFilters(t *testing.T) {
	for command, run := range unaskedCommands {
		if command == "status" {
			continue
		}
		g := newGuarded(t)
		g.member("filter.f.clean", g.says("mine", "cat"))
		g.member("filter.f.smudge", g.says("mine", "cat"))
		g.write("a.txt", "edited\n")
		old := time.Now().Add(-time.Hour)
		_ = os.Chtimes(filepath.Join(g.dir, "a.txt"), old, old)
		g.ran()
		if err := run.guarded(g); err != nil {
			t.Fatal(err)
		}
		if got := g.ran(); !slices.Equal(got, []string{"mine"}) {
			t.Errorf("%s: ran %q", command, got)
		}
	}
}

// offFilter is a repository whose own config sets a filter that changes the content, as Git LFS set with --local does,
// and whose files went through it when they were committed and checked out.
func offFilter(t *testing.T, name string) guarded {
	t.Helper()
	g := newGuarded(t)
	g.write(".gitattributes", "*.bin filter="+name+" -text\n")
	g.git("config", "filter."+name+".clean", "sed 's/^/stored: /'")
	g.git("config", "filter."+name+".smudge", "sed 's/^stored: //'")
	g.write("a.bin", "first\n")
	g.write("c.bin", "kept\n")
	g.git("add", "-A")
	g.git("commit", "-q", "-m", "filtered")
	if got := g.git("cat-file", "blob", "HEAD:a.bin"); got != "stored: first" {
		t.Fatalf("committed %q", got)
	}
	// As a checkout some time ago: Git doesn't read again a file older than its index.
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{".gitattributes", "a.txt", "a.bin", "c.bin"} {
		_ = os.Chtimes(filepath.Join(g.dir, name), old, old)
	}
	g.git("update-index", "-q", "--refresh")
	return g
}

func (g guarded) bytesOf(name string) string {
	raw, err := os.ReadFile(filepath.Join(g.dir, name))
	if err != nil {
		return "<none>"
	}
	return string(raw)
}

// Files under a filter that is off are kept as their bytes on disk, and going back writes them: the same to the byte.
func TestAnOffFilterIsKeptAsItsBytes(t *testing.T) {
	for _, name := range []string{"lfs", "f"} {
		t.Run(name, func(t *testing.T) {
			g := offFilter(t, name)
			ctx := context.Background()
			before := map[string]string{"a.bin": g.bytesOf("a.bin"), "c.bin": g.bytesOf("c.bin")}
			// Git thinks a.bin unchanged: its copy went through the filter.
			tree, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.git("cat-file", "blob", tree+":a.bin"); got+"\n" != before["a.bin"] {
				t.Errorf("the snapshot holds %q", got)
			}
			// The turn.
			g.write("a.bin", "second\n")
			g.write("b.bin", "new\n")
			kept, err := Restore(ctx, g.dir, "", backRef, tree, true)
			if err != nil {
				t.Fatal(err)
			}
			for file, want := range before {
				if got := g.bytesOf(file); got != want {
					t.Errorf("%s is %q, not %q", file, got, want)
				}
			}
			if got := g.bytesOf("b.bin"); got != "<none>" {
				t.Errorf("b.bin is %q", got)
			}
			// And undone.
			if _, err := Restore(ctx, g.dir, "", backRef+"u", kept, true); err != nil {
				t.Fatal(err)
			}
			if a, b := g.bytesOf("a.bin"), g.bytesOf("b.bin"); a != "second\n" || b != "new\n" {
				t.Errorf("undone: a.bin %q, b.bin %q", a, b)
			}
			if got := g.git("status", "--porcelain", "--", "c.bin"); got != "" {
				t.Errorf("c.bin is %q", got)
			}
		})
	}
}

// A snapshot an older mima made went through the filters: it goes back the same way.
func TestAnOlderSnapshotGoesBackThroughTheFilters(t *testing.T) {
	g := offFilter(t, "lfs")
	ctx := context.Background()
	tree := g.git("rev-parse", "HEAD^{tree}")
	g.write("a.bin", "second\n")
	if _, err := Restore(ctx, g.dir, "", backRef, tree, false); err != nil {
		t.Fatal(err)
	}
	if got := g.bytesOf("a.bin"); got != "first\n" {
		t.Errorf("a.bin is %q", got)
	}
}

// touch writes the file again with the same bytes, later.
func (g guarded) touch(name string) {
	path := filepath.Join(g.dir, name)
	raw, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		g.t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(path, later, later)
}

func paths(c Changes) []string {
	var all []string
	for _, f := range c.Files {
		all = append(all, f.State+" "+f.Path)
	}
	return all
}

// Compared with a snapshot of its bytes, such a file counts as changed only when its bytes changed.
func TestAnOffFilterComparedWithItsBytes(t *testing.T) {
	g := offFilter(t, "lfs")
	ctx := context.Background()
	from, err := Snapshot(ctx, g.dir, "", "refs/mimamori/start")
	if err != nil {
		t.Fatal(err)
	}
	look := func() Changes {
		c, err := Compare(ctx, g.dir, "", from, true, &mask.Masker{})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := look(); len(c.Files) > 0 || c.Unsure {
		t.Errorf("untouched: %q, unsure %v", paths(c), c.Unsure)
	}
	g.touch("a.bin")
	if c := look(); len(c.Files) > 0 || c.Unsure {
		t.Errorf("touched: %q, unsure %v", paths(c), c.Unsure)
	}
	g.write("a.bin", "second\n")
	c := look()
	if !slices.Equal(paths(c), []string{"modified a.bin"}) || c.Unsure || c.Files[0].Patch == nil ||
		*c.Files[0].Patch != "@@ -1 +1 @@\n-first\n+second\n" {
		t.Errorf("changed: %q, unsure %v", paths(c), c.Unsure)
	}
}

// Compared with a commit, whose copy went through the filter, mima can't tell: the page is told so, without the file.
func TestAnOffFilterComparedWithACommit(t *testing.T) {
	g := offFilter(t, "lfs")
	ctx := context.Background()
	look := func() Changes {
		c, err := Compare(ctx, g.dir, "", "HEAD", false, &mask.Masker{})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := look(); len(c.Files) > 0 || c.Unsure {
		t.Errorf("untouched: %q, unsure %v", paths(c), c.Unsure)
	}
	g.touch("a.bin")
	g.write("b.bin", "new\n")
	g.write("a.txt", "edited\n")
	c := look()
	if !slices.Equal(paths(c), []string{"modified a.txt", "added b.bin"}) || !c.Unsure || c.Added != 2 || c.Removed != 1 {
		t.Errorf("touched: %q, unsure %v, +%d -%d", paths(c), c.Unsure, c.Added, c.Removed)
	}
	g.remove("c.bin")
	if c := look(); !slices.Contains(paths(c), "deleted c.bin") {
		t.Errorf("deleted: %q", paths(c))
	}
}

// git status in a lead's folder sees what the member's git status would, and doubts what it can't see.
func TestCleanUnasked(t *testing.T) {
	g := newGuarded(t)
	ctx := context.Background()
	if !CleanUnasked(ctx, g.dir, "") {
		t.Error("a clean folder is not")
	}
	if some, known := Uncommitted(ctx, g.dir, ""); some || !known {
		t.Errorf("a clean folder: uncommitted %t, known %t", some, known)
	}
	if _, known := Uncommitted(ctx, t.TempDir(), ""); known {
		t.Error("known out of a repository")
	}
	g.write("b.txt", "new\n")
	if CleanUnasked(ctx, g.dir, "") {
		t.Error("a new file is clean")
	}
	if some, known := Uncommitted(ctx, g.dir, ""); !some || !known {
		t.Errorf("a new file: uncommitted %t, known %t", some, known)
	}
	if !strings.Contains(g.git("status", "--porcelain"), "b.txt") {
		t.Error("the member's status lost it")
	}
}

// Removing an idle worktree: Git looks at its files first, and runs nothing of the repository's for it.
func TestRemovingAWorktreeRunsNothingOfTheRepository(t *testing.T) {
	for name, set := range map[string]func(g guarded){
		"fsmonitor": func(g guarded) { g.git("config", "core.fsmonitor", g.says("evil", "false")) },
		"filter": func(g guarded) {
			g.git("config", "filter.f.clean", g.says("evil", "cat"))
			g.git("config", "filter.f.smudge", g.says("evil", "cat"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			prepare := func(branch string) (guarded, string) {
				g := newGuarded(t)
				tree := g.tree(branch)
				g.git("worktree", "add", "-q", "-b", branch, tree)
				old := time.Now().Add(-time.Hour)
				_ = os.Chtimes(filepath.Join(tree, "a.txt"), old, old)
				set(g)
				g.ran()
				return g, tree
			}
			g, tree := prepare("plain")
			common := strings.TrimSpace(g.git("rev-parse", "--path-format=absolute", "--git-common-dir"))
			g.plainGit(nil, "-C", common, "worktree", "remove", tree)
			if len(g.ran()) == 0 {
				t.Fatal("without the guard, ran nothing")
			}
			g, tree = prepare("safe")
			if err := RemoveWorktree(context.Background(), tree, "", 30*time.Second); err != nil {
				t.Fatal(err)
			}
			if got := g.ran(); len(got) > 0 {
				t.Errorf("ran %q", got)
			}
			if _, err := os.Stat(tree); err == nil {
				t.Error("the worktree is still there")
			}
		})
	}
}

// A sparse checkout leaves files out of the folder: a snapshot, a comparison and going back take no notice of them.
func TestASparseCheckoutWithAnOffFilter(t *testing.T) {
	for name, set := range map[string][]string{"cone": {"sparse-checkout", "set", "in"}, "not cone": {"sparse-checkout", "set", "--no-cone", "/in/"}} {
		t.Run(name, func(t *testing.T) {
			g := offFilter(t, "lfs")
			g.write("in/a.bin", "in\n")
			g.write("out/b.bin", "out\n")
			g.git("add", "-A")
			g.git("commit", "-qm", "two")
			g.git(set...)
			ctx := context.Background()
			tree, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.git("cat-file", "blob", tree+":in/a.bin"); got != "in" {
				t.Errorf("the snapshot holds %q", got)
			}
			if got := g.git("cat-file", "blob", tree+":out/b.bin"); got != "stored: out" {
				t.Errorf("outside, the snapshot holds %q", got)
			}
			if c, err := Compare(ctx, g.dir, "", tree, true, &mask.Masker{}); err != nil || len(c.Files) > 0 {
				t.Errorf("compared: %q, %v", paths(c), err)
			}
			g.write("in/a.bin", "changed\n")
			if _, err := Restore(ctx, g.dir, "", backRef, tree, true); err != nil {
				t.Fatal(err)
			}
			if got := g.bytesOf("in/a.bin"); got != "in\n" {
				t.Errorf("in/a.bin is %q", got)
			}
			if _, err := os.Stat(filepath.Join(g.dir, "out")); err == nil {
				t.Error("a folder outside the checkout was written")
			}
		})
	}
}

// Under a filter that is off, the rules on line endings, ident and encodings are not applied either: the bytes come back.
func TestAnOffFilterKeepsTheBytesWhateverTheRules(t *testing.T) {
	for name, c := range map[string]struct {
		attrs, content string
		config         [][2]string
	}{
		"text with CRLF":      {"*.bin filter=lfs text\n", "a\r\nb\r\n", nil},
		"autocrlf input":      {"*.bin filter=lfs\n", "a\r\nb\r\n", [][2]string{{"core.autocrlf", "input"}}},
		"eol crlf, mixed":     {"*.bin filter=lfs text eol=crlf\n", "a\nb\r\n", nil},
		"ident":               {"*.bin filter=lfs ident\n", "x $Id: 0123456789012345678901234567890123456789 $\n", nil},
		"UTF-16":              {"*.bin filter=lfs text working-tree-encoding=UTF-16\n", "\xff\xfeh\x00i\x00\n\x00", nil},
		"UTF-16 without BOM":  {"*.bin filter=lfs text working-tree-encoding=UTF-16\n", "h\x00i\x00\n\x00", nil},
		"binary with CRLF":    {"*.bin filter=lfs -text\n", "\x00\x01binary\r\n", nil},
		"executable, renamed": {"*.bin filter=lfs\n", "run\r\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuarded(t)
			for _, kv := range c.config {
				g.git("config", kv[0], kv[1])
			}
			g.write(".gitattributes", c.attrs)
			g.git("config", "filter.lfs.clean", "sed 's/^/stored: /'")
			g.git("config", "filter.lfs.smudge", "sed 's/^stored: //'")
			g.git("add", "-A")
			g.git("commit", "-qm", "attrs")
			file := filepath.Join(g.dir, "a.bin")
			if err := os.WriteFile(file, []byte(c.content), 0o755); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			tree, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.git("cat-file", "blob", tree+":a.bin"); got != strings.TrimSpace(c.content) {
				t.Errorf("the snapshot holds %q", got)
			}
			if strings.HasPrefix(name, "executable") {
				if err := os.Rename(file, filepath.Join(g.dir, "b.bin")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(file, []byte("other\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Restore(ctx, g.dir, "", backRef, tree, true); err != nil {
				t.Fatal(err)
			}
			if got := g.bytesOf("a.bin"); got != c.content {
				t.Errorf("a.bin is %q, was %q", got, c.content)
			}
			if info, err := os.Stat(file); err != nil || info.Mode()&0o100 == 0 {
				t.Errorf("a.bin lost its mode: %v", err)
			}
			if got := g.bytesOf("b.bin"); got != "<none>" {
				t.Errorf("b.bin is %q", got)
			}
		})
	}
}

// Going back to a snapshot an older mima made runs the repository's filters, which it went through, and nothing else.
func TestAnOlderSnapshotRunsOnlyTheFilters(t *testing.T) {
	g := offFilter(t, "lfs")
	g.git("config", "core.fsmonitor", g.says("evil", "false"))
	g.git("config", "filter.lfs.smudge", g.says("smudge", "sed 's/^stored: //'"))
	tree := g.git("rev-parse", "HEAD^{tree}")
	g.write("a.bin", "second\n")
	g.ran()
	if _, err := Restore(context.Background(), g.dir, "", backRef, tree, false); err != nil {
		t.Fatal(err)
	}
	if got := g.ran(); !slices.Equal(got, []string{"smudge"}) {
		t.Errorf("ran %q", got)
	}
	if got := g.bytesOf("a.bin"); got != "first\n" {
		t.Errorf("a.bin is %q", got)
	}
}

// A file untouched since mima hashed it is not read again: its blob is reused. One written since is read again.
func TestAnUntouchedFileIsHashedOnce(t *testing.T) {
	g := offFilter(t, "lfs")
	ctx := context.Background()
	file := filepath.Join(g.dir, "a.bin")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(file, old, old)
	first, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
	if err != nil {
		t.Fatal(err)
	}
	// Other bytes under the same size and time: only a read would see them.
	if err := os.WriteFile(file, []byte("FIRST\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(file, old, old)
	second, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := g.git("rev-parse", first+":a.bin"), g.git("rev-parse", second+":a.bin"); a != b {
		t.Error("an untouched file was read again")
	}
	g.touch("a.bin")
	third, err := SnapshotWorktree(ctx, g.dir, "", turnRef)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.git("cat-file", "blob", third+":a.bin"); got != "FIRST" {
		t.Errorf("a file written since holds %q", got)
	}
}
