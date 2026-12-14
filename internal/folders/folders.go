// Package folders is the machine's folder scope (MIM-38, decision 0050): the folders whose projects belong to the team.
// The member declares them with `mima scope add`; they live in ~/.mimamori/folders.json and never leave the machine.
// Only their count is sent. `mima hook` drops every event of an agent working outside them.
package folders

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// Max is the most folders a machine declares (packages/protocol, MAX_FOLDERS).
const Max = 100

// foldCase: macOS and Windows file systems ignore case by default, so `~/Code/Acme` and `~/code/acme` are one folder.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

type file struct {
	Folders []string `json:"folders"`
}

// Path is where the folders live, given the home folder.
func Path(home string) string { return filepath.Join(credentials.Dir(home), "folders.json") }

// Load reads the declared folders. A missing or broken file declares none.
func Load(home string) []string {
	var f file
	if raw, err := os.ReadFile(Path(home)); err == nil {
		_ = json.Unmarshal(raw, &f)
	}
	return f.Folders
}

func save(home string, folders []string) error {
	dir := credentials.Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if folders == nil {
		folders = []string{}
	}
	raw, err := json.MarshalIndent(file{Folders: folders}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".folders-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}

// clean expands a leading ~, makes the path absolute and removes any trailing separator.
func clean(home, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("no folder given")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		dir = filepath.Join(home, dir[1:])
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// Normalize gives the folder's one spelling: ~ expanded, absolute, symbolic links resolved, no trailing separator. The
// folder must exist.
func Normalize(home, dir string) (string, error) {
	abs, err := clean(home, dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%s: no such folder", abs)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", abs)
	}
	return real, nil
}

// Add declares a folder. added is false when it was already declared.
func Add(home, dir string) (folder string, added bool, err error) {
	folder, err = Normalize(home, dir)
	if err != nil {
		return "", false, err
	}
	current := Load(home)
	if slices.ContainsFunc(current, func(f string) bool { return same(f, folder) }) {
		return folder, false, nil
	}
	if len(current) >= Max {
		return "", false, fmt.Errorf("a machine declares at most %d folders", Max)
	}
	return folder, true, save(home, append(current, folder))
}

// Remove stops declaring a folder. A folder deleted since it was declared can still be removed. removed is false when
// it was not declared.
func Remove(home, dir string) (folder string, removed bool, err error) {
	folder, err = Normalize(home, dir)
	if err != nil {
		// Gone from the disk: match its spelling as given.
		if folder, err = clean(home, dir); err != nil {
			return "", false, err
		}
	}
	current := Load(home)
	kept := slices.DeleteFunc(slices.Clone(current), func(f string) bool { return same(f, folder) })
	if len(kept) == len(current) {
		return folder, false, nil
	}
	return folder, true, save(home, kept)
}

func same(a, b string) bool {
	if foldCase {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Covers tells whether dir is one of the folders or below one. An empty dir (the agent said nowhere) is covered by none.
// dir's symbolic links are resolved when it exists, as the folders' were.
func Covers(folders []string, dir string) bool {
	dir = native(dir, runtime.GOOS)
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	dir = resolve(filepath.Clean(dir))
	for _, folder := range folders {
		if within(folder, dir) {
			return true
		}
	}
	return false
}

// native gives a path as the hook may write it the machine's own spelling: on Windows, an editor can send its workspace
// root as `/c:/Users/ada/acme` or with forward slashes.
func native(dir, goos string) string {
	if goos != "windows" {
		return dir
	}
	if len(dir) >= 3 && (dir[0] == '/' || dir[0] == '\\') && dir[2] == ':' {
		dir = dir[1:]
	}
	return strings.ReplaceAll(dir, "/", `\`)
}

// resolve resolves the symbolic links of dir's deepest existing folder, and keeps the rest as written.
func resolve(dir string) string {
	rest := ""
	for current := dir; ; {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return dir
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

func within(folder, dir string) bool {
	if foldCase {
		folder, dir = strings.ToLower(folder), strings.ToLower(dir)
	}
	if dir == folder {
		return true
	}
	prefix := folder
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(dir, prefix)
}
