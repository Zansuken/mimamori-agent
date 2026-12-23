package drive

import (
	"os/exec"
	"strings"
	"testing"
)

// Decision 0098: a branch name from another person's machine is held to what git itself accepts.
func TestValidBranch(t *testing.T) {
	good := []string{"main", "mimamori/1c2d3e4f", "feature/login-v2", "a.b", "été/ça", "x@y", "a-", "1.2.x", "release/2026_12"}
	bad := []string{"", "-f", "--upload-pack=touch", "@", "HEAD", "a..b", "a@{1}", "a b", "a\tb", "a~1", "a^", "a:b",
		"a?", "a*", "a[", `a\b`, "/a", "a/", "a//b", "a.", ".a", "a/.b", "a.lock", "a.lock/b", "fix/[masked]",
		"a\x7f", "a\x00b", strings.Repeat("a", MaxBranch+1)}
	for _, name := range good {
		if !ValidBranch(name) {
			t.Errorf("refused %q", name)
		}
	}
	for _, name := range bad {
		if ValidBranch(name) {
			t.Errorf("accepted %q", name)
		}
	}
	// Never looser than git's own check.
	if _, err := exec.LookPath("git"); err != nil {
		return
	}
	for _, name := range good {
		if err := exec.Command("git", "check-ref-format", "--branch", name).Run(); err != nil {
			t.Errorf("git refuses %q: %v", name, err)
		}
	}
}
