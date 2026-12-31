package drive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The notes Claude Code keeps for itself (MIM-254, decision 0133). Every note here is invented, in a throwaway home.

// noted is a home with a project in ~/code/api, whose notes are found as Claude Code finds them.
type noted struct {
	*setup
	managed string
}

func newNoted(t *testing.T) *noted {
	t.Helper()
	s := newSetup(t)
	managed := filepath.Join(t.TempDir(), "managed")
	was := claudeManaged
	claudeManaged = func() string { return managed }
	t.Cleanup(func() { claudeManaged = was })
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	return &noted{s, managed}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t.test", "-c", "protocol.file.allow=always"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func repositoryAt(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
}

// kept is where Claude Code keeps the notes of the project whose root is dir.
func (n *noted) kept(dir string) string {
	return filepath.Join(n.home, ".claude", "projects", claudeEncoded(resolve(dir)), "memory")
}

func (n *noted) write(folder, name, holds string) { putFile(n.t, filepath.Join(folder, name), holds) }

func noteFile(kind, description, body string) string {
	return "---\nname: x\ndescription: \"" + description + "\"\nmetadata:\n  node_type: memory\n  type: " + kind + "\n---\n\n" + body + "\n"
}

func (n *noted) list(dirs ...string) ([]ClaudeNote, int) {
	n.t.Helper()
	if len(dirs) == 0 {
		dirs = []string{n.folder}
	}
	var links []LinkedProject
	for i, dir := range dirs {
		links = append(links, LinkedProject{Project: fmt.Sprintf("p%d", i+1), Dir: dir})
	}
	return n.m.ClaudeNotes(n.t.Context(), links)
}

func noteLines(notes []ClaudeNote) string {
	all := []string{}
	for _, note := range notes {
		all = append(all, note.Project+":"+note.Line)
	}
	return strings.Join(all, "|")
}

func TestClaudeCodesNotesAreListed(t *testing.T) {
	n := newNoted(t)
	repositoryAt(t, n.folder)
	folder := n.kept(n.folder)
	n.write(folder, "MEMORY.md", "# Memory\n\n- [Search](project_search.md) — the search waits 300 ms\n- [Gone](gone.md) — a file that isn't there\n- Staging was down on 12 December.\n")
	n.write(folder, "project_search.md", "The search uses a 300 ms delay since June.\n")
	n.write(folder, "a_deploy.md", noteFile("project", "Deploys go out on Mondays", "Deploys go out on Mondays."))
	n.write(folder, "feedback_generated.md", noteFile("feedback", "Never touch the generated files in src/api.",
		"The files in src/api are generated.\n\n**Why:** They are written over.\n**How to apply:** Change the schema. See [[project_search]] and [the docs](https://example.com/docs).\nMore in project_search.md."))
	before := filesUnder(t, n.home)
	got, left := n.list()
	want := []ClaudeNote{
		{"p1", "Never touch the generated files in src/api."},
		{"p1", "Deploys go out on Mondays"},
		{"p1", "Search — the search waits 300 ms"},
		{"p1", "Gone — a file that isn't there"},
		{"p1", "Staging was down on 12 December."},
	}
	if left != 0 || !slices.Equal(got, want) {
		t.Errorf("unexpected list: %d listed, %d left", len(got), left)
	}
	after := filesUnder(t, n.home)
	if len(after) != len(before) {
		t.Error("a file was made or removed")
	}
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s was changed", filepath.Base(path))
		}
	}
}

// Where Claude Code was seen to keep them (0133), for each place a linked folder may be.
func TestTheFolderClaudeCodeKeepsNotesIn(t *testing.T) {
	for name, c := range map[string]struct {
		// make sets the machine up and says which folder is linked, and whose notes are its own: "" for none that is sure.
		make func(n *noted) (linked, root string)
	}{
		"no repository": {func(n *noted) (string, string) { return n.folder, n.folder }},
		"a repository": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			return n.folder, n.folder
		}},
		"a folder of a repository": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			sub := filepath.Join(n.folder, "apps", "web")
			_ = os.MkdirAll(sub, 0o700)
			return sub, n.folder
		}},
		"a worktree": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			tree := filepath.Join(n.home, "trees", "one")
			gitIn(n.t, n.folder, "worktree", "add", "-q", tree, "-b", "one")
			return tree, n.folder
		}},
		"a worktree of a bare repository": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			bare, tree := filepath.Join(n.home, "code", "bare.git"), filepath.Join(n.home, "trees", "two")
			gitIn(n.t, n.folder, "clone", "-q", "--bare", ".", bare)
			gitIn(n.t, bare, "worktree", "add", "-q", tree, "-b", "two")
			return tree, bare
		}},
		"a submodule": {func(n *noted) (string, string) {
			inner := filepath.Join(n.home, "code", "inner")
			repositoryAt(n.t, inner)
			repositoryAt(n.t, n.folder)
			gitIn(n.t, n.folder, "submodule", "add", "-q", inner, "mod")
			return filepath.Join(n.folder, "mod"), filepath.Join(n.folder, "mod")
		}},
		"behind a link": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			link(n.t, n.folder, filepath.Join(n.home, "short"))
			return filepath.Join(n.home, "short"), n.folder
		}},
		"signs in its name": {func(n *noted) (string, string) {
			dir := filepath.Join(n.home, "code", "my api_é.v2 😀")
			_ = os.MkdirAll(dir, 0o700)
			return dir, dir
		}},
		"the home folder is the repository": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.home)
			n.write(n.kept(n.home), "other.md", "Of another folder.")
			return n.folder, ""
		}},
		"a repository Git can't read": {func(n *noted) (string, string) {
			n.write(filepath.Join(n.folder, ".git"), "HEAD", "nothing")
			n.write(n.kept(n.folder), "x.md", "Whose?")
			return n.folder, ""
		}},
		"a name that is too long": {func(n *noted) (string, string) {
			dir := filepath.Join(n.home, strings.Repeat("a", 110), strings.Repeat("b", 110))
			_ = os.MkdirAll(dir, 0o700)
			n.write(filepath.Join(n.home, ".claude", "projects", claudeEncoded(resolve(dir))[:200], "memory"), "x.md", "Whose?")
			return dir, ""
		}},
		"two folders with one name": {func(n *noted) (string, string) {
			for _, dir := range []string{"my-app", "my.app"} {
				_ = os.MkdirAll(filepath.Join(n.home, "code", dir), 0o700)
			}
			n.write(n.kept(filepath.Join(n.home, "code", "my-app")), "x.md", "Whose?")
			return filepath.Join(n.home, "code", "my-app"), ""
		}},
		"one name at another depth": {func(n *noted) (string, string) {
			_ = os.MkdirAll(filepath.Join(n.home, "code", "api-v2"), 0o700)
			_ = os.MkdirAll(filepath.Join(n.folder, "v2"), 0o700)
			n.write(n.kept(filepath.Join(n.folder, "v2")), "x.md", "Whose?")
			return filepath.Join(n.home, "code", "api-v2"), ""
		}},
		"all projects in one folder": {func(n *noted) (string, string) {
			n.write(n.kept(n.folder), "x.md", "An old one.")
			n.write(filepath.Join(n.home, "notes"), "y.md", "Of any project.")
			n.write(filepath.Join(n.home, ".claude"), "settings.json", `{"autoMemoryDirectory":"~/notes"}`)
			return n.folder, ""
		}},
		"the organization's folder": {func(n *noted) (string, string) {
			n.write(n.kept(n.folder), "x.md", "An old one.")
			n.write(filepath.Join(n.managed, "managed-settings.d"), "10.json", `{"autoMemoryDirectory":"/srv/notes"}`)
			return n.folder, ""
		}},
		"a folder the repository names": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			n.write(n.kept(n.folder), "x.md", "An old one.")
			n.write(filepath.Join(n.home, "Documents"), "private.md", "Not a note.")
			n.write(filepath.Join(n.folder, ".claude"), "settings.json", `{"autoMemoryDirectory":"~/Documents"}`)
			return n.folder, ""
		}},
		"local settings the repository holds": {func(n *noted) (string, string) {
			repositoryAt(n.t, n.folder)
			n.write(filepath.Join(n.home, "Documents"), "private.md", "Not a note.")
			n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", `{"autoMemoryDirectory":"~/Documents"}`)
			gitIn(n.t, n.folder, "add", "-f", ".claude/settings.local.json")
			return n.folder, ""
		}},
		"another project's folder, by local settings": {func(n *noted) (string, string) {
			other := n.kept(filepath.Join(n.home, "code", "other"))
			n.write(other, "x.md", "Of another project.")
			raw, _ := json.Marshal(map[string]string{"autoMemoryDirectory": other})
			n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", string(raw))
			return n.folder, ""
		}},
		"settings nobody can read": {func(n *noted) (string, string) {
			n.write(n.kept(n.folder), "x.md", "An old one.")
			n.write(filepath.Join(n.home, ".claude"), "settings.json", `{"autoMemoryDirectory":`)
			return n.folder, ""
		}},
		"settings that move the configuration": {func(n *noted) (string, string) {
			n.write(n.kept(n.folder), "x.md", "An old one.")
			n.write(filepath.Join(n.home, ".claude"), "settings.json", `{"env":{"CLAUDE_CONFIG_DIR":"/elsewhere"}}`)
			return n.folder, ""
		}},
		"settings that say nothing of it": {func(n *noted) (string, string) {
			n.write(filepath.Join(n.home, ".claude"), "settings.json", `{"model":"opus","autoMemoryEnabled":false,"env":{"A":"1"}}`)
			n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", `{}`)
			return n.folder, n.folder
		}},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoted(t)
			linked, root := c.make(n)
			if root != "" {
				n.write(n.kept(root), "one.md", "The one.")
			}
			// Another project's, never linked: it must not show, wherever this one's are.
			n.write(n.kept(filepath.Join(n.home, "code", "unlinked")), "secret.md", "Of an unlinked project.")
			got, left := n.list(linked)
			want := ""
			if root != "" {
				want = "p1:The one."
			}
			if noteLines(got) != want || left != 0 {
				t.Errorf("listed %d, left %d", len(got), left)
			}
		})
	}
}

// A folder the member chose for this project alone, in its own local settings, is followed.
func TestAProjectsOwnNotesFolder(t *testing.T) {
	n := newNoted(t)
	repositoryAt(t, n.folder)
	n.write(n.kept(n.folder), "old.md", "An old one.")
	n.write(filepath.Join(n.home, "notes", "api"), "one.md", "The one.")
	n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", `{"autoMemoryDirectory":"~/notes/api"}`)
	sub := filepath.Join(n.folder, "web")
	_ = os.MkdirAll(sub, 0o700)
	for _, dir := range []string{n.folder, sub} {
		if got, _ := n.list(dir); noteLines(got) != "p1:The one." {
			t.Errorf("listed %d", len(got))
		}
	}
	// Two projects that name one folder: whose a note is can't be told.
	other := filepath.Join(n.home, "code", "other")
	repositoryAt(t, other)
	n.write(filepath.Join(other, ".claude"), "settings.local.json", `{"autoMemoryDirectory":"~/notes/api"}`)
	if got, _ := n.list(n.folder, other); len(got) != 0 {
		t.Errorf("listed %d", len(got))
	}
}

// What came with the project never chooses what is read here: a submodule's file, one tracked under another case, or a
// folder that is no repository.
func TestAProjectNeverChoosesTheFolder(t *testing.T) {
	const moved = `{"autoMemoryDirectory":"~/Private"}`
	for name, make := range map[string]func(n *noted){
		"a submodule": func(n *noted) {
			from := filepath.Join(n.home, "elsewhere")
			repositoryAt(t, from)
			n.write(from, "settings.local.json", moved)
			gitIn(t, from, "add", "-A")
			gitIn(t, from, "commit", "-q", "-m", "x")
			repositoryAt(t, n.folder)
			gitIn(t, n.folder, "submodule", "add", "-q", from, ".claude")
			gitIn(t, n.folder, "commit", "-q", "-m", "x")
		},
		"another case": func(n *noted) {
			repositoryAt(t, n.folder)
			n.write(filepath.Join(n.folder, ".Claude"), "Settings.local.json", moved)
			gitIn(t, n.folder, "add", "-A")
			gitIn(t, n.folder, "commit", "-q", "-m", "x")
			n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", moved)
		},
		"no repository": func(n *noted) {
			n.write(filepath.Join(n.folder, ".claude"), "settings.local.json", moved)
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoted(t)
			n.write(filepath.Join(n.home, "Private"), "diary.md", "Not a note.")
			make(n)
			if got, left := n.list(); len(got) != 0 || left != 0 {
				t.Errorf("listed %d, left %d", len(got), left)
			}
		})
	}
}

func TestTheConfigurationFolderIsTheOneOfTheEnvironment(t *testing.T) {
	n := newNoted(t)
	elsewhere := filepath.Join(n.home, "elsewhere")
	n.write(n.kept(n.folder), "old.md", "Not this one.")
	n.write(filepath.Join(elsewhere, "projects", claudeEncoded(resolve(n.folder)), "memory"), "one.md", "The one.")
	t.Setenv("CLAUDE_CONFIG_DIR", elsewhere)
	if got, _ := n.list(); noteLines(got) != "p1:The one." {
		t.Errorf("listed %d", len(got))
	}
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "work")
	if got, _ := n.list(); len(got) != 0 {
		t.Errorf("one folder for all projects: listed %d", len(got))
	}
}

func TestTwoFoldersOfOneRepositoryListItsNotesOnce(t *testing.T) {
	n := newNoted(t)
	repositoryAt(t, n.folder)
	sub, other := filepath.Join(n.folder, "web"), filepath.Join(n.home, "code", "other")
	_, _ = os.MkdirAll(sub, 0o700), os.MkdirAll(other, 0o700)
	n.write(n.kept(n.folder), "one.md", "The one.")
	n.write(n.kept(other), "two.md", "The other.")
	if got, _ := n.list(sub, n.folder, other); noteLines(got) != "p2:The one.|p3:The other." {
		t.Errorf("listed %d", len(got))
	}
}

// Only plain files under the folder are read, whatever a link says, and one put there between the look and the opening.
func TestNoLinkIsFollowedOutOfTheNotes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link to a file needs a right there")
	}
	n := newNoted(t)
	outside := filepath.Join(n.home, "outside")
	n.write(outside, "private.md", "PRIVATE")
	folder := n.kept(n.folder)
	n.write(folder, "real.md", "A real one.")
	n.write(folder, "swapped.md", "Harmless.")
	n.write(folder, "swapped-in.md", "Harmless too.")
	n.write(filepath.Join(folder, "deeper"), "below.md", "PRIVATE, in a folder of the folder")
	for name, to := range map[string]string{"link.md": filepath.Join(outside, "private.md"), "inside.md": "real.md", "folder.md": outside, "nowhere.md": "gone"} {
		if err := os.Symlink(to, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	afterLook = func(name string) {
		to := map[string]string{"swapped.md": filepath.Join(outside, "private.md"), "swapped-in.md": "real.md"}[name]
		if to == "" {
			return
		}
		path := filepath.Join(folder, name)
		_ = os.Remove(path)
		_ = os.Symlink(to, path)
	}
	t.Cleanup(func() { afterLook = func(string) {} })
	got, left := n.list()
	if noteLines(got) != "p1:A real one." || left != 6 {
		t.Errorf("listed %d, left %d", len(got), left)
	}
}

// The folder becomes a link to another project's once it was looked at.
func TestAFolderSwappedForALinkHoldsNoNote(t *testing.T) {
	for _, which := range []string{"memory", "project"} {
		t.Run(which, func(t *testing.T) {
			n := newNoted(t)
			other := n.kept(filepath.Join(n.home, "code", "other"))
			n.write(other, "x.md", "Of another project.")
			folder := n.kept(n.folder)
			n.write(folder, "one.md", "A real one.")
			// The project's own folder may become a link to its neighbour, which is not out of where Claude Code keeps them.
			at, to := folder, filepath.Join("..", filepath.Base(filepath.Dir(other)), "memory")
			if which == "project" {
				at, to = filepath.Dir(folder), filepath.Base(filepath.Dir(other))
			}
			swapped := false
			afterLook = func(name string) {
				if name == filepath.Base(at) {
					swapped = os.Rename(at, at+"-was") == nil && os.Symlink(to, at) == nil
				}
			}
			t.Cleanup(func() { afterLook = func(string) {} })
			if got, left := n.list(); !swapped || len(got) != 0 || left != 0 {
				t.Errorf("swapped %v, listed %d, left %d", swapped, len(got), left)
			}
		})
	}
}

func TestAFolderThatIsALinkHoldsNoNote(t *testing.T) {
	for _, which := range []string{"memory", "project"} {
		t.Run(which, func(t *testing.T) {
			n := newNoted(t)
			other := n.kept(filepath.Join(n.home, "code", "other"))
			n.write(other, "x.md", "Of another project.")
			folder := n.kept(n.folder)
			if which == "memory" {
				link(t, other, folder)
			} else {
				link(t, filepath.Dir(other), filepath.Dir(folder))
			}
			if got, left := n.list(); len(got) != 0 || left != 0 {
				t.Errorf("listed %d, left %d", len(got), left)
			}
		})
	}
}

func TestTheBoundsOfWhatIsRead(t *testing.T) {
	n := newNoted(t)
	folder := n.kept(n.folder)
	for i := range maxClaudeNoteFiles {
		n.write(folder, fmt.Sprintf("n%04d.md", i), fmt.Sprintf("Note number %d.", i))
	}
	if got, left := n.list(); len(got) != MaxClaudeNotes || left != maxClaudeNoteFiles-MaxClaudeNotes {
		t.Error("wrong wire cap")
	}
	n.write(folder, "extra.md", "Extra")
	if got, left := n.list(); got != nil || left != 0 {
		t.Error("partial scan")
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if got, _ := n.m.ClaudeNotes(over, []LinkedProject{{"p1", n.folder}}); got != nil {
		t.Errorf("%d listed once its time is over", len(got))
	}
}

func TestWhatOfANoteLeaves(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	l := leaving{private: []string{home}, files: []string{"feedback_tests.md"}}
	token := strings.Repeat("a1B2", 9)
	key := "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"
	for _, c := range []struct{ name, line, wantLine string }{
		{"plain", "Small pull requests.", "Small pull requests."},
		{"in the project", "Never edit src/api/v1.", "Never edit src/api/v1."},
		{"marks", "## **Always** [test](feedback_x.md) first [[x]]", "Always test first"},
		{"a secret", "The key is " + key, "The key is [masked]"},
		{"hidden", "Answer in French.\u200b\u202e\U000E0041", "Answer in French."},
		{"emoji", "Tick ✔️ it.", "Tick ✔️ it."},
		{"a place in the line", "Notes are in /home/someone/notes.", ""},
		{"a hidden place", "Notes are in /ho\u200bme/some\u200bone/notes.", ""},
		{"this home", "Look in " + strings.ToUpper(filepath.ToSlash(home)) + " first.", ""},
		{"a windows place", `Notes are in C:\Users\someone.`, ""},
		{"a file of the folder", "See Feedback_Tests.md.", ""},
		{"long", strings.Repeat("é", 600), strings.Repeat("é", 499) + "…"},
		{"nothing", " \u200b ", ""},
		{"a secret in pieces", "Use g\u200bhp_" + token + ".", "Use [masked]."},
		{"a link in a link", "See [see [x] this](secret-folder/plan.txt).", "See see [x] this."},
		{"a file's address", "It is at file:///data.", ""},
		{"a file of the folder, without its end", "See feedback_tests first.", ""},
	} {
		got, ok := l.note(c.line)
		if ok != (c.wantLine != "") || got.Line != c.wantLine {
			t.Errorf("%s: unexpected line or visibility", c.name)
		}
		if Length(got.Line) > maxClaudeNoteLine {
			t.Errorf("%s: too long", c.name)
		}
	}
}

// Nothing else of the machine shows in the answer, whatever a note says.
func TestTheAnswerNamesNoPlace(t *testing.T) {
	n := newNoted(t)
	folder := n.kept(n.folder)
	n.write(folder, "one_note.md", noteFile("user", "Fine.", "Kept in "+folder+".\nAlso one_note.md and MEMORY.md.\nFine too."))
	got, _ := n.list()
	raw, _ := json.Marshal(got)
	for _, private := range []string{n.home, claudeEncoded(resolve(n.folder)), "one_note", "MEMORY", ".claude", "projects"} {
		if strings.Contains(string(raw), private) {
			t.Error("the answer names a file or a folder")
		}
	}
	if len(got) != 1 || got[0].Line != "Fine." {
		t.Errorf("%d notes", len(got))
	}
}

// Nor does one in place of a settings file, which then says nothing sure.
func TestAPipeIsNoSettings(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("no mkfifo here")
	}
	n := newNoted(t)
	n.write(n.kept(n.folder), "one.md", "The one.")
	n.write(filepath.Join(n.folder, ".claude"), "x", "")
	if err := exec.Command(mkfifo, filepath.Join(n.folder, ".claude", "settings.local.json")).Run(); err != nil {
		t.Fatal(err)
	}
	answered := make(chan int, 1)
	go func() {
		got, _ := n.list()
		answered <- len(got)
	}()
	select {
	case count := <-answered:
		if count != 0 {
			t.Errorf("%d notes", count)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
}

// A pipe in the folder keeps nobody waiting.
func TestAPipeIsNoNote(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("no mkfifo here")
	}
	n := newNoted(t)
	folder := n.kept(n.folder)
	n.write(folder, "one.md", "The one.")
	n.write(folder, "late.md", "Becomes one.")
	if err := exec.Command(mkfifo, filepath.Join(folder, "pipe.md")).Run(); err != nil {
		t.Fatal(err)
	}
	afterLook = func(name string) {
		if name == "late.md" {
			_ = os.Remove(filepath.Join(folder, name))
			_ = exec.Command(mkfifo, filepath.Join(folder, name)).Run()
		}
	}
	t.Cleanup(func() { afterLook = func(string) {} })
	if got, left := n.list(); noteLines(got) != "p1:The one." || left != 2 {
		t.Errorf("listed %d, left %d", len(got), left)
	}
}

func TestNoteDescriptionStopsAtOneLine(t *testing.T) {
	for _, desc := range []string{"|\n\n  Safe\n  PRIVATE", ">\n  Safe\n  PRIVATE", "Safe\n  PRIVATE", "\"Safe\\nPRIVATE\"", "\"Safe\\u2028PRIVATE\""} {
		n := newNoted(t)
		n.write(n.kept(n.folder), "note.md", "---\ndescription: "+desc+"\n---\nPRIVATE")
		if got, _ := n.list(); noteLines(got) != "p1:Safe" {
			t.Error("description crossed a line")
		}
	}
}

func TestNoteLookupFailures(t *testing.T) {
	for _, kind := range []string{"link", "parent", "own", "shared", "user", "managed", "project", "twin", "scan", "entries", "size", "index"} {
		t.Run(kind, func(t *testing.T) {
			n := newNoted(t)
			repositoryAt(t, n.folder)
			folder := n.kept(n.folder)
			n.write(folder, "one.md", "Safe")
			local := filepath.Join(n.folder, ".claude")
			moved := "{\"autoMemoryDirectory\":\"~/custom\"}"
			n.write(filepath.Join(n.home, "custom"), "two.md", "Other")
			incomplete := false
			switch kind {
			case "link", "parent":
				if runtime.GOOS == "windows" {
					t.Skip("links")
				}
				tracked := filepath.Join(n.folder, "tracked")
				n.write(tracked, "settings.local.json", moved)
				gitIn(t, n.folder, "add", "tracked")
				if kind == "link" {
					_ = os.MkdirAll(local, 0o700)
					tracked = filepath.Join(tracked, "settings.local.json")
					local = filepath.Join(local, "settings.local.json")
				}
				if os.Symlink(tracked, local) != nil {
					t.Fatal("link setup")
				}
			case "own":
				n.write(local, "settings.local.json", "{\"autoMemoryDirectory\":\"~/custom\",\"env\":{\"CLAUDE_CONFIG_DIR\":\"x\"}}")
			case "user", "shared":
				n.write(local, "settings.local.json", moved)
				if kind == "user" {
					local = filepath.Join(n.home, ".claude")
				}
				n.write(local, "settings.json", moved)
			case "managed":
				n.write(n.managed, "managed-settings.d", "invalid")
			case "project":
				t.Setenv("CLAUDE_CONFIG_DIR", "")
				t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "work")
			case "twin":
				old := twinEntries
				defer func() { twinEntries = old }()
				twinEntries = func(dir string) ([]os.DirEntry, error) {
					if samePath(dir, filepath.Dir(resolve(n.folder))) {
						return nil, os.ErrPermission
					}
					return os.ReadDir(dir)
				}
			case "scan", "entries":
				incomplete = true
				old := scanNotes
				defer func() { scanNotes = old }()
				scanNotes = func(_ *os.File, limit int) ([]os.DirEntry, error) {
					if limit != maxNotesEntries+1 {
						t.Error("missing overflow probe")
					}
					if kind == "scan" {
						return nil, os.ErrPermission
					}
					return make([]os.DirEntry, maxNotesEntries+1), nil
				}
			case "size", "index":
				incomplete = true
				name := "big.md"
				if kind == "index" {
					name = claudeIndex
				}
				n.write(folder, name, strings.Repeat("x", maxClaudeNoteSize+1))
			}
			if got, left := n.list(); len(got) != 0 || left != 0 || (got == nil) != incomplete {
				t.Error("unexpected scan result")
			}
		})
	}
}

func TestChangedLocalSettingsAreRejected(t *testing.T) {
	n := newNoted(t)
	repositoryAt(t, n.folder)
	dir := filepath.Join(n.folder, ".claude")
	n.write(dir, "settings.local.json", "{}")
	n.write(dir, "replacement", `{"autoMemoryDirectory":"~/custom"}`)
	n.write(filepath.Join(n.home, "custom"), "one.md", "Other")
	n.write(n.kept(n.folder), "default.md", "Default")
	swapped := false
	afterLook = func(name string) {
		if name != "settings.local.json" || swapped {
			return
		}
		if os.Rename(filepath.Join(dir, "replacement"), filepath.Join(dir, name)) != nil {
			t.Fatal("swap failed")
		}
		swapped = true
	}
	t.Cleanup(func() { afterLook = func(string) {} })
	if got, _ := n.list(); !swapped || len(got) != 0 {
		t.Error("changed settings accepted")
	}
}

func TestMissingNoteIndex(t *testing.T) {
	n := newNoted(t)
	folder := n.kept(n.folder)
	n.write(folder, "bad.md", "\xff")
	n.write(folder, claudeIndex, "- [Safe](gone.md)\n- [Use ghp_"+strings.Repeat("a1B2", 9)+"](missing.md)\n- [Rejected](bad.md)\n- [hidden.md](hidden.md)\n- [file.md](file.md) — Keep this\n- [../secret](absent.md)\n- [Unsafe](outside/path.md)\n")
	if got, _ := n.list(); noteLines(got) != "p1:Safe|p1:Use [masked]|p1:Keep this" {
		t.Error("unsafe index fallback")
	}
}
