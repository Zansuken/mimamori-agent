package gitfolders

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var past = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// stamp sets a file's time to `days` after past.
func stamp(t *testing.T, path string, days int) {
	t.Helper()
	at := past.AddDate(0, 0, days)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// used gives a repository a reflog written `days` after past, and an older HEAD.
func used(t *testing.T, dir string, days int) {
	t.Helper()
	log := filepath.Join(dir, ".git", "logs", "HEAD")
	file(t, log, "")
	stamp(t, log, days)
	stamp(t, filepath.Join(dir, ".git", "HEAD"), 0)
}

func latest(report Report) []string {
	var paths []string
	for _, folder := range report.Folders {
		if folder.Latest {
			paths = append(paths, folder.Path)
		}
	}
	return paths
}

// Decision 0095: one folder, by the newest of its reflog and HEAD, never by its path's order.
func TestScanMarksTheFolderUsedLast(t *testing.T) {
	home := t.TempDir()
	days := map[string]int{"api": 1, "web": 9, "zeta": 3}
	for name, day := range days {
		dir := filepath.Join(home, "code", name)
		repoAt(t, dir)
		used(t, dir, day)
	}
	report := Scan(home, nil)
	if err := report.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := latest(report); len(got) != 1 || got[0] != "~/code/web" {
		t.Errorf("latest = %v, want ~/code/web", got)
	}
}

// A branch switched where no reflog is kept counts, by HEAD.
func TestScanReadsHeadWithoutAReflog(t *testing.T) {
	home := t.TempDir()
	repoAt(t, filepath.Join(home, "a"))
	repoAt(t, filepath.Join(home, "b"))
	stamp(t, filepath.Join(home, "a", ".git", "HEAD"), 2)
	stamp(t, filepath.Join(home, "b", ".git", "HEAD"), 8)
	if got := latest(Scan(home, nil)); len(got) != 1 || got[0] != "~/b" {
		t.Errorf("latest = %v, want ~/b", got)
	}
}

// The index is rewritten by a `git status` nobody asked for: it says nothing.
func TestScanIgnoresTheIndex(t *testing.T) {
	home := t.TempDir()
	for name, day := range map[string]int{"a": 5, "b": 1} {
		dir := filepath.Join(home, name)
		repoAt(t, dir)
		used(t, dir, day)
	}
	index := filepath.Join(home, "b", ".git", "index")
	file(t, index, "")
	stamp(t, index, 30)
	if got := latest(Scan(home, nil)); len(got) != 1 || got[0] != "~/a" {
		t.Errorf("latest = %v, want ~/a", got)
	}
}

// A `.git` file pointing outside what the walk reads: its times are not read.
func TestScanReadsNoTimeOutsideItsFolders(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(t.TempDir(), "gitdir")
	file(t, filepath.Join(outside, "HEAD"), "ref: refs/heads/main\n")
	stamp(t, filepath.Join(outside, "HEAD"), 40)
	file(t, filepath.Join(home, "far", ".git"), "gitdir: "+outside+"\n")
	near := filepath.Join(home, "near")
	repoAt(t, near)
	used(t, near, 1)
	if got := latest(Scan(home, nil)); len(got) != 1 || got[0] != "~/near" {
		t.Errorf("latest = %v, want ~/near", got)
	}
}

func TestScanMarksAFolderOfTheDeclaredOnesOnly(t *testing.T) {
	home := t.TempDir()
	declared := filepath.Join(home, "work")
	inside := filepath.Join(declared, "api")
	repoAt(t, inside)
	used(t, inside, 1)
	other := filepath.Join(home, "perso", "game")
	repoAt(t, other)
	used(t, other, 50)
	if got := latest(Scan(home, []string{declared})); len(got) != 1 || got[0] != "~/work/api" {
		t.Errorf("latest = %v, want ~/work/api", got)
	}
}

func TestScanMarksNothingItCannotRead(t *testing.T) {
	home := t.TempDir()
	// No HEAD and no reflog.
	file(t, filepath.Join(home, "bare", ".git", "config"), "[core]\n")
	if got := latest(Scan(home, nil)); len(got) != 0 {
		t.Errorf("latest = %v, want none", got)
	}
}
