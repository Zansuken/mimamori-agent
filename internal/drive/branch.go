package drive

import (
	"strings"
	"unicode"
)

// ValidBranch is a branch name from another person's machine (MIM-109, decision 0098): what
// `git check-ref-format --branch` accepts, so that it is never read as an option, a refspec or a revision. The same
// rules as packages/protocol GitBranch.
func ValidBranch(name string) bool {
	if name == "" || Length(name) > MaxBranch || name == "@" || name == "HEAD" || strings.HasPrefix(name, "-") ||
		strings.HasSuffix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "@{") {
		return false
	}
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune(` ~^:?*[\`, r) }) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
