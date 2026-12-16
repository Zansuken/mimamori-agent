package repo

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// GitDir is dir's Git folder when dir holds a repository: dir/.git, or the folder a `.git` file names (`gitdir:`, a
// worktree or a submodule). It reads the file system only.
func GitDir(dir string) (string, bool) {
	return findGitDir(dir)
}

// Remotes lists the repository's remotes, by name, with their first URL as the config writes it, following a
// worktree's `commondir`. It reads the config as text: no git process.
func Remotes(gitDir string) map[string]string {
	if common := commonDir(gitDir); common != "" {
		if remotes := readRemotes(filepath.Join(common, "config")); len(remotes) > 0 {
			return remotes
		}
	}
	return readRemotes(filepath.Join(gitDir, "config"))
}

// commonDir is the main repository's Git folder a worktree's `commondir` names, "" when it has none.
func commonDir(gitDir string) string {
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	common := strings.TrimSpace(string(raw))
	if common != "" && !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return common
}

// readRemotes reads every `[remote "<name>"]` section's first `url` from a git config file.
func readRemotes(path string) map[string]string {
	remotes := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return remotes
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(&limited{f: f, left: maxConfig})
	current := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			current = remoteSection(line)
			continue
		}
		if current == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if _, seen := remotes[current]; ok && !seen && strings.EqualFold(strings.TrimSpace(key), "url") {
			remotes[current] = strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return remotes
}

// remoteSection is the remote a `[remote "<name>"]` header opens, "" for any other section. Section names are
// case-insensitive, subsection names are not.
func remoteSection(line string) string {
	end := strings.IndexByte(line, ']')
	if end < 0 {
		return ""
	}
	name, sub, ok := strings.Cut(strings.TrimSpace(line[1:end]), " ")
	sub = strings.TrimSpace(sub)
	if !ok || !strings.EqualFold(name, "remote") || len(sub) < 3 || sub[0] != '"' || sub[len(sub)-1] != '"' {
		return ""
	}
	return sub[1 : len(sub)-1]
}
