package changes

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Git for Windows takes a junction for a folder and walks into it (MIM-214, decision 0121). One that leads to mima's own
// folder, into it or to a folder that holds it makes one more place of that folder in the repository, left out like the
// others. Going back to a snapshot writes and removes nothing through any junction, wherever it leads, and removing a
// worktree leaves what its junctions lead to.

// ErrLink is a link Git would walk into and mima can't follow: the caller makes no tree and no commit.
var ErrLink = errors.New("a link that can't be followed could lead to ~/.mimamori")

var (
	// errLinked is a tree that can't be gone back to without writing or removing something through a link.
	errLinked   = errors.New("a link to another folder is in the way")
	errUnlinked = errors.New("a link in the worktree could not be removed")
	errKept     = errors.New("it changed, or git would not remove it as it is")
	errFollowed = errors.New("git follows a file behind one of its links")
)

// Linked adds the places of the folder that a link in the repository makes. run runs Git at the repository's top: its
// list of the files it follows and of the new ones names every folder it would walk into, and each is looked at once.
func (o Own) Linked(run func(args ...string) (string, error)) (Own, error) {
	if !walksLinks || o.info == nil {
		return o, nil
	}
	out, err := run(append([]string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}, o.Rest()...)...)
	if err != nil {
		return Own{}, err
	}
	return o.past(split(out))
}

// Missed says whether one of the names Git listed, with -z, is in a place of the folder that Linked did not find: of a
// link made since.
func (o Own) Missed(names string) bool {
	now, err := o.past(split(names))
	return err != nil || len(now.rels) > len(o.rels)
}

// past adds the places of the folder that a link above one of the names makes.
func (o Own) past(names []string) (Own, error) {
	if !walksLinks || o.info == nil {
		return o, nil
	}
	o.rels = slices.Clone(o.rels)
	seen := map[string]bool{}
	for _, name := range names {
		for i := range len(name) {
			if name[i] != '/' {
				continue
			}
			at := name[:i]
			if !seen[at] {
				seen[at] = true
				place, err := o.behind(at)
				if err != nil {
					return Own{}, err
				}
				if place != "" && !o.placed(place) {
					o.rels = append(o.rels, place)
				}
			}
			if o.placed(at) {
				break
			}
		}
	}
	return o, nil
}

// placed says whether the name is one of the folder's places.
func (o Own) placed(name string) bool {
	return slices.ContainsFunc(o.rels, func(rel string) bool { return strings.EqualFold(rel, name) })
}

// has says whether the name is in one of the folder's places.
func (o Own) has(name string) bool {
	return slices.ContainsFunc(o.rels, func(rel string) bool {
		return len(name) >= len(rel) && strings.EqualFold(name[:len(rel)], rel) && (len(name) == len(rel) || name[len(rel)] == '/')
	})
}

// behind is the folder's place when the repository's path is a link that leads to it, into it or above it; else "".
func (o Own) behind(name string) (string, error) {
	file := filepath.Join(o.root, filepath.FromSlash(name))
	if link, err := walkedInto(file); err != nil {
		return "", ErrLink
	} else if !link {
		return "", nil
	}
	target, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", ErrLink
	}
	at, err := realPath(file)
	if err != nil {
		return "", ErrLink
	}
	for {
		here, err := os.Stat(at)
		if err != nil {
			return "", ErrLink
		}
		if os.SameFile(here, o.info) {
			return name, nil
		}
		parent := filepath.Dir(at)
		// A thread's worktree is in the folder: what a link leads to inside the worktree is the thread's own.
		if parent == at || os.SameFile(here, o.top) {
			break
		}
		at = parent
	}
	rel, err := under(target, o.real)
	if err != nil {
		return "", ErrLink
	}
	if rel == "" {
		return "", nil
	}
	return name + "/" + rel, nil
}

// inTheWay refuses paths to write or remove when one goes through mima's own folder, or through a link Git walks into.
func (o Own) inTheWay(names []string) error {
	if o.through(names) {
		return errInOwn
	}
	if !walksLinks {
		return nil
	}
	seen := map[string]bool{}
	for _, name := range names {
		for at := name; at != "." && at != "/" && at != "" && !seen[at]; at = path.Dir(at) {
			seen[at] = true
			if link, err := walkedInto(filepath.Join(o.root, filepath.FromSlash(at))); link || err != nil {
				return errLinked
			}
		}
	}
	return nil
}

// clean says whether Git's status in dir, with these options, has nothing but mima's own folder. Any doubt says no.
func clean(ctx context.Context, dir, folder string, run func(dir string, args ...string) (string, error), options ...string) bool {
	status, err := uncommitted(ctx, dir, folder, run, options...)
	return err == nil && status == ""
}

// uncommitted is Git's status in dir, with these options, but for mima's own folder. An error means that it can't tell.
func uncommitted(ctx context.Context, dir, folder string, run func(dir string, args ...string) (string, error), options ...string) (string, error) {
	args := append([]string{"status", "--porcelain"}, options...)
	status, err := run(dir, append(slices.Clone(args), "--untracked-files=normal")...)
	if err != nil || status == "" {
		return "", err
	}
	root := line(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel")
	own, err := OwnAt(root, folder)
	if err != nil {
		return "", err
	}
	own, err = own.Linked(func(args ...string) (string, error) { return run(root, args...) })
	if err != nil || !own.Held() {
		return status, err
	}
	// File by file: a new folder may hold mima's and something else.
	return run(dir, append(append(args, "--untracked-files=all"), own.Rest()...)...)
}

// linksIn are the links Git would walk into in the worktree at dir, by their paths in it, with forward slashes.
func linksIn(dir string) ([]string, error) {
	if !walksLinks {
		return nil, nil
	}
	var links []string
	err := filepath.WalkDir(dir, func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errUnlinked
		}
		if entry.IsDir() || entry.Type().IsRegular() {
			return nil
		}
		link, err := walkedInto(at)
		if err == nil && !link {
			return nil
		}
		name, failed := filepath.Rel(dir, at)
		if err != nil || failed != nil || at == dir {
			return errUnlinked
		}
		links = append(links, filepath.ToSlash(name))
		return nil
	})
	return links, err
}

// removable refuses a worktree that Git would not remove once its links are gone: it would stay without them. Git wants no
// change and nothing new, no lock, and no submodule with its files. A file it follows behind a link would go with the link.
func removable(ctx context.Context, dir, own string, links []string) error {
	if !Clean(ctx, dir, own) {
		return errKept
	}
	its, err := output(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return errKept
	}
	for _, name := range []string{"locked", "modules"} {
		if _, err := os.Lstat(filepath.Join(strings.TrimSpace(its), name)); !errors.Is(err, fs.ErrNotExist) {
			return errKept
		}
	}
	followed, err := output(ctx, dir, nil, "ls-files", "-z", "--stage")
	if err != nil {
		return errKept
	}
	behind := map[string]bool{}
	for _, link := range links {
		behind[strings.ToLower(link)] = true
	}
	for _, entry := range split(followed) {
		about, name, _ := strings.Cut(entry, "\t")
		if strings.HasPrefix(about, "160000 ") {
			// One whose files were never fetched is no matter.
			if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name), ".git")); !errors.Is(err, fs.ErrNotExist) {
				return errKept
			}
		}
		for at := strings.ToLower(name); at != "."; at = path.Dir(at) {
			if behind[at] {
				return errFollowed
			}
		}
	}
	return nil
}

// unlink removes these links of the worktree at dir, and nothing of what they lead to.
func unlink(dir string, links []string) error {
	for _, link := range links {
		if os.Remove(filepath.Join(dir, filepath.FromSlash(link))) != nil {
			return errUnlinked
		}
	}
	return nil
}
