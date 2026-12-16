package gitfolders

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func file(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repoAt makes a repository at dir with these remotes (name, url, name, url…).
func repoAt(t *testing.T, dir string, remotes ...string) {
	t.Helper()
	cfg := "[core]\n\tbare = false\n"
	for i := 0; i+1 < len(remotes); i += 2 {
		cfg += fmt.Sprintf("[remote %q]\n\turl = %s\n", remotes[i], remotes[i+1])
	}
	file(t, filepath.Join(dir, ".git", "config"), cfg)
	file(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n")
}

func folders(report Report) map[string]string {
	got := map[string]string{}
	for _, folder := range report.Folders {
		remote := "<none>"
		if folder.Remote != nil {
			remote = *folder.Remote
		}
		got[folder.Path] = remote
	}
	return got
}

func TestScanFindsTheHomeFoldersRepositoriesWithTheirRemote(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "code", "api"), "upstream", "https://github.com/other/api.git", "origin", "https://ada:secret@GitHub.com:443/Acme/api.git")
	repoAt(t, filepath.Join(home, "code", "web"), "fork", "git@gitlab.example.com:acme/web.git")
	repoAt(t, filepath.Join(home, "code", "two"), "a", "https://github.com/acme/a", "b", "https://github.com/acme/b")
	repoAt(t, filepath.Join(home, "notes"))
	repoAt(t, filepath.Join(home, "local"), "origin", "/srv/git/local.git")
	report := Scan(home, nil)
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"~/code/api": "github.com/Acme/api",
		"~/code/web": "gitlab.example.com/acme/web",
		"~/code/two": "<none>",
		"~/notes":    "<none>",
		"~/local":    "<none>",
	}
	if got := folders(report); !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %v\nwant %v", got, want)
	}
	raw, _ := json.Marshal(report)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "ada") || strings.Contains(string(raw), filepath.ToSlash(home)) {
		t.Errorf("the report carries a credential or an absolute path: %s", raw)
	}
}

func TestScanGoesFourLevelsBelowHome(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "a", "b", "c", "four"), "origin", "https://github.com/acme/four")
	repoAt(t, filepath.Join(home, "a", "b", "c", "d", "five"), "origin", "https://github.com/acme/five")
	got := folders(Scan(home, nil))
	if _, ok := got["~/a/b/c/four"]; !ok || len(got) != 1 {
		t.Errorf("folders = %v, want only ~/a/b/c/four", got)
	}
}

func TestScanSkipsHiddenDependencyAndSystemFolders(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, ".config", "nvim"), "origin", "https://github.com/ada/nvim")
	repoAt(t, filepath.Join(home, "code", "app", "node_modules", "lib"), "origin", "https://github.com/x/lib")
	repoAt(t, filepath.Join(home, "AppData", "Local", "tool"), "origin", "https://github.com/x/tool")
	repoAt(t, filepath.Join(home, "Library", "tool"), "origin", "https://github.com/x/tool")
	repoAt(t, filepath.Join(home, "code", "Library"), "origin", "https://github.com/acme/library")
	got := folders(Scan(home, nil))
	want := map[string]string{"~/code/Library": "github.com/acme/library"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %v, want %v", got, want)
	}
}

func TestScanStopsAtARepository(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "app"), "origin", "https://github.com/acme/app")
	repoAt(t, filepath.Join(home, "app", "vendor", "lib"), "origin", "https://github.com/acme/lib")
	got := folders(Scan(home, nil))
	if len(got) != 1 || got["~/app"] != "github.com/acme/app" {
		t.Errorf("folders = %v, want only ~/app", got)
	}
}

func TestScanDoesNotTakeHomeForARepository(t *testing.T) {
	home := t.TempDir()
	repoAt(t, home, "origin", "https://github.com/ada/dotfiles")
	repoAt(t, filepath.Join(home, "code", "api"), "origin", "https://github.com/acme/api")
	got := folders(Scan(home, nil))
	want := map[string]string{"~/code/api": "github.com/acme/api"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %v, want %v", got, want)
	}
}

func TestScanFindsAWorktree(t *testing.T) {
	home := t.TempDir()
	main := filepath.Join(home, "code", "api")
	repoAt(t, main, "origin", "https://github.com/acme/api")
	wtGit := filepath.Join(main, ".git", "worktrees", "feature")
	file(t, filepath.Join(wtGit, "commondir"), "../..\n")
	file(t, filepath.Join(home, "code", "api-feature", ".git"), "gitdir: "+wtGit+"\n")
	got := folders(Scan(home, nil))
	if got["~/code/api-feature"] != "github.com/acme/api" {
		t.Errorf("folders = %v", got)
	}
}

func TestScanWalksOnlyTheDeclaredFolders(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "work", "acme", "api"), "origin", "https://github.com/acme/api")
	repoAt(t, filepath.Join(home, "work", "acme", "a", "b", "c", "deep"), "origin", "https://github.com/acme/deep")
	repoAt(t, filepath.Join(home, "side", "game"), "origin", "https://github.com/ada/game")
	repoAt(t, filepath.Join(home, "client"), "origin", "https://github.com/client/site")
	outside := t.TempDir()
	repoAt(t, filepath.Join(outside, "elsewhere"), "origin", "https://github.com/acme/elsewhere")
	declared := []string{filepath.Join(home, "work", "acme"), filepath.Join(home, "client"), outside, filepath.Join(home, "work")}
	got := folders(Scan(home, declared))
	want := map[string]string{
		"~/work/acme/api":        "github.com/acme/api",
		"~/work/acme/a/b/c/deep": "github.com/acme/deep",
		"~/client":               "github.com/client/site",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %v\nwant %v", got, want)
	}
}

func TestScanWithOnlyDeclaredFoldersOutsideHomeReportsNothing(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "code", "api"), "origin", "https://github.com/acme/api")
	report := Scan(home, []string{t.TempDir()})
	if len(report.Folders) != 0 || report.Validate() != nil {
		t.Errorf("report = %+v", report)
	}
}

func TestScanStopsAtTheMostFoldersAReportCarries(t *testing.T) {
	home := t.TempDir()
	for i := range MaxFolders + 5 {
		file(t, filepath.Join(home, "many", fmt.Sprintf("r%03d", i), ".git", "HEAD"), "ref: refs/heads/main\n")
	}
	report := Scan(home, nil)
	if len(report.Folders) != MaxFolders || report.Validate() != nil {
		t.Errorf("%d folders", len(report.Folders))
	}
	if report.Folders[0].Path != "~/many/r000" {
		t.Errorf("first %q: folders go in path order", report.Folders[0].Path)
	}
}

func TestScanOfAnEmptyHomeIsAnEmptyReport(t *testing.T) {
	report := Scan(t.TempDir(), nil)
	raw, _ := json.Marshal(report)
	if string(raw) != `{"v":1,"folders":[]}` {
		t.Errorf("report %s", raw)
	}
}
