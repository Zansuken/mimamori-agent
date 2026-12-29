//go:build !mimasandbox

package sandbox

import "testing"

func TestAReleaseBuildHasNoSandbox(t *testing.T) {
	t.Setenv(LogEnv, "/tmp/elsewhere.log")
	if On || UpdateKey() != "" || LogPath() != "" {
		t.Fatalf("a release build is sandboxed: on %v, key %q, log %q", On, UpdateKey(), LogPath())
	}
}
