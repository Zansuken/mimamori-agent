// Package changes compares a driven thread's folder with where the thread started (MIM-76, decision 0088). Its patches
// are masked before they leave the package, and a .env file never has one.
package changes

import (
	"bufio"
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The limits of packages/protocol: a file's patch and all of them, in bytes, and how many files.
const (
	MaxPatch = 64 << 10
	MaxTotal = 512 << 10
	MaxFiles = 300
	maxPath  = 1_000
)

// Why a file has no patch.
const (
	OmittedLarge  = "large"
	OmittedBinary = "binary"
	OmittedSecret = "secret"
)

// File is one changed file, its paths relative to the repository.
type File struct {
	Path string
	// From is where a renamed file was.
	From    string
	State   string
	Added   int
	Removed int
	// Patch is its hunks, from the first `@@`; empty when only its name or mode changed. Nil: Omitted says why.
	Patch   *string
	Omitted string
}

// Changes are the files that differ, at most MaxFiles, with the totals of them all.
type Changes struct {
	Files          []File
	More           int
	Added, Removed int
	// Masked says a secret was masked in a path or a patch.
	Masked bool
	// Unsure says that files under a filter that is off were left out: they may have changed, mima can't tell.
	Unsure bool
}

// Compare lists what changed in dir's repository from a commit or a tree to its files as they are now. It writes nothing
// in the repository. Nothing of own, mima's own folder, is compared when the repository holds it. Nobody clicked for it:
// Git runs no program that the repository's settings name (decision 0113). asOnDisk says that from is a Snapshot, which
// holds the files under a filter that is off as their bytes on disk: such a file is compared by its bytes. Otherwise
// from's copy went through the filter, and one Git sees as touched is left out, which Unsure says.
func Compare(ctx context.Context, dir, own, from string, asOnDisk bool, masker *mask.Masker) (Changes, error) {
	now, done, err := snapshot(ctx, dir, own, false, asOnDisk)
	if err != nil {
		return Changes{}, err
	}
	defer done()
	var touched, left []string
	if !asOnDisk {
		if touched, err = now.guard.unfiltered(ctx, now.root); err != nil {
			return Changes{}, err
		}
	}
	// The same options each time, so the three lists have the same files in the same order.
	diff := func(format ...string) []string {
		args := []string{"-c", "diff.suppressBlankEmpty=false", "diff-tree", "-r", "-M", "--no-ext-diff", "--no-textconv", "--no-color"}
		args = append(append(append(args, format...), from, now.id), now.own.Rest()...)
		if len(left) > 0 && !now.own.Held() {
			args = append(args, "--", ":/")
		}
		for _, name := range left {
			args = append(args, ":(top,exclude,literal)"+name)
		}
		return args
	}
	raw, err := output(ctx, now.root, now.env, diff("--raw", "-z")...)
	if err != nil {
		return Changes{}, err
	}
	if now.own.Missed(raw) {
		// A link made since the files were listed, or one over files that only the commit it starts from has.
		if now.own, err = now.own.past(split(raw)); err != nil {
			return Changes{}, err
		}
		if raw, err = output(ctx, now.root, now.env, diff("--raw", "-z")...); err != nil {
			return Changes{}, err
		}
	}
	stat, err := output(ctx, now.root, now.env, diff("--numstat", "-z")...)
	if err != nil {
		return Changes{}, err
	}
	files, sections, err := list(raw, stat)
	if err != nil {
		return Changes{}, err
	}
	for _, f := range files {
		// Added or deleted, it changed whatever its bytes are.
		if (f.State == "modified" || f.State == "renamed") && slices.Contains(touched, f.Path) {
			left = append(left, f.Path)
		}
	}
	if len(left) > 0 {
		if raw, err = output(ctx, now.root, now.env, diff("--raw", "-z")...); err != nil {
			return Changes{}, err
		}
		if stat, err = output(ctx, now.root, now.env, diff("--numstat", "-z")...); err != nil {
			return Changes{}, err
		}
		if files, sections, err = list(raw, stat); err != nil {
			return Changes{}, err
		}
	}
	c := Changes{Files: files, Unsure: len(left) > 0}
	for _, f := range files {
		c.Added += f.Added
		c.Removed += f.Removed
	}
	if len(files) > MaxFiles {
		c.Files, c.More = files[:MaxFiles:MaxFiles], len(files)-MaxFiles
	}
	if len(c.Files) == 0 {
		return c, nil
	}
	patches, err := readPatches(ctx, now, diff("-p", "-U3", "--submodule=short"), sections[:len(c.Files)])
	if err != nil {
		return Changes{}, err
	}
	total := 0
	clean := func(s string) string {
		s = strings.ToValidUTF8(s, "\uFFFD")
		hidden := masker.Text(s)
		c.Masked = c.Masked || hidden != s
		return hidden
	}
	// Read once for the secrets first: one a file names is masked in those before it too. The masker remembers them.
	for i, f := range c.Files {
		if !envFile(f.Path) && !envFile(f.From) && f.Omitted == "" && len(patches[i]) <= MaxPatch {
			clean(patches[i])
		}
	}
	for i := range c.Files {
		f := &c.Files[i]
		switch {
		case envFile(f.Path) || envFile(f.From):
			f.Omitted = OmittedSecret
		case f.Omitted != "":
		case len(patches[i]) > MaxPatch:
			f.Omitted = OmittedLarge
		default:
			patch := clean(patches[i])
			if len(patch) > MaxPatch || total+len(patch) > MaxTotal {
				f.Omitted = OmittedLarge
				break
			}
			total += len(patch)
			f.Patch = &patch
		}
		f.Path, f.From = shorten(clean(f.Path)), shorten(clean(f.From))
	}
	return c, nil
}

func envFile(name string) bool {
	return strings.HasPrefix(strings.ToLower(path.Base(name)), ".env")
}

// shorten keeps the end of a path too long, which names the file.
func shorten(name string) string {
	runes := []rune(name)
	if len(runes) <= maxPath/2 {
		return name
	}
	return "…" + string(runes[len(runes)-maxPath/2+1:])
}

// list reads diff-tree's --raw and --numstat, with -z: the files, and how many sections each has in the patch.
func list(raw, stat string) ([]File, []int, error) {
	var files []File
	var sections []int
	fields := strings.Split(raw, "\x00")
	next := func() string {
		if len(fields) == 0 {
			return ""
		}
		field := fields[0]
		fields = fields[1:]
		return field
	}
	for len(fields) > 1 {
		head := strings.Fields(next())
		if len(head) != 5 {
			return nil, nil, errors.New("git's list of changes can't be read")
		}
		f, count := File{}, 1
		switch head[4][0] {
		case 'A':
			f.State = "added"
		case 'D':
			f.State = "deleted"
		case 'R':
			f.State = "renamed"
			f.From = next()
		case 'T':
			// A file that became a link, or back: the patch removes one and adds the other.
			f.State, count = "modified", 2
		default:
			f.State = "modified"
		}
		f.Path = next()
		files, sections = append(files, f), append(sections, count)
	}
	fields = strings.Split(stat, "\x00")
	for i := range files {
		added, rest, _ := strings.Cut(next(), "\t")
		removed, name, found := strings.Cut(rest, "\t")
		if !found {
			return nil, nil, errors.New("git's counts can't be read")
		}
		if name == "" {
			// A rename: its two names follow.
			next()
			next()
		}
		if added == "-" {
			files[i].Omitted = OmittedBinary
			continue
		}
		files[i].Added, _ = strconv.Atoi(added)
		files[i].Removed, _ = strconv.Atoi(removed)
	}
	return files, sections, nil
}

// readPatches reads the hunks of the first files, each cut just past MaxPatch, whatever the size of the whole diff.
func readPatches(ctx context.Context, now tree, args []string, sections []int) ([]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := git(ctx, now.root, now.env, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	patches := make([]string, len(sections))
	file, left := -1, 0
	var hunks strings.Builder
	end := func() {
		if file >= 0 {
			patches[file] = hunks.String()
		}
		hunks.Reset()
	}
	reader := bufio.NewReaderSize(stdout, 64<<10)
	inHunk, lineStart, enough := false, true, false
	for {
		chunk, err := reader.ReadSlice('\n')
		// A line of a hunk starts with a space, +, -, @ or \: this one is always a header.
		if lineStart && strings.HasPrefix(string(chunk[:min(len(chunk), 11)]), "diff --git ") {
			inHunk = false
			if left > 0 {
				left--
			} else {
				end()
				file++
				if file == len(sections) {
					enough = true
					break
				}
				left = sections[file] - 1
			}
		} else if lineStart && len(chunk) > 1 && chunk[0] == '@' {
			inHunk = true
		}
		if inHunk && hunks.Len() <= MaxPatch {
			hunks.Write(chunk[:min(len(chunk), MaxPatch+1-hunks.Len())])
		}
		lineStart = len(chunk) > 0 && chunk[len(chunk)-1] == '\n'
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			break
		}
	}
	if enough {
		// The files past the limit: git has nothing more to say.
		cancel()
		_ = cmd.Wait()
		return patches, nil
	}
	end()
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	if file != len(sections)-1 {
		return nil, errors.New("git's patch can't be read")
	}
	return patches, nil
}
