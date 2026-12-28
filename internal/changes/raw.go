package changes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Files under a filter that is off (decision 0113, MIM-217): a snapshot keeps them as their bytes on disk, and going back
// writes those bytes, whatever the repository's rules on line endings, `ident` or encodings say. Git converts in both
// directions, so mima hashes them with `git hash-object --no-filters` and writes them itself.

// racy is how long after it was read a file's time must be for its stat data to vouch for it: a file written in the same
// tick as the read may hold other bytes under the same time and size. Two seconds covers the coarsest file systems.
const racy = 2 * time.Second

// maxRaws bounds what the process remembers; past it, it starts again.
const maxRaws = 100_000

// rawSeen is a file's blob as mima hashed it, with the stat data it had then.
type rawSeen struct {
	size  int64
	mtime time.Time
	at    time.Time
	blob  string
}

// raws are the blobs of the files under a filter that is off, by repository and path: an untouched file is hashed once
// per run of mima, not at each snapshot and comparison.
var raws = struct {
	sync.Mutex
	seen map[string]rawSeen
}{seen: map[string]rawSeen{}}

func rawKey(root, name string) string { return root + "\x00" + name }

// offEntry is a file of an index that a filter that is off covers.
type offEntry struct{ mode, name string }

// offFiles lists the files of this index that a filter that is off covers and that are on disk: not a repository in
// this one, nor a link, nor a file a sparse checkout leaves out, nor one in a conflict.
func (x index) offFiles(ctx context.Context, g *Guard) ([]offEntry, error) {
	if !g.Off() {
		return nil, nil
	}
	staged, err := x.names(ctx, "ls-files", "-z", "-t", "--stage")
	if err != nil {
		return nil, err
	}
	var files []offEntry
	for _, line := range staged {
		head, name, _ := strings.Cut(line, "\t")
		// The tag, the mode, the blob and the stage. S: outside the sparse checkout.
		fields := strings.Fields(head)
		if len(fields) != 4 || fields[0] != "H" || fields[3] != "0" || (fields[1] != "100644" && fields[1] != "100755") {
			continue
		}
		files = append(files, offEntry{fields[1], name})
	}
	if len(files) == 0 {
		return nil, nil
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name
	}
	off, err := x.offNames(ctx, g, names)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(f offEntry) bool { return !slices.Contains(off, f.name) }), nil
}

// offNames are those of the names that a filter that is off covers, by the attributes on disk.
func (x index) offNames(ctx context.Context, g *Guard, names []string) ([]string, error) {
	if !g.Off() || len(names) == 0 {
		return nil, nil
	}
	named, err := x.git(ctx, names, "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return nil, err
	}
	var off []string
	for fields := strings.Split(named, "\x00"); len(fields) >= 3; fields = fields[3:] {
		if slices.Contains(g.off, fields[2]) {
			off = append(off, fields[0])
		}
	}
	return off, nil
}

// touched says whether Git sees touched a file it has under a filter that is off, still there: its copy went through the
// filter, so mima can't tell whether its bytes changed. Any doubt says yes.
func (g *Guard) touched(ctx context.Context, root string) bool {
	if !g.Off() {
		return false
	}
	changed, err := g.git(ctx, root, "", "ls-files", "-z", "--modified")
	if err != nil {
		return true
	}
	names := split(changed)
	if len(names) == 0 {
		return false
	}
	named, err := g.git(ctx, root, strings.Join(names, "\x00"), "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return true
	}
	for fields := strings.Split(named, "\x00"); len(fields) >= 3; fields = fields[3:] {
		if !slices.Contains(g.off, fields[2]) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(fields[0]))); err == nil {
			return true
		}
	}
	return false
}

// offSpecs are pathspecs that leave out of `git add` the new and changed files a filter that is off covers: Git would
// convert them, and may refuse one (an encoding it can't read). unfilter adds them. They are named one by one: before
// 2.44, `git add` takes no pathspec by attribute.
func (x index) offSpecs(ctx context.Context, g *Guard) ([]string, error) {
	if !g.Off() {
		return nil, nil
	}
	changed, err := x.names(ctx, append([]string{"ls-files", "-z", "--modified", "--others", "--exclude-standard"}, x.own.Rest()...)...)
	if err != nil {
		return nil, err
	}
	// A folder is a repository in this one, which goes through no filter.
	changed = slices.DeleteFunc(changed, func(name string) bool { return strings.HasSuffix(name, "/") })
	off, err := x.offNames(ctx, g, changed)
	if err != nil {
		return nil, err
	}
	specs := make([]string, len(off))
	for i, name := range off {
		specs[i] = ":(top,exclude,literal)" + name
	}
	return specs, nil
}

// unfilter makes this index hold, for each file under a filter that is off, its bytes on disk: Git would keep the copy
// it has of one it thinks unchanged, which went through the filter (a Git LFS pointer where the file holds its content),
// and would convert its line endings or encoding. New files are added, deleted ones removed. Without all, a file the
// index has and that is still there keeps what the index holds for it, as a comparison with a commit needs. Their blobs
// go in the repository's own objects, which g reads.
func (x index) unfilter(ctx context.Context, g *Guard, all bool) error {
	if !g.Off() {
		return nil
	}
	files, err := x.offFiles(ctx, g)
	if err != nil {
		return err
	}
	others, err := x.names(ctx, append([]string{"ls-files", "-z", "--others", "--exclude-standard"}, x.own.Rest()...)...)
	if err != nil {
		return err
	}
	if others, err = x.offNames(ctx, g, others); err != nil {
		return err
	}
	var gone, plain, hash []string
	modes := map[string]string{}
	look := func(name, mode string, known bool) {
		info, err := os.Lstat(filepath.Join(x.root, filepath.FromSlash(name)))
		switch {
		case err != nil:
			if known {
				gone = append(gone, name)
			}
		case !info.Mode().IsRegular():
			// A link or a folder goes through no filter: Git adds it as it does.
			plain = append(plain, name)
		case known && !all:
		default:
			if runtime.GOOS != "windows" || mode == "" {
				mode = "100644"
				if info.Mode()&0o111 != 0 {
					mode = "100755"
				}
			}
			modes[name] = mode
			hash = append(hash, name)
		}
	}
	for _, f := range files {
		look(f.name, f.mode, true)
	}
	for _, name := range others {
		look(name, "", false)
	}
	if len(gone) > 0 {
		if _, err := x.git(ctx, gone, "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return err
		}
	}
	if len(plain) > 0 {
		if _, err := x.git(ctx, literal(plain), "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return err
		}
	}
	if len(hash) == 0 {
		return nil
	}
	blobs, err := rawBlobs(ctx, x.root, g.Env(), hash)
	if err != nil {
		return err
	}
	info := make([]string, len(hash))
	for i, name := range hash {
		info[i] = modes[name] + " " + blobs[name] + "\t" + name
	}
	_, err = x.git(ctx, info, "update-index", "-z", "--add", "--index-info")
	return err
}

// rawBlobs hashes the files at the repository's paths as they are on disk, unconverted, and writes their blobs among its
// objects. One untouched since mima last hashed it, and whose blob is still there, is not read again.
func rawBlobs(ctx context.Context, root string, env, names []string) (map[string]string, error) {
	at := time.Now()
	blobs := map[string]string{}
	stats := map[string]os.FileInfo{}
	var known, stale []string
	raws.Lock()
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			raws.Unlock()
			return nil, err
		}
		stats[name] = info
		seen, ok := raws.seen[rawKey(root, name)]
		if ok && seen.size == info.Size() && seen.mtime.Equal(info.ModTime()) && info.ModTime().Before(seen.at.Add(-racy)) {
			blobs[name] = seen.blob
			known = append(known, name)
		} else {
			stale = append(stale, name)
		}
	}
	raws.Unlock()
	if len(known) > 0 {
		// Git's clean-up may have taken a blob no ref held.
		ids := make([]string, len(known))
		for i, name := range known {
			ids[i] = blobs[name]
		}
		out, err := withStdin(ctx, root, env, strings.Join(ids, "\n")+"\n", "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		for i, name := range known {
			if i >= len(lines) || lines[i] != blobs[name]+" blob" {
				stale = append(stale, name)
			}
		}
	}
	if len(stale) == 0 {
		return blobs, nil
	}
	hashed, err := hashRaw(ctx, root, env, stale)
	if err != nil {
		return nil, err
	}
	raws.Lock()
	defer raws.Unlock()
	if len(raws.seen)+len(stale) > maxRaws {
		raws.seen = map[string]rawSeen{}
	}
	for i, name := range stale {
		blobs[name] = hashed[i]
		info := stats[name]
		raws.seen[rawKey(root, name)] = rawSeen{size: info.Size(), mtime: info.ModTime(), at: at, blob: hashed[i]}
	}
	return blobs, nil
}

// hashRaw is `git hash-object -w --no-filters` of each, in order.
func hashRaw(ctx context.Context, root string, env, names []string) ([]string, error) {
	var lined []string
	for _, name := range names {
		if !strings.ContainsAny(name, "\n\r") {
			lined = append(lined, name)
		}
	}
	ids := map[string]string{}
	if len(lined) > 0 {
		out, err := withStdin(ctx, root, env, strings.Join(lined, "\n")+"\n", "hash-object", "-w", "--no-filters", "--stdin-paths")
		if err != nil {
			return nil, err
		}
		got := strings.Fields(out)
		if len(got) != len(lined) {
			return nil, errors.New("git did not hash every file")
		}
		for i, name := range lined {
			ids[name] = got[i]
		}
	}
	hashed := make([]string, len(names))
	for i, name := range names {
		if id, ok := ids[name]; ok {
			hashed[i] = id
			continue
		}
		// A name --stdin-paths can't carry.
		out, err := output(ctx, root, env, "hash-object", "-w", "--no-filters", "--", name)
		if err != nil {
			return nil, err
		}
		hashed[i] = strings.TrimSpace(out)
	}
	return hashed, nil
}

func withStdin(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	cmd := git(ctx, dir, env, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return "", errors.New(line)
		}
		return "", err
	}
	return stdout.String(), nil
}

// treeEntry is a file of a tree.
type treeEntry struct{ mode, blob string }

// entries are the files of the tree at those paths.
func (x index) entries(ctx context.Context, tree string, names []string) (map[string]treeEntry, error) {
	found := map[string]treeEntry{}
	if len(names) == 0 {
		return found, nil
	}
	out, err := x.git(ctx, nil, append([]string{"ls-tree", "-r", "-z", "--full-tree", tree, "--"}, names...)...)
	if err != nil {
		return nil, err
	}
	for _, line := range split(out) {
		head, name, _ := strings.Cut(line, "\t")
		fields := strings.Fields(head)
		if len(fields) == 3 && slices.Contains(names, name) {
			found[name] = treeEntry{fields[0], fields[2]}
		}
	}
	return found, nil
}

// rawAmong are the changed files that a filter that is off covers, and that are plain files in both trees where they are:
// mima writes them itself.
func (x index) rawAmong(ctx context.Context, g *Guard, from, to string, changed []string) ([]string, error) {
	off, err := x.offNames(ctx, g, changed)
	if err != nil || len(off) == 0 {
		return nil, err
	}
	before, err := x.entries(ctx, from, off)
	if err != nil {
		return nil, err
	}
	after, err := x.entries(ctx, to, off)
	if err != nil {
		return nil, err
	}
	plain := func(e treeEntry, there bool) bool { return !there || e.mode == "100644" || e.mode == "100755" }
	return slices.DeleteFunc(off, func(name string) bool {
		a, inA := before[name]
		b, inB := after[name]
		return !plain(a, inA) || !plain(b, inB) || (!inA && !inB)
	}), nil
}

// mixed is the tree `to`, but for the names, which are as in `from`.
func (x index) mixed(ctx context.Context, to, from string, names []string) (string, error) {
	if _, err := x.git(ctx, nil, "read-tree", to); err != nil {
		return "", err
	}
	before, err := x.entries(ctx, from, names)
	if err != nil {
		return "", err
	}
	var info, gone []string
	for _, name := range names {
		if e, ok := before[name]; ok {
			info = append(info, e.mode+" "+e.blob+"\t"+name)
		} else {
			gone = append(gone, name)
		}
	}
	if len(info) > 0 {
		if _, err := x.git(ctx, info, "update-index", "-z", "--index-info"); err != nil {
			return "", err
		}
	}
	if len(gone) > 0 {
		if _, err := x.git(ctx, gone, "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return "", err
		}
	}
	tree, err := x.git(ctx, nil, "write-tree")
	return strings.TrimSpace(tree), err
}

// hide has Git leave this index's raw files alone when it compares them with the disk: they are mima's to check.
func (x index) hide(ctx context.Context) error {
	if len(x.raw) == 0 {
		return nil
	}
	known, err := x.names(ctx, append([]string{"ls-files", "-z", "--"}, literal(x.raw)...)...)
	if err != nil || len(known) == 0 {
		return err
	}
	_, err = x.git(ctx, known, "update-index", "-z", "--assume-unchanged", "--stdin")
	return err
}

func literal(names []string) []string {
	specs := make([]string, len(names))
	for i, name := range names {
		specs[i] = ":(top,literal)" + name
	}
	return specs
}

// writeRaw makes the files at the names those of the tree, byte for byte: written from their blobs, or removed where the
// tree has none.
func (x index) writeRaw(ctx context.Context, tree string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if err := x.own.inTheWay(names); err != nil {
		return err
	}
	found, err := x.entries(ctx, tree, names)
	if err != nil {
		return err
	}
	for _, name := range names {
		at := filepath.Join(x.root, filepath.FromSlash(name))
		e, ok := found[name]
		if err := os.Remove(at); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("a file could not be written: %s", path.Base(name))
		}
		if !ok {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o777); err != nil {
			return err
		}
		perm := os.FileMode(0o666)
		if e.mode == "100755" {
			perm = 0o777
		}
		file, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			return fmt.Errorf("a file could not be written: %s", path.Base(name))
		}
		cmd := git(ctx, x.root, x.env, "cat-file", "blob", e.blob)
		buffered := bufio.NewWriterSize(file, 1<<20)
		cmd.Stdout = buffered
		err = cmd.Run()
		if err == nil {
			err = buffered.Flush()
		}
		if closed := file.Close(); err == nil {
			err = closed
		}
		if err != nil {
			return fmt.Errorf("a file could not be written: %s", path.Base(name))
		}
	}
	return x.checkRaw(ctx, found, names)
}

// checkRaw proves that the files are the blobs found, and that the others are gone.
func (x index) checkRaw(ctx context.Context, found map[string]treeEntry, names []string) error {
	var there []string
	for _, name := range names {
		if _, ok := found[name]; ok {
			there = append(there, name)
		} else if _, err := os.Lstat(filepath.Join(x.root, filepath.FromSlash(name))); err == nil {
			return errors.New("a file could not be deleted: " + path.Base(name))
		}
	}
	if len(there) == 0 {
		return nil
	}
	hashed, err := hashOnly(ctx, x.root, x.env, there)
	if err != nil {
		return err
	}
	for i, name := range there {
		if hashed[i] != found[name].blob {
			return errors.New("a file could not be written: " + path.Base(name))
		}
	}
	return nil
}

// hashOnly is `git hash-object --no-filters` of each, in order, writing nothing.
func hashOnly(ctx context.Context, root string, env, names []string) ([]string, error) {
	hashed := make([]string, len(names))
	for i, name := range names {
		out, err := output(ctx, root, env, "hash-object", "--no-filters", "--", name)
		if err != nil {
			return nil, err
		}
		hashed[i] = strings.TrimSpace(out)
	}
	return hashed, nil
}

// without returns the names but those of x.raw.
func (x index) notRaw(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(x.raw, name) })
}
