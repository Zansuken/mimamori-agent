package changes

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// A repository that holds mima's own folder, as a home folder kept in Git does (MIM-209, decision 0121). Nothing of the
// folder may enter a tree, a diff or a commit mima makes, whatever the repository ignores or tracks, and no file of it
// may be written or removed. A thread's own worktree is inside the folder: nothing is left out there.

// Own is mima's own folder, seen from the repository at root, which may hold it.
type Own struct {
	root string
	// top is the root on disk.
	top os.FileInfo
	// rels are its places from the root, with forward slashes: as it is written, and where a link leads.
	rels []string
	// info is the folder on disk, nil when it isn't there, and real where the disk has it.
	info os.FileInfo
	real string
}

// ErrOwn is a repository whose root is mima's own folder, or one that can't be told from it.
var ErrOwn = errors.New("the repository can't be told from ~/.mimamori")

// errInOwn is a tree that can't be gone back to without writing or removing something in the folder.
var errInOwn = errors.New("~/.mimamori is in the way")

// OwnAt finds folder, mima's own, in the repository whose top is root. Folders are compared by what they are on disk,
// not by their text. An error means that it can't tell: the caller then makes no tree and no commit.
func OwnAt(root, folder string) (Own, error) {
	if folder == "" {
		return Own{root: root}, nil
	}
	top, err := os.Stat(root)
	if err != nil {
		return Own{}, ErrOwn
	}
	folder, err = filepath.Abs(folder)
	if err != nil {
		return Own{}, ErrOwn
	}
	own := Own{root: root, top: top}
	places := []string{folder}
	own.real, err = realPath(folder)
	if err != nil {
		own.real, err = filepath.EvalSymlinks(folder)
	}
	switch {
	case err == nil:
		places = append(places, own.real)
		if own.info, err = os.Stat(own.real); err != nil {
			return Own{}, ErrOwn
		}
	case !errors.Is(err, fs.ErrNotExist):
		return Own{}, ErrOwn
	}
	for _, place := range places {
		rel, err := under(top, place)
		if err != nil {
			return Own{}, err
		}
		if rel != "" && !slices.Contains(own.rels, rel) {
			own.rels = append(own.rels, rel)
		}
	}
	return own, nil
}

// under is the place from the folder top, as the disk names each step; "" when top is not above it.
func under(top os.FileInfo, place string) (string, error) {
	var chain []string
	for at := filepath.Clean(place); ; {
		if info, err := os.Stat(at); err == nil && os.SameFile(info, top) {
			break
		}
		chain = append(chain, at)
		parent := filepath.Dir(at)
		if parent == at {
			return "", nil
		}
		at = parent
	}
	if len(chain) == 0 {
		return "", ErrOwn
	}
	names := make([]string, len(chain))
	for i, at := range chain {
		name, err := nameOnDisk(at)
		if err != nil {
			return "", err
		}
		names[len(chain)-1-i] = name
	}
	return strings.Join(names, "/"), nil
}

// nameOnDisk is the name its folder lists the path under: its case, and its long form on Windows. As written when
// nothing is there.
func nameOnDisk(at string) (string, error) {
	written := filepath.Base(at)
	self, err := os.Lstat(at)
	if errors.Is(err, fs.ErrNotExist) {
		return written, nil
	}
	if err != nil {
		return "", ErrOwn
	}
	entries, err := os.ReadDir(filepath.Dir(at))
	if err != nil {
		return "", ErrOwn
	}
	// The likely ones first: a home folder may hold thousands.
	for _, alike := range []bool{true, false} {
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), written) != alike {
				continue
			}
			if info, err := entry.Info(); err == nil && os.SameFile(info, self) {
				return entry.Name(), nil
			}
		}
	}
	return "", ErrOwn
}

// Held says whether the repository holds the folder.
func (o Own) Held() bool { return len(o.rels) > 0 }

// Rest ends a Git command that takes paths: everything in the repository but the folder, from whatever folder the
// command runs in. Nothing when the folder is not held, and the command is the one it always was.
func (o Own) Rest() []string {
	if !o.Held() {
		return nil
	}
	rest := []string{"--", ":/"}
	for _, rel := range o.rels {
		rest = append(rest, ":(top,exclude,icase,literal)"+rel)
	}
	return rest
}

// Only ends a Git command that takes paths: the folder alone. Call it only when the folder is held.
func (o Own) Only() []string {
	only := []string{"--"}
	for _, rel := range o.rels {
		only = append(only, ":(top,icase,literal)"+rel)
	}
	return only
}

// Add is `git add -A` for everything in the repository but the folder: the command it always was when the folder is not
// held. When it is, Added reads how it ended, and the member's add.ignoreErrors is turned off under both its spellings:
// with it, Git also answers 1 after going on past a file it could not add.
func (o Own) Add() []string {
	if !o.Held() {
		return []string{"add", "-A"}
	}
	return append([]string{"-c", "add.ignoreErrors=false", "-c", "add.ignore-errors=false", "add", "-A"}, o.Rest()...)
}

// Added reads how the command of Add ended. Git answers 1, having added everything else, when a rule of the repository
// ignores the folder: it takes the exclusion for a request to add it. Any file it can't add ends it with 128.
func (o Own) Added(err error) error {
	var exit *exec.ExitError
	if o.Held() && errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	return err
}

// add is `git add -A` in an index of mima's own, without the folder, nor what the pathspecs of except leave out.
func (o Own) add(ctx context.Context, root string, env, options []string, except ...string) error {
	cmd := git(ctx, root, env, append(slices.Clone(options), o.Add()...)...)
	if len(except) > 0 {
		// On its input: a repository may have more of them than a command line holds.
		paths := []string{":/"}
		if o.Held() {
			paths = o.Rest()[1:]
		}
		cmd = git(ctx, root, env, append(slices.Clone(options), "-c", "add.ignoreErrors=false", "-c", "add.ignore-errors=false",
			"add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")...)
		cmd.Stdin = strings.NewReader(strings.Join(append(paths, except...), "\x00"))
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := o.Added(cmd.Run())
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return errors.New(line)
		}
	}
	return err
}

// through says whether one of the repository's paths goes through the folder, by what is on disk: under another case,
// or by a link.
func (o Own) through(names []string) bool {
	if o.info == nil || !o.Held() {
		return false
	}
	seen := map[string]bool{}
	for _, name := range names {
		for at := name; at != "." && at != "/" && at != ""; at = path.Dir(at) {
			if _, done := seen[at]; done {
				break
			}
			info, err := os.Stat(filepath.Join(o.root, filepath.FromSlash(at)))
			seen[at] = err == nil && os.SameFile(info, o.info)
			if seen[at] {
				return true
			}
		}
	}
	return false
}

// without takes the folder's entries out of this index, which is a copy: what the member staged or committed of it is
// theirs, and no tree of mima's holds it.
func (x index) without(ctx context.Context) error {
	if !x.own.Held() {
		return nil
	}
	names, err := x.names(ctx, append([]string{"ls-files", "-z"}, x.own.Only()...)...)
	if err != nil || len(names) == 0 {
		return err
	}
	slices.Sort(names)
	_, err = x.git(ctx, slices.Compact(names), "update-index", "--force-remove", "-z", "--stdin")
	return err
}
