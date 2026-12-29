//go:build mimasandbox

package update

import (
	"context"
	"strings"
	"testing"
)

// A sandbox build given no key at link time (`up` and `try` build so) trusts no key at all: never Mimamori's, whose
// releases it must not install over itself (decision 0128).
func TestSandboxBuildWithoutAKeyTrustsNone(t *testing.T) {
	if got := TrustedKey(); got != "" {
		t.Fatalf("a sandbox build with no key trusts %q", got)
	}
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.PublicKey = ""
	if _, err := Run(context.Background(), f.opts); err == nil || !strings.Contains(err.Error(), "no release key") {
		t.Fatalf("a sandbox build with no key answered %v", err)
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("the binary was replaced: %q", got)
	}
}
