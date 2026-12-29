//go:build mimasandbox

package sandbox

import "testing"

func TestSandboxBuildLogsWhereItIsTold(t *testing.T) {
	t.Setenv(LogEnv, "/tmp/elsewhere.log")
	if !On || LogPath() != "/tmp/elsewhere.log" {
		t.Fatalf("on %v, log %q", On, LogPath())
	}
}
