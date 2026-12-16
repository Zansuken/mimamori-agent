package hook

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// CLAUDE.md rule 2 (MIM-73, MIM-79): the hook, and the flush it starts, never reach the daemon, its driven threads or its
// WebSocket. They stay the same whether `mima serve` runs or not.
func TestTheHookDoesNotDependOnTheDaemon(t *testing.T) {
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	out, err := exec.Command(gobin, "list", "-deps", ".", "../flush").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		if strings.HasSuffix(dep, "/internal/serve") || strings.HasSuffix(dep, "/internal/drive") || strings.Contains(dep, "websocket") {
			t.Errorf("the hook depends on %s", dep)
		}
	}
}
