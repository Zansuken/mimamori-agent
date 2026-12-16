package repo

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGitDirFindsAFolderOrAWorktreeFile(t *testing.T) {
	base := t.TempDir()
	main := clone(t, filepath.Join(base, "api"), "git@github.com:acme/api.git")
	if dir, ok := GitDir(main); !ok || dir != filepath.Join(main, ".git") {
		t.Errorf("GitDir(main) = %q, %v", dir, ok)
	}
	wtGit := filepath.Join(main, ".git", "worktrees", "feature")
	write(t, filepath.Join(wtGit, "commondir"), "../..\n")
	wt := filepath.Join(base, "api-feature")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+wtGit+"\n")
	if dir, ok := GitDir(wt); !ok || dir != wtGit {
		t.Errorf("GitDir(worktree) = %q, %v", dir, ok)
	}
	plain := filepath.Join(base, "notes")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := GitDir(plain); ok {
		t.Error("a folder without .git is not a Git folder")
	}
}

func TestRemotesListsEveryRemoteURL(t *testing.T) {
	root := clone(t, filepath.Join(t.TempDir(), "api"), "git@github.com:acme/api.git")
	gitDir, _ := GitDir(root)
	want := map[string]string{"origin": "git@github.com:acme/api.git", "upstream": "https://example.com/other/fork.git"}
	if got := Remotes(gitDir); !reflect.DeepEqual(got, want) {
		t.Errorf("Remotes = %v, want %v", got, want)
	}
}

func TestRemotesKeepsTheFirstURLAndTheSubsectionCase(t *testing.T) {
	root := filepath.Join(t.TempDir(), "api")
	write(t, filepath.Join(root, ".git", "config"), "[REMOTE \"Mirror\"]\n\turl = \"https://a.example.com/x/y\"\n\turl = https://b.example.com/x/y\n[core]\n\turl = nope\n")
	gitDir, _ := GitDir(root)
	want := map[string]string{"Mirror": "https://a.example.com/x/y"}
	if got := Remotes(gitDir); !reflect.DeepEqual(got, want) {
		t.Errorf("Remotes = %v, want %v", got, want)
	}
}

func TestRemotesOfAWorktreeComeFromItsMainRepository(t *testing.T) {
	base := t.TempDir()
	main := clone(t, filepath.Join(base, "api"), "git@github.com:acme/api.git")
	wtGit := filepath.Join(main, ".git", "worktrees", "feature")
	write(t, filepath.Join(wtGit, "commondir"), "../..\n")
	if got := Remotes(wtGit)["origin"]; got != "git@github.com:acme/api.git" {
		t.Errorf("origin = %q", got)
	}
}

func TestRemotesOfARepositoryWithoutConfigIsEmpty(t *testing.T) {
	root := filepath.Join(t.TempDir(), "api")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	gitDir, _ := GitDir(root)
	if got := Remotes(gitDir); len(got) != 0 {
		t.Errorf("Remotes = %v", got)
	}
}
