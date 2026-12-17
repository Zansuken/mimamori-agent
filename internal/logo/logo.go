// Package logo finds a repository's logo (decision 0077): one small image, in a fixed list of places, and nothing else.
// It is the only file mima reads to show it in Mimamori outside a driven thread. Only a folder its member linked to a
// project is looked in, by `mima serve`, never by the hook.
package logo

import (
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// MaxBytes is the heaviest logo, as packages/protocol's MAX_LOGO_BYTES.
const MaxBytes = 64 * 1024

// maxApps bounds the folders of `apps` looked in.
const maxApps = 50

// names and folders are packages/protocol's LOGO_NAMES and LOGO_FOLDERS, in their order: each name in every folder
// before the next name. The star stands for one folder right inside `apps`.
var (
	names = []string{"favicon.svg", "icon.svg", "logo.svg", "apple-touch-icon.png", "icon.png", "logo.png",
		"favicon.png", "favicon.ico"}
	folders = []string{"", "public", "static", "assets", "app", "src/app", "src/assets", "apps/*/public"}
	appName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
)

// Logo is an image found: its place in the repository, with forward slashes, and its bytes.
type Logo struct {
	Path string
	Data []byte
}

// Find returns the first image that fits in the repository at dir, or nil when it has none. An error means the folder
// could not be read at all: nobody knows whether the logo is still there.
//
// A symbolic link is never followed, whatever it points to, and nothing outside dir is opened.
func Find(dir string) (*Logo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Stat("."); err != nil {
		return nil, err
	}
	var in []string
	for _, folder := range folders {
		for _, path := range expand(root, folder) {
			if plainFolder(root, path) {
				in = append(in, path)
			}
		}
	}
	for _, name := range names {
		for _, folder := range in {
			path := name
			if folder != "" {
				path = folder + "/" + name
			}
			if data, err := read(root, path); err == nil && Valid(data) {
				return &Logo{Path: path, Data: data}, nil
			}
		}
	}
	return nil, nil
}

// expand gives a folder's path, or one path per folder of `apps` for the star.
func expand(root *os.Root, folder string) []string {
	parent, rest, star := strings.Cut(folder, "/*/")
	if !star {
		return []string{folder}
	}
	if !plainFolder(root, parent) {
		return nil
	}
	apps, err := root.Open(parent)
	if err != nil {
		return nil
	}
	defer func() { _ = apps.Close() }()
	entries, err := apps.ReadDir(-1)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() && appName.MatchString(entry.Name()) {
			paths = append(paths, parent+"/"+entry.Name()+"/"+rest)
		}
	}
	// The same order, so the same logo, on every machine.
	slices.Sort(paths)
	return paths[:min(len(paths), maxApps)]
}

// plainFolder tells whether every part of the path is a folder itself, not a link to one (nor a Windows junction).
func plainFolder(root *os.Root, path string) bool {
	if path == "" {
		return true
	}
	parts := strings.Split(path, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !info.IsDir() {
			return false
		}
	}
	return true
}

var errNotAFile = errors.New("not a small regular file")

// read opens a file of a plain folder: regular, not a link, not empty and small enough.
func read(root *os.Root, path string) ([]byte, error) {
	seen, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !seen.Mode().IsRegular() || seen.Size() == 0 || seen.Size() > MaxBytes {
		return nil, errNotAFile
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	// The file opened is the one looked at: nothing replaced it by a link in between.
	if opened, err := file.Stat(); err != nil || !os.SameFile(seen, opened) {
		return nil, errNotAFile
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > MaxBytes {
		return nil, errNotAFile
	}
	return data, nil
}
