package gitfolders

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/repo"
)

// MaxDepth is how many levels below each scanned folder the walk goes (decision 0071): `~/a/b/c/repo`.
const MaxDepth = 4

// skipAnywhere are folders that hold dependencies, never a member's repository.
var skipAnywhere = map[string]bool{"node_modules": true}

// skipInHome are the home folder's system folders (Windows and macOS).
var skipInHome = map[string]bool{"AppData": true, "Application Data": true, "Library": true, "Applications": true}

// Scan is the machine's Git folders report (MIM-80, decision 0071): the declared folders (decision 0050) when there
// are any, else the home folder, each walked MaxDepth levels down. It reads the file system only, never runs git and
// never touches the network. Only folders in the home folder are reported, by their home-relative path, with the
// normalized remote of decision 0068: `origin`, else the only remote, else none.
func Scan(home string, declared []string) Report {
	report := Report{V: Version, Folders: []Folder{}}
	if home == "" {
		return report
	}
	home = filepath.Clean(home)
	roots := []string{home}
	if len(declared) > 0 {
		roots = roots[:0]
		for _, dir := range declared {
			if root, ok := inHome(home, dir); ok {
				roots = append(roots, root)
			}
		}
	}
	w := walker{home: home, seen: map[string]bool{}}
	for _, root := range roots {
		w.walk(root, 0)
	}
	sort.Slice(w.folders, func(i, j int) bool { return w.folders[i].Path < w.folders[j].Path })
	report.Folders = append(report.Folders, w.folders...)
	return report
}

type walker struct {
	home    string
	seen    map[string]bool
	folders []Folder
}

func (w *walker) full() bool { return len(w.folders) >= MaxFolders }

func (w *walker) walk(dir string, depth int) {
	if w.full() {
		return
	}
	if dir != w.home {
		if gitDir, ok := repo.GitDir(dir); ok {
			w.add(dir, gitDir)
			return
		}
	}
	if depth >= MaxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		// A symbolic link or a junction is not a folder here: the walk never leaves the tree it was given.
		if !entry.IsDir() || strings.HasPrefix(name, ".") || skipAnywhere[name] || (dir == w.home && skipInHome[name]) {
			continue
		}
		w.walk(filepath.Join(dir, name), depth+1)
		if w.full() {
			return
		}
	}
}

func (w *walker) add(dir, gitDir string) {
	path, ok := HomePath(dir, w.home)
	if !ok || w.seen[path] {
		return
	}
	w.seen[path] = true
	w.folders = append(w.folders, Folder{Path: path, Remote: remoteOf(gitDir)})
}

// remoteOf is the folder's remote by decision 0068's rule, normalized: nil when it has none Mimamori can name.
func remoteOf(gitDir string) *string {
	remotes := repo.Remotes(gitDir)
	raw, ok := remotes["origin"]
	if !ok {
		if len(remotes) != 1 {
			return nil
		}
		for _, url := range remotes {
			raw = url
		}
	}
	if remote := NormalizeRemote(raw); remote != "" {
		return &remote
	}
	return nil
}

// inHome is a declared folder as a path under home. `mima scope` keeps folders with their symbolic links resolved
// (decision 0050), so a home that is itself a link is compared resolved too. False when it is not in the home folder.
func inHome(home, dir string) (string, bool) {
	bases := []string{home}
	if real, err := filepath.EvalSymlinks(home); err == nil && real != home {
		bases = append(bases, real)
	}
	for _, base := range bases {
		if _, ok := HomePath(dir, base); ok {
			if rel, err := filepath.Rel(base, filepath.Clean(dir)); err == nil {
				return filepath.Join(home, rel), true
			}
		}
	}
	return "", false
}
