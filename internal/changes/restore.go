package changes

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Going back to a snapshot of a worktree's files (MIM-138, decision 0116). The files change and nothing else does: the
// member's index, the branch, its commits and the remotes stay as they are.

// ErrHalfway is a Restore that failed and could not put everything back either: the snapshot it made first holds it.
var ErrHalfway = errors.New("some files could not be put back")

// index is a copy of the repository's, for this work alone.
type index struct {
	root string
	env  []string
	// options go before Git's command.
	options []string
	// own is mima's own folder, which this index leaves out.
	own Own
	// raw are files under a filter that is off, which mima writes and checks itself, byte for byte (raw.go).
	raw []string
}

func (x index) git(ctx context.Context, stdin []string, args ...string) (string, error) {
	cmd := git(ctx, x.root, x.env, append(x.settings(), args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if stdin != nil {
		cmd.Stdin = strings.NewReader(strings.Join(stdin, "\x00") + "\x00")
	}
	if err := cmd.Run(); err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return stdout.String(), errors.New(line)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

// settings are the options of every command on this index.
func (x index) settings() []string {
	return append(slices.Clone(x.options), "-c", "core.safecrlf=false", "-c", "submodule.recurse=false",
		"-c", "advice.addEmbeddedRepo=false")
}

// names runs a command that lists paths, with -z.
func (x index) names(ctx context.Context, args ...string) ([]string, error) {
	out, err := x.git(ctx, nil, args...)
	return split(out), err
}

func split(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(s string) bool { return s == "" })
}

// there says whether something other than a folder is at the repository's path.
func (x index) there(name string) bool {
	info, err := os.Lstat(filepath.Join(x.root, filepath.FromSlash(name)))
	return err == nil && !info.IsDir()
}

// errNotRoot is a folder that lost its .git, with another repository around it.
var errNotRoot = errors.New("the folder is not a worktree")

// isRoot says whether the folders are the same one, however each is written.
func isRoot(dir, root string) bool {
	a, errA := os.Stat(dir)
	b, errB := os.Stat(root)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// SnapshotWorktree is Snapshot for a worktree's own folder: any other is refused.
func SnapshotWorktree(ctx context.Context, dir, own, ref string) (string, error) {
	if root := line(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel"); !isRoot(dir, root) {
		return "", errNotRoot
	}
	return Snapshot(ctx, dir, own, ref)
}

// Restore makes the files of the worktree at dir those of the tree `to`, new and deleted ones included. What was there
// is kept first in ref, whose tree it returns, with the files it writes over, or whose folder it removes, even when Git
// ignores them. Any other file Git ignores by the rules of `to` stays. An error means that nothing changed, unless it is
// ErrHalfway. Nothing of own, mima's own folder, is kept, written or removed when the repository holds it, whatever
// `to` has there: a tree that needs its place is refused. So is one that would write or remove anything through a link Git
// walks into, wherever it leads. asOnDisk says that `to` is a snapshot of this mima's, which holds the files under a
// filter that is off as their bytes on disk: Git then runs no program that the repository's settings name, writes those
// bytes, and keeps them so in ref (decision 0113). An older mima's went through the filters, and goes back through them.
func Restore(ctx context.Context, dir, own, ref, to string, asOnDisk bool) (string, error) {
	out, err := output(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-path", "index")
	places := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if err != nil {
		return "", err
	}
	if len(places) != 2 {
		return "", errors.New("git did not say where the repository is")
	}
	if !isRoot(dir, strings.TrimSpace(places[0])) {
		return "", errNotRoot
	}
	held, err := OwnAt(strings.TrimSpace(places[0]), own)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "mimamori-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	unasked := Unasked
	if !asOnDisk {
		unasked = UnaskedWithFilters
	}
	g, err := unasked(ctx, strings.TrimSpace(places[0]), filepath.Join(tmp, "no-hooks"), nil)
	if err != nil {
		return "", err
	}
	var raw []string
	named := func(name string) index {
		env := append(slices.Clone(g.Env()), "GIT_INDEX_FILE="+filepath.Join(tmp, name))
		return index{root: strings.TrimSpace(places[0]), env: env, options: noHooks(tmp), own: held, raw: raw}
	}
	if held.Held() {
		// The tree without the folder: an older mima may have taken it.
		goal := named("to")
		if _, err := goal.git(ctx, nil, "read-tree", to); err != nil {
			return "", err
		}
		if err := goal.without(ctx); err != nil {
			return "", err
		}
		if to, err = goal.git(ctx, nil, "write-tree"); err != nil {
			return "", err
		}
		to = strings.TrimSpace(to)
	}
	work := named("work")
	if err := copyIndex(strings.TrimSpace(places[1]), filepath.Join(tmp, "work")); err != nil {
		return "", err
	}
	if held, err = held.Linked(func(args ...string) (string, error) { return work.git(ctx, nil, args...) }); err != nil {
		return "", err
	}
	work.own = held
	if err := work.without(ctx); err != nil {
		return "", err
	}
	except, err := work.offSpecs(ctx, g)
	if err != nil {
		return "", err
	}
	if err := held.add(ctx, work.root, work.env, work.settings(), except...); err != nil {
		return "", err
	}
	if err := work.unfilter(ctx, g, true); err != nil {
		return "", err
	}
	if err := work.addInTheWay(ctx, to); err != nil {
		return "", err
	}
	from, err := work.git(ctx, nil, "write-tree")
	if err != nil {
		return "", err
	}
	from = strings.TrimSpace(from)
	if _, err := work.git(ctx, nil, "update-ref", ref, from); err != nil {
		return "", err
	}
	if from == to {
		return from, nil
	}
	gone, err := work.names(ctx, "diff-tree", "-r", "-z", "--no-renames", "--name-only", "--diff-filter=D", from, to)
	if err != nil {
		return "", err
	}
	written, err := work.names(ctx, "diff-tree", "-r", "-z", "--no-renames", "--name-only", "--diff-filter=A", from, to)
	if err != nil {
		return "", err
	}
	changed, err := work.names(ctx, "diff-tree", "-r", "-z", "--no-renames", "--name-only", from, to)
	if err != nil {
		return "", err
	}
	if err := held.inTheWay(changed); err != nil {
		return "", err
	}
	// Git would convert the files under a filter that is off: mima writes them itself.
	if raw, err = work.rawAmong(ctx, g, from, to, changed); err != nil {
		return "", err
	}
	work.raw = raw
	target := to
	if len(raw) > 0 {
		if target, err = named("mid").mixed(ctx, to, from, raw); err != nil {
			return "", err
		}
	}
	err = work.become(ctx, from, target, work.notRaw(gone), work.notRaw(written))
	if err == nil {
		err = work.writeRaw(ctx, to, raw)
	}
	if err == nil {
		err = named("spared").spare(ctx, from, gone)
	}
	if err != nil {
		if named("back").rollback(context.WithoutCancel(ctx), from, gone, written) != nil {
			return from, ErrHalfway
		}
		return "", err
	}
	return from, nil
}

// addInTheWay adds the files that are where the tree has something and that this index leaves out: they are ignored.
// Where the tree has a file and a folder is now, they are all those of the folder.
func (x index) addInTheWay(ctx context.Context, tree string) error {
	missing, err := x.names(ctx, "diff-index", "--cached", "-z", "--no-renames", "--name-only", "--diff-filter=D", tree)
	if err != nil {
		return err
	}
	var add []string
	for _, name := range missing {
		inside, err := x.inside(name)
		if err != nil {
			return err
		}
		add = append(add, inside...)
		// Itself, or a file where one of its folders was.
		for at := name; at != "."; at = path.Dir(at) {
			if !x.there(at) {
				continue
			}
			if !slices.Contains(add, at) {
				add = append(add, at)
			}
			break
		}
	}
	if len(add) == 0 {
		return nil
	}
	if err := x.own.inTheWay(add); err != nil {
		return err
	}
	known, err := x.names(ctx, "ls-files", "-z")
	if err != nil {
		return err
	}
	folded := map[string][]string{}
	for _, name := range known {
		folded[strings.ToLower(name)] = append(folded[strings.ToLower(name)], name)
	}
	add = slices.DeleteFunc(add, func(name string) bool { return x.same(name, folded[strings.ToLower(name)]) })
	if len(add) == 0 {
		return nil
	}
	_, err = x.git(ctx, add, "update-index", "--add", "-z", "--stdin")
	return err
}

// inside lists every file of the folder at the repository's path, none when there is no folder. One that holds a
// repository is refused: Git keeps no file of its .git.
func (x index) inside(name string) ([]string, error) {
	folder := filepath.Join(x.root, filepath.FromSlash(name))
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return nil, nil
	}
	var all []string
	err := filepath.WalkDir(folder, func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") {
			return errors.New("a repository is in the way")
		}
		if entry.IsDir() {
			return nil
		}
		in, err := filepath.Rel(x.root, at)
		all = append(all, filepath.ToSlash(in))
		return err
	})
	return all, err
}

// become checks the tree `to` out over `from`, which this index and the files match, and proves that it did.
func (x index) become(ctx context.Context, from, to string, gone, written []string) error {
	if err := x.hide(ctx); err != nil {
		return err
	}
	if _, err := x.git(ctx, nil, "read-tree", "-m", "-u", from, to); err != nil {
		return err
	}
	if err := x.hide(ctx); err != nil {
		return err
	}
	// Git goes on past a file it can't delete, with a warning only.
	if name := x.left(gone, written); name != "" {
		return errors.New("a file could not be deleted: " + path.Base(name))
	}
	return x.matches(ctx)
}

// left is one of the names still there, or "", unless it is one of the others.
func (x index) left(names, others []string) string {
	for _, name := range names {
		if x.there(name) && !x.same(name, others) {
			return name
		}
	}
	return ""
}

// same says whether the file is one of the others under another case, on a disk that does not tell them apart.
func (x index) same(name string, others []string) bool {
	return slices.ContainsFunc(others, func(other string) bool {
		if !strings.EqualFold(other, name) {
			return false
		}
		a, errA := os.Lstat(filepath.Join(x.root, filepath.FromSlash(name)))
		b, errB := os.Lstat(filepath.Join(x.root, filepath.FromSlash(other)))
		return errA == nil && errB == nil && os.SameFile(a, b)
	})
}

// matches says whether the files are this index's.
func (x index) matches(ctx context.Context) error {
	// Its status says that some differ, which the next command lists.
	_, _ = x.git(ctx, nil, "update-index", "-q", "--refresh")
	differ, err := x.names(ctx, "diff-files", "-z", "--name-only", "--ignore-submodules")
	if err == nil && len(differ) > 0 {
		err = errors.New("a file could not be written: " + path.Base(differ[0]))
	}
	return err
}

// spare writes again the files of `from` that went, when the rules now there ignore them.
func (x index) spare(ctx context.Context, from string, gone []string) error {
	if len(gone) == 0 {
		return nil
	}
	// Status 1: none is ignored.
	out, _ := x.git(ctx, gone, "check-ignore", "--no-index", "-z", "--stdin")
	// A file of the tree may be where one of their folders was, or a folder of it where one of them was: it stays.
	ignored := slices.DeleteFunc(split(out), func(name string) bool {
		if _, err := os.Lstat(filepath.Join(x.root, filepath.FromSlash(name))); err == nil {
			return true
		}
		for at := name; at != "."; at = path.Dir(at) {
			if x.there(at) {
				return true
			}
		}
		return false
	})
	if len(ignored) == 0 {
		return nil
	}
	if err := x.own.inTheWay(ignored); err != nil {
		return err
	}
	if err := x.writeRaw(ctx, from, slices.DeleteFunc(slices.Clone(ignored), func(name string) bool { return !slices.Contains(x.raw, name) })); err != nil {
		return err
	}
	if ignored = x.notRaw(ignored); len(ignored) == 0 {
		return nil
	}
	if _, err := x.git(ctx, nil, "read-tree", from); err != nil {
		return err
	}
	_, err := x.git(ctx, ignored, "checkout-index", "-f", "-z", "--stdin")
	return err
}

// rollback makes the files those of `from` again, after a Restore that stopped on the way.
func (x index) rollback(ctx context.Context, from string, gone, written []string) error {
	if _, err := x.git(ctx, nil, "read-tree", from); err != nil {
		return err
	}
	// A link made since then: nothing goes through it.
	if err := x.own.inTheWay(slices.Concat(gone, written)); err != nil {
		return err
	}
	// What was at these places before is in `from`: what is there now was written since.
	for _, name := range x.notRaw(written) {
		if x.left([]string{name}, gone) == "" {
			continue
		}
		if err := os.Remove(filepath.Join(x.root, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	if err := x.writeRaw(ctx, from, x.raw); err != nil {
		return err
	}
	if err := x.hide(ctx); err != nil {
		return err
	}
	_, _ = x.git(ctx, nil, "update-index", "-q", "--refresh")
	differ, err := x.names(ctx, "diff-files", "-z", "--name-only", "--ignore-submodules")
	if err != nil {
		return err
	}
	if len(differ) > 0 {
		if err := x.own.inTheWay(differ); err != nil {
			return err
		}
		if _, err := x.git(ctx, differ, "checkout-index", "-f", "-z", "--stdin"); err != nil {
			return err
		}
	}
	return x.matches(ctx)
}

// ForgetUnder removes the snapshots whose refs start with prefix, which ends with a slash.
func ForgetUnder(ctx context.Context, dir, prefix string) {
	for _, ref := range lines(ctx, dir, "for-each-ref", "--format=%(refname)", prefix) {
		Forget(ctx, dir, ref)
	}
}
