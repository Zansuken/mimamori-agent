// Package update is mima's self-update (MIM-51, decision 0051): it finds the latest release of the public repository,
// checks the release's signed checksums, and swaps the binary in place, keeping the previous one as mima.bak and
// putting it back when the new one does not start. `mima flush` runs it at most once a day, and at once when the server
// says this version is below its minimum or below the latest release (MIM-68, decision 0064); `mima update` runs it on
// demand. `mima hook` never does (CLAUDE.md, rule 2).
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
	"github.com/Zansuken/mimamori-agent/internal/sandbox"
)

// DefaultReleases is where mima's releases are published (the public mirror, decision 0029).
const DefaultReleases = "https://github.com/Zansuken/mimamori-agent/releases"

// PublicKey is the Ed25519 key, base64, whose private half signs each release's checksums.txt (decision 0051). A
// release whose checksums.txt.sig does not verify with it is never installed.
const PublicKey = "fnThL9/zc6qttZUeeqW972j7FuxOdTSXgFt3dwjT7z4="

// TrustedKey is the key this build checks releases with: PublicKey in a release build. A sandbox build (MIM-233, decision
// 0128) trusts only the throwaway key it was given at link time, and none when it was given none: it never installs a
// release of Mimamori's over itself.
func TrustedKey() string {
	if sandbox.On {
		return sandbox.UpdateKey()
	}
	return PublicKey
}

const (
	// CheckEvery: flush looks for a new release at most this often.
	CheckEvery = 24 * time.Hour
	// CloudCheckEvery: in a Claude Code cloud session, whose environment snapshot keeps the mima it was built with,
	// flush looks this often instead (MIM-59, decision 0060).
	CloudCheckEvery = time.Hour
	// RetryForced: below the server's minimum, flush tries again this long after a failed attempt.
	RetryForced = 10 * time.Minute
	// maxArchive bounds a download, in bytes.
	maxArchive = 64 << 20
)

// Options are what an update runs with.
type Options struct {
	// Current is the running version.
	Current string
	// Exe is the path of the binary to replace.
	Exe string
	// OS and Arch name the archive to download, as GoReleaser does (darwin, linux, windows; amd64, arm64).
	OS, Arch string
	// Releases is the releases page; DefaultReleases when empty. Tests point it at a local server.
	Releases string
	// Mirror is Mimamori's copy of the releases page (`<api>/api/releases`, MIM-59, decision 0060), used when Releases
	// cannot be reached, as in a Claude project thread whose network lets GitHub reach only its own repositories. What
	// it serves must carry the same signature.
	Mirror string
	// PublicKey verifies checksums.txt.sig, base64; TrustedKey() when empty.
	PublicKey string
	Client    *http.Client
	// Home is the machine's home folder, where the update lock is kept (MIM-219, decision 0124): flush, `mima serve` and
	// `mima update` never swap the file at the same time. Empty: no lock, as in a test of the download alone.
	Home string
	// RunVersion runs `<path> version` and returns what it printed; exec when nil.
	RunVersion func(ctx context.Context, path string) (string, error)
}

// Result is what an update did.
type Result struct {
	From, To string
	// Updated is false when Current was already the latest release.
	Updated bool
}

// ErrBackupInUse: the previous version's backup can't be removed, as when a daemon still runs from it (Windows). It is
// found before anything is downloaded; the daemon starts again between turns (decision 0074) and frees it.
var ErrBackupInUse = errors.New("the previous mima, kept as a backup, is still in use: update after it stops")

// ErrNotRelease: a development build (`mima dev`) never updates itself.
var ErrNotRelease = errors.New("not a release build")

// Due tells flush whether to look for a release now. A version below min is due at once, but no more than every
// RetryForced after a failure. A version below latest, the release the server announced (MIM-68, decision 0064), is due
// once RetryForced has passed since the last check, failed or not: GitHub's own redirect can lag the announcement, and
// an attempt that found nothing newer must not repeat on every flush. Otherwise once every has passed.
func Due(now, checkedAt time.Time, failed bool, current, min, latest string, every time.Duration) bool {
	if Older(current, min) {
		return !failed || now.Sub(checkedAt) >= RetryForced
	}
	if Older(current, latest) {
		return now.Sub(checkedAt) >= RetryForced
	}
	return now.Sub(checkedAt) >= every
}

// Run updates the binary at opts.Exe to the latest release, if it is newer than opts.Current.
func Run(ctx context.Context, opts Options) (Result, error) {
	current, ok := ParseVersion(opts.Current)
	if !ok {
		return Result{From: opts.Current}, ErrNotRelease
	}
	if opts.Home != "" {
		lock, err := TryLock(opts.Home, time.Now())
		if err != nil {
			return Result{From: current.String()}, err
		}
		defer lock.Release()
	}
	run := opts.RunVersion
	if run == nil {
		run = runVersion
	}
	base := strings.TrimRight(orDefault(opts.Releases, DefaultReleases), "/")
	latest, err := latestVersion(ctx, opts.Client, base)
	if err != nil && opts.Mirror != "" {
		base = strings.TrimRight(opts.Mirror, "/")
		latest, err = latestVersion(ctx, opts.Client, base)
	}
	if err != nil {
		return Result{From: current.String()}, err
	}
	res := Result{From: current.String(), To: latest.String()}
	if !current.Less(latest) {
		return res, nil
	}
	// Another process may have swapped the file since this one started: what is on disk is looked at, not what runs.
	if opts.Home != "" {
		if got, err := run(ctx, opts.Exe); err == nil {
			if onDisk, ok := ParseVersion(strings.TrimPrefix(strings.TrimSpace(got), "mima ")); ok && !onDisk.Less(latest) {
				return res, nil
			}
		}
	}
	// The swap removes the last backup first. On Windows that fails while a daemon still runs from it (decision 0074): found
	// now, not after a download of the whole archive.
	if err := os.Remove(opts.Exe + ".bak"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, ErrBackupInUse
	}
	tag := "v" + latest.String()
	sums, err := get(ctx, opts.Client, base+"/download/"+tag+"/checksums.txt", 1<<20)
	if err != nil {
		return res, err
	}
	sig, err := get(ctx, opts.Client, base+"/download/"+tag+"/checksums.txt.sig", 1<<10)
	if err != nil {
		return res, err
	}
	if err := verify(orDefault(opts.PublicKey, TrustedKey()), sums, sig); err != nil {
		return res, err
	}
	name := ArchiveName(opts.OS, opts.Arch)
	want, err := checksumOf(sums, name)
	if err != nil {
		return res, err
	}
	archive, err := get(ctx, opts.Client, base+"/download/"+tag+"/"+name, maxArchive)
	if err != nil {
		return res, err
	}
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != want {
		return res, fmt.Errorf("%s does not match its checksum", name)
	}
	bin, err := extract(archive, opts.OS)
	if err != nil {
		return res, err
	}
	if err := Swap(ctx, opts.Exe, bin, "mima "+latest.String(), run); err != nil {
		return res, err
	}
	res.Updated = true
	return res, nil
}

// ArchiveName is the release's archive for a system, as .goreleaser.yaml names it.
func ArchiveName(goos, goarch string) string {
	if goos == "windows" {
		return "mima_" + goos + "_" + goarch + ".zip"
	}
	return "mima_" + goos + "_" + goarch + ".tar.gz"
}

// Swap puts bin in place of exe. The new binary is written beside it and must print want to `version` before the
// swap; the old one is kept as exe's name + ".bak" and put back if the swapped binary no longer prints want. The swap
// is a rename, so the new binary is a new file: macOS kills a binary rewritten in place, and Windows lets a running
// .exe be renamed, not overwritten.
func Swap(ctx context.Context, exe string, bin []byte, want string, run func(context.Context, string) (string, error)) error {
	dir := filepath.Dir(exe)
	ext := filepath.Ext(exe)
	fresh := filepath.Join(dir, strings.TrimSuffix(filepath.Base(exe), ext)+"-new"+ext)
	backup := exe + ".bak"
	_ = os.Remove(fresh)
	if err := os.WriteFile(fresh, bin, 0o755); err != nil {
		return err
	}
	if got, err := run(ctx, fresh); err != nil || strings.TrimSpace(got) != want {
		_ = os.Remove(fresh)
		return fmt.Errorf("the new binary does not start (%q, %v)", strings.TrimSpace(got), pathless.Bare(err))
	}
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(fresh)
		return err
	}
	if err := os.Rename(exe, backup); err != nil {
		_ = os.Remove(fresh)
		return err
	}
	if err := os.Rename(fresh, exe); err != nil {
		_ = os.Rename(backup, exe)
		return err
	}
	if got, err := run(ctx, exe); err != nil || strings.TrimSpace(got) != want {
		_ = os.Remove(exe)
		_ = os.Rename(backup, exe)
		return fmt.Errorf("the new binary failed after the swap, the previous one is back (%v)", pathless.Bare(err))
	}
	return nil
}

// latestVersion reads the latest release's tag from the redirect of <releases>/latest, which needs no API token and
// counts against no API rate limit.
func latestVersion(ctx context.Context, client *http.Client, base string) (Version, error) {
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, base+"/latest", nil)
	if err != nil {
		return Version{}, err
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		return Version{}, err
	}
	_ = res.Body.Close()
	location := res.Header.Get("Location")
	if res.StatusCode < 300 || res.StatusCode >= 400 || location == "" {
		return Version{}, fmt.Errorf("no latest release (%d)", res.StatusCode)
	}
	v, ok := ParseVersion(path.Base(location))
	if !ok {
		return Version{}, fmt.Errorf("the latest release is not a version: %s", path.Base(location))
	}
	return v, nil
}

func get(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %d", path.Base(url), res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s is too large", path.Base(url))
	}
	return body, nil
}

// verify checks the raw Ed25519 signature of checksums.txt (`openssl pkeyutl -sign -rawin`).
func verify(publicKey string, sums, sig []byte) error {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("no release key in this build")
	}
	if !ed25519.Verify(ed25519.PublicKey(key), sums, sig) {
		return errors.New("checksums.txt is not signed by Mimamori")
	}
	return nil
}

// checksumOf reads a file's SHA-256 from checksums.txt ("<hex>  <name>" lines).
func checksumOf(sums []byte, name string) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(sums))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && fields[1] == name && len(fields[0]) == sha256.Size*2 {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("%s is not in checksums.txt", name)
}

// extract takes the mima binary out of a release archive.
func extract(archive []byte, goos string) ([]byte, error) {
	if goos == "windows" {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if f.Name == "mima.exe" {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer func() { _ = rc.Close() }()
				return io.ReadAll(io.LimitReader(rc, maxArchive))
			}
		}
		return nil, errors.New("no mima.exe in the archive")
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("no mima in the archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Name == "mima" && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, maxArchive))
		}
	}
}

func runVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	return string(out), err
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
