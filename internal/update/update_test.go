package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// release is a fake releases page: <base>/latest redirects to the tag, and <base>/download/<tag>/ serves its files.
type release struct {
	tag     string
	files   map[string][]byte
	fetched []string
}

func (r *release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.fetched = append(r.fetched, req.Method+" "+req.URL.Path)
	if req.URL.Path == "/releases/latest" {
		http.Redirect(w, req, "/releases/tag/"+r.tag, http.StatusFound)
		return
	}
	name, ok := strings.CutPrefix(req.URL.Path, "/releases/download/"+r.tag+"/")
	body, found := r.files[name]
	if !ok || !found {
		http.NotFound(w, req)
		return
	}
	_, _ = w.Write(body)
}

func tarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(content)
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func zipOf(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(content)
	_ = zw.Close()
	return buf.Bytes()
}

// signedRelease publishes archive as name in tag, with checksums.txt signed by priv.
func signedRelease(tag, name string, archive []byte, priv ed25519.PrivateKey) *release {
	sum := sha256.Sum256(archive)
	sums := []byte(fmt.Sprintf("%s  %s\n%s  mima_other_arch.tar.gz\n", hex.EncodeToString(sum[:]), name, strings.Repeat("0", 64)))
	return &release{tag: tag, files: map[string][]byte{
		name:                archive,
		"checksums.txt":     sums,
		"checksums.txt.sig": ed25519.Sign(priv, sums),
	}}
}

// fakeBinary is a "binary" whose `version` prints its own content: the tests' RunVersion reads the file.
func readVersion(_ context.Context, path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(string(raw), "broken") {
		return "", errors.New("exit status 1")
	}
	return string(raw) + "\n", nil
}

type fixture struct {
	opts Options
	rel  *release
	exe  string
}

func setup(t *testing.T, goos string, newContent string, mutate func(*release)) fixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	name := ArchiveName(goos, "arm64")
	var archive []byte
	if goos == "windows" {
		archive = zipOf(t, "mima.exe", []byte(newContent))
	} else {
		archive = tarGz(t, "mima", []byte(newContent))
	}
	rel := signedRelease("v0.2.0", name, archive, priv)
	if mutate != nil {
		mutate(rel)
	}
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	exeName := "mima"
	if goos == "windows" {
		exeName = "mima.exe"
	}
	exe := filepath.Join(t.TempDir(), exeName)
	if err := os.WriteFile(exe, []byte("mima 0.1.6"), 0o755); err != nil {
		t.Fatal(err)
	}
	return fixture{
		rel: rel,
		exe: exe,
		opts: Options{
			Current: "0.1.6", Exe: exe, OS: goos, Arch: "arm64",
			Releases: srv.URL + "/releases", PublicKey: base64.StdEncoding.EncodeToString(pub),
			Client: srv.Client(), RunVersion: readVersion,
		},
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return "<missing>"
	}
	return string(raw)
}

func TestRunSwapsInTheLatestReleaseAndKeepsTheOldOne(t *testing.T) {
	for _, goos := range []string{"darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			f := setup(t, goos, "mima 0.2.0", nil)
			res, err := Run(context.Background(), f.opts)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Updated || res.From != "0.1.6" || res.To != "0.2.0" {
				t.Fatalf("result = %+v", res)
			}
			if got := content(t, f.exe); got != "mima 0.2.0" {
				t.Fatalf("exe = %q", got)
			}
			if got := content(t, f.exe+".bak"); got != "mima 0.1.6" {
				t.Fatalf("backup = %q", got)
			}
			entries, _ := os.ReadDir(filepath.Dir(f.exe))
			if len(entries) != 2 {
				t.Fatalf("left behind: %v", entries)
			}
		})
	}
}

func TestRunDoesNothingWhenUpToDate(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Current = "0.2.0"
	res, err := Run(context.Background(), f.opts)
	if err != nil || res.Updated {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if len(f.rel.fetched) != 1 {
		t.Fatalf("fetched %v, want only the latest tag", f.rel.fetched)
	}
}

func TestRunRefusesADevelopmentBuild(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Current = "dev"
	if _, err := Run(context.Background(), f.opts); !errors.Is(err, ErrNotRelease) {
		t.Fatalf("err = %v", err)
	}
	if len(f.rel.fetched) != 0 {
		t.Fatalf("fetched %v", f.rel.fetched)
	}
}

func TestRunRefusesAnArchiveThatDoesNotMatchItsChecksum(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", func(r *release) {
		r.files["mima_linux_arm64.tar.gz"] = append(r.files["mima_linux_arm64.tar.gz"], 0)
	})
	if _, err := Run(context.Background(), f.opts); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v", err)
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
}

func TestRunRefusesChecksumsNotSignedByMimamori(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", func(r *release) {
		_, other, _ := ed25519.GenerateKey(nil)
		r.files["checksums.txt.sig"] = ed25519.Sign(other, r.files["checksums.txt"])
	})
	if _, err := Run(context.Background(), f.opts); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("err = %v", err)
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
}

func TestRunRefusesWithoutAReleaseKey(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.PublicKey = "__MIMA_RELEASE_PUBLIC_KEY__"
	if _, err := Run(context.Background(), f.opts); err == nil {
		t.Fatal("updated without a key")
	}
}

func TestRunKeepsTheOldBinaryWhenTheNewOneDoesNotStart(t *testing.T) {
	f := setup(t, "linux", "broken", nil)
	if _, err := Run(context.Background(), f.opts); err == nil {
		t.Fatal("no error")
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(f.exe))
	if len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestSwapPutsTheOldBinaryBackWhenTheSwappedOneFails(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "mima")
	_ = os.WriteFile(exe, []byte("mima 0.1.6"), 0o755)
	calls := 0
	run := func(ctx context.Context, path string) (string, error) {
		calls++
		if calls == 2 {
			return "", errors.New("killed")
		}
		return readVersion(ctx, path)
	}
	if err := Swap(context.Background(), exe, []byte("mima 0.2.0"), "mima 0.2.0", run); err == nil {
		t.Fatal("no error")
	}
	if got := content(t, exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
}

func TestDue(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		checkedAt time.Time
		failed    bool
		current   string
		min       string
		latest    string
		want      bool
	}{
		{"never checked", time.Time{}, false, "0.1.6", "", "", true},
		{"checked an hour ago", now.Add(-time.Hour), false, "0.1.6", "", "", false},
		{"checked a day ago", now.Add(-CheckEvery), false, "0.1.6", "", "", true},
		{"below the minimum", now.Add(-time.Minute), false, "0.1.6", "0.1.7", "", true},
		{"below the minimum, just failed", now.Add(-time.Minute), true, "0.1.6", "0.1.7", "", false},
		{"below the minimum, failed a while ago", now.Add(-RetryForced), true, "0.1.6", "0.1.7", "", true},
		{"at the minimum", now.Add(-time.Minute), false, "0.1.7", "0.1.7", "", false},
		// MIM-68: below the latest release the server announced, due at once, then no more than every RetryForced.
		{"below the latest", now.Add(-time.Hour), false, "0.1.6", "0.1.6", "0.1.8", true},
		{"below the latest, checked just now", now.Add(-time.Minute), false, "0.1.6", "", "0.1.8", false},
		{"below the latest, failed a while ago", now.Add(-RetryForced), true, "0.1.6", "", "0.1.8", true},
		{"at the latest", now.Add(-time.Hour), false, "0.1.8", "", "0.1.8", false},
		{"development build below the latest", now.Add(-time.Hour), false, "dev", "", "0.1.8", false},
	}
	for _, c := range cases {
		if got := Due(now, c.checkedAt, c.failed, c.current, c.min, c.latest, CheckEvery); got != c.want {
			t.Errorf("%s: Due = %v, want %v", c.name, got, c.want)
		}
	}
	// A Claude cloud session checks hourly (MIM-59): its environment's snapshot keeps the mima it was built with.
	if !Due(now, now.Add(-CloudCheckEvery), false, "0.1.6", "", "", CloudCheckEvery) ||
		Due(now, now.Add(-CloudCheckEvery/2), false, "0.1.6", "", "", CloudCheckEvery) {
		t.Error("cloud cadence")
	}
}

func TestRunGetsTheReleaseFromMimamoriWhenGitHubRefuses(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(refused.Close)
	f.opts.Mirror = f.opts.Releases
	f.opts.Releases = refused.URL + "/releases"
	res, err := Run(context.Background(), f.opts)
	if err != nil || !res.Updated || res.To != "0.2.0" {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if got := content(t, f.exe); got != "mima 0.2.0" {
		t.Fatalf("exe = %q", got)
	}
}

func TestRunStillChecksTheSignatureOfAMirroredRelease(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	other, _, _ := ed25519.GenerateKey(nil)
	f.opts.PublicKey = base64.StdEncoding.EncodeToString(other)
	f.opts.Mirror = f.opts.Releases
	f.opts.Releases = "http://127.0.0.1:1/releases"
	if _, err := Run(context.Background(), f.opts); err == nil {
		t.Fatal("a release signed by another key was installed")
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]bool{"0.1.6": true, "v1.2.3": true, "1.2.3-rc1": true, "dev": false, "1.2": false, "": false} {
		if _, ok := ParseVersion(in); ok != want {
			t.Errorf("ParseVersion(%q) ok = %v", in, ok)
		}
	}
	if !Older("0.1.9", "0.1.10") || Older("0.2.0", "0.1.10") || Older("dev", "0.1.0") {
		t.Error("Older")
	}
}
