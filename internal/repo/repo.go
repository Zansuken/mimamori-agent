// Package repo names the project an agent works on: the git repository it is in, or else its folder (MIM-53,
// decision 0052).
//
// It reads the repository's files directly: no git process and no network, so `mima hook` stays fast (ironclad
// rule 2). It returns a short name only, never a path, a remote URL, its host or its owner (ironclad rule 1).
package repo

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// maxDepth bounds the walk up from the working folder.
const maxDepth = 64

// maxConfig bounds how much of a git config file is read.
const maxConfig = 256 << 10

// Name is the name of the git repository that holds dir: the last segment of its `origin` remote URL without
// `.git`, else the repository root folder's name. Outside a repository it is dir's own last segment. A repository
// rooted at home (a dotfiles repository) or at a filesystem root does not count. Empty only when dir is empty.
func Name(dir, home string) string {
	folder := folderName(dir)
	if folder == "" || !filepath.IsAbs(dir) {
		return folder
	}
	start := filepath.Clean(dir)
	home = cleanOrEmpty(home)
	for current, depth := start, 0; depth < maxDepth; depth++ {
		parent := filepath.Dir(current)
		if parent == current || (home != "" && samePath(current, home)) {
			break
		}
		if gitDir, ok := findGitDir(current); ok {
			if name := lastSegment(strings.TrimSuffix(strings.TrimRight(originURL(gitDir), `/\`), ".git")); name != "" {
				return name
			}
			if name := folderName(current); name != "" {
				return name
			}
			return folder
		}
		current = parent
	}
	return folder
}

// findGitDir finds dir/.git: a folder, or a file `gitdir: <path>` (worktrees, submodules).
func findGitDir(dir string) (string, bool) {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return dotGit, true
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", false
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	target, ok := strings.CutPrefix(line, "gitdir:")
	target = strings.TrimSpace(target)
	if !ok || target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return "", false
	}
	return target, true
}

// originURL is `remote.origin.url` from the repository's config, following a worktree's `commondir`.
func originURL(gitDir string) string {
	if raw, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common := strings.TrimSpace(string(raw))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(gitDir, common)
			}
			if url := readOrigin(filepath.Join(common, "config")); url != "" {
				return url
			}
		}
	}
	return readOrigin(filepath.Join(gitDir, "config"))
}

func readOrigin(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(&limited{f: f, left: maxConfig})
	inOrigin := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			inOrigin = isOriginSection(line)
			continue
		}
		if !inOrigin {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "url") {
			return strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return ""
}

// isOriginSection matches `[remote "origin"]`; section names are case-insensitive, subsection names are not.
func isOriginSection(line string) bool {
	end := strings.IndexByte(line, ']')
	if end < 0 {
		return false
	}
	name, sub, ok := strings.Cut(strings.TrimSpace(line[1:end]), " ")
	return ok && strings.EqualFold(name, "remote") && strings.TrimSpace(sub) == `"origin"`
}

// lastSegment is the last part of a path or URL, whatever its separators: `/`, `\` or the `:` of `host:owner/repo`.
func lastSegment(s string) string {
	s = strings.TrimRight(s, `/\`)
	if i := strings.LastIndexAny(s, `/\:`); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// folderName is a path's last part, by `/` or `\`.
func folderName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return strings.TrimSpace(p)
}

func cleanOrEmpty(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func samePath(a, b string) bool {
	if a == b {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

type limited struct {
	f    *os.File
	left int
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, os.ErrClosed
	}
	if len(p) > l.left {
		p = p[:l.left]
	}
	n, err := l.f.Read(p)
	l.left -= n
	return n, err
}
