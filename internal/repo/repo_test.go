package repo

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func clone(t *testing.T, root, url string) string {
	t.Helper()
	cfg := "[core]\n\trepositoryformatversion = 0\n"
	if url != "" {
		cfg += "[remote \"upstream\"]\n\turl = https://example.com/other/fork.git\n"
		cfg += "[remote \"origin\"]\n\turl = " + url + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
	}
	write(t, filepath.Join(root, ".git", "config"), cfg)
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/dev\n")
	return root
}

func TestNameIsTheOriginRepo(t *testing.T) {
	for _, url := range []string{
		"git@github.com:acme/mimamori.git",
		"https://github.com/acme/mimamori",
		"https://github.com/acme/mimamori.git/",
		"ssh://git@gitlab.example.com:2222/group/sub/mimamori.git",
		"https://user:token@github.com/acme/mimamori.git",
		`C:\srv\git\mimamori.git`,
		"/srv/git/mimamori",
	} {
		root := clone(t, filepath.Join(t.TempDir(), "mimamori-2"), url)
		if got := Name(root, ""); got != "mimamori" {
			t.Errorf("Name with origin %q = %q, want mimamori", url, got)
		}
	}
}

func TestNameFromASubfolder(t *testing.T) {
	root := clone(t, filepath.Join(t.TempDir(), "mimamori-2"), "git@github.com:acme/mimamori.git")
	sub := filepath.Join(root, "apps", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Name(sub, ""); got != "mimamori" {
		t.Errorf("Name = %q, want mimamori", got)
	}
}

func TestNameInAWorktree(t *testing.T) {
	base := t.TempDir()
	main := clone(t, filepath.Join(base, "mimamori"), "git@github.com:acme/mimamori.git")
	wtGit := filepath.Join(main, ".git", "worktrees", "feature")
	write(t, filepath.Join(wtGit, "commondir"), "../..\n")
	write(t, filepath.Join(wtGit, "HEAD"), "ref: refs/heads/feature\n")
	wt := filepath.Join(base, "mimamori-wt-feature")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+wtGit+"\n")
	if got := Name(wt, ""); got != "mimamori" {
		t.Errorf("Name = %q, want mimamori", got)
	}
}

func TestNameInASubmoduleWithARelativeGitdir(t *testing.T) {
	base := t.TempDir()
	clone(t, filepath.Join(base, "app"), "git@github.com:acme/app.git")
	write(t, filepath.Join(base, "app", ".git", "modules", "vendor-lib", "config"),
		"[remote \"origin\"]\n\turl = https://github.com/acme/lib.git\n")
	sub := filepath.Join(base, "app", "vendor", "lib")
	write(t, filepath.Join(sub, ".git"), "gitdir: ../../.git/modules/vendor-lib\n")
	if got := Name(sub, ""); got != "lib" {
		t.Errorf("Name = %q, want lib", got)
	}
}

func TestNameWithoutOriginIsTheRepoRoot(t *testing.T) {
	root := clone(t, filepath.Join(t.TempDir(), "notes"), "")
	sub := filepath.Join(root, "2026")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Name(sub, ""); got != "notes" {
		t.Errorf("Name = %q, want notes", got)
	}
}

func TestNameOutsideARepoIsTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Name(dir, ""); got != "scratch" {
		t.Errorf("Name = %q, want scratch", got)
	}
	if got := Name(filepath.Join(t.TempDir(), "gone", "acme-api"), ""); got != "acme-api" {
		t.Errorf("Name of a missing folder = %q, want acme-api", got)
	}
	if got := Name(`C:\Users\ada\code\acme-web\`, ""); got != "acme-web" {
		t.Errorf("Name of a Windows path = %q, want acme-web", got)
	}
	if got := Name("", ""); got != "" {
		t.Errorf("Name of nothing = %q, want empty", got)
	}
}

// A dotfiles repository in the home folder must not name every project below it.
func TestNameIgnoresARepoAtHome(t *testing.T) {
	home := clone(t, filepath.Join(t.TempDir(), "ada"), "git@github.com:ada/dotfiles.git")
	dir := filepath.Join(home, "code", "scratch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Name(dir, home); got != "scratch" {
		t.Errorf("Name = %q, want scratch", got)
	}
	if got := Name(home, home); got != "ada" {
		t.Errorf("Name at home = %q, want ada", got)
	}
}

func TestNameSurvivesABrokenGitFolder(t *testing.T) {
	base := t.TempDir()
	odd := filepath.Join(base, "odd")
	write(t, filepath.Join(odd, ".git", "config"), "[remote \"origin\"\n\turl\n\x00\xff garbage")
	if got := Name(odd, ""); got != "odd" {
		t.Errorf("Name = %q, want odd", got)
	}
	dangling := filepath.Join(base, "dangling")
	write(t, filepath.Join(dangling, ".git"), "gitdir: /nowhere/at/all\n")
	if got := Name(dangling, ""); got != "dangling" {
		t.Errorf("Name = %q, want dangling", got)
	}
	empty := clone(t, filepath.Join(base, "empty-url"), "")
	write(t, filepath.Join(empty, ".git", "config"), "[remote \"origin\"]\n\turl = \n")
	if got := Name(empty, ""); got != "empty-url" {
		t.Errorf("Name = %q, want empty-url", got)
	}
}

func TestNameKeepsAColonInAFolderName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no colon in a Windows folder name")
	}
	dir := filepath.Join(t.TempDir(), "a:b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Name(dir, ""); got != "a:b" {
		t.Errorf("Name = %q, want a:b", got)
	}
}
