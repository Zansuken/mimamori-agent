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
	g.write("b.txt", "new\n")
	if CleanUnasked(ctx, g.dir, "") {
		t.Error("a new file is clean")
	}
	if !strings.Contains(g.git("status", "--porcelain"), "b.txt") {
		t.Error("the member's status lost it")
	}
}
