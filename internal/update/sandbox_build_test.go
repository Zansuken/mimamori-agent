package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The sandbox's throwaway update key (MIM-233, decision 0128) is taken only by a build made with the mimasandbox tag. Both
// builds below get the same link-time value; only the tagged one has a variable for it.

const sandboxKeyVar = "github.com/Zansuken/mimamori-agent/internal/sandbox.updateKey"

// buildMima builds cmd/mima as version 0.0.1 with the throwaway key set at link time, and the tags given.
func buildMima(t *testing.T, publicKey string, tags ...string) string {
	t.Helper()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go to build mima with")
	}
	out := filepath.Join(t.TempDir(), "mima")
	args := []string{"build", "-o", out, "-ldflags", "-X main.version=0.0.1 -X " + sandboxKeyVar + "=" + publicKey}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	cmd := exec.Command(gobin, append(args, "../../cmd/mima")...)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, raw)
	}
	return out
}

// tryUpdate runs `mima update` from exe against rel, in a home of its own, and returns what the file at exe is after.
func tryUpdate(t *testing.T, exe string, rel *release) (int, string) {
	t.Helper()
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cmd := exec.Command(exe, "update")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "MIMA_RELEASES=" + srv.URL + "/releases", "MIMA_API=" + srv.URL}
	_ = cmd.Run()
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(raw)
}

func TestOnlyASandboxBuildTakesTheThrowawayUpdateKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the new release is a shell script")
	}
	if testing.Short() {
		t.Skip("builds mima twice")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)
	next := "#!/bin/sh\necho mima 0.0.2\n"
	publish := func() *release {
		name := ArchiveName(runtime.GOOS, runtime.GOARCH)
		return signedRelease("v0.0.2", name, tarGz(t, "mima", []byte(next)), priv)
	}

	t.Run("a release build ignores it", func(t *testing.T) {
		rel := publish()
		code, after := tryUpdate(t, buildMima(t, key), rel)
		if code == 0 || after == next {
			t.Fatalf("the release build took a release signed with the throwaway key (exit %d)", code)
		}
		// Refused at the signature: the archive itself was never fetched.
		if slices.ContainsFunc(rel.fetched, func(f string) bool { return strings.HasSuffix(f, ".tar.gz") }) {
			t.Fatalf("the archive was downloaded: %v", rel.fetched)
		}
	})

	t.Run("a sandbox build installs it", func(t *testing.T) {
		code, after := tryUpdate(t, buildMima(t, key, "mimasandbox"), publish())
		if code != 0 || after != next {
			t.Fatalf("the sandbox build did not update (exit %d)", code)
		}
	})

	t.Run("a sandbox build given no key refuses every release", func(t *testing.T) {
		code, after := tryUpdate(t, buildMima(t, "", "mimasandbox"), publish())
		if code == 0 || after == next {
			t.Fatalf("a sandbox build with no key updated (exit %d)", code)
		}
	})

	t.Run("a sandbox build refuses a release the throwaway key did not sign", func(t *testing.T) {
		_, other, _ := ed25519.GenerateKey(rand.Reader)
		rel := signedRelease("v0.0.2", ArchiveName(runtime.GOOS, runtime.GOARCH), tarGz(t, "mima", []byte(next)), other)
		code, after := tryUpdate(t, buildMima(t, key, "mimasandbox"), rel)
		if code == 0 || after == next {
			t.Fatalf("the sandbox build took a release signed by another key (exit %d)", code)
		}
	})
}

func TestAReleaseBuildTrustsMimamorisKeyOnly(t *testing.T) {
	if got := TrustedKey(); got != PublicKey {
		t.Fatalf("a build without the mimasandbox tag trusts %q", got)
	}
}
