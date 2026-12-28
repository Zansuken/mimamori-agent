package ship

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

// The test binary stands for `gh` when MIMA_FAKE_GH names a folder.
func TestMain(m *testing.M) {
	if dir := os.Getenv("MIMA_FAKE_GH"); dir != "" {
		os.Exit(fakegh.Play(dir))
	}
	settleEvery = 0
	os.Exit(m.Run())
}

type place struct {
	t                 *testing.T
	dir, remote, fake string
	gh                Gh
}

// newPlace is a repository on `mimamori/1`, made from `dev`, whose origin is a bare repository.
func newPlace(t *testing.T) place {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	// The machine's own settings are not the tests'.
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := place{t: t, dir: t.TempDir(), remote: t.TempDir(), fake: t.TempDir(), gh: Gh{Path: self}}
	p.git(p.remote, "init", "-q", "--bare", "-b", "dev")
	p.git(p.dir, "init", "-q", "-b", "dev")
	p.git(p.dir, "config", "user.name", "t")
	p.git(p.dir, "config", "user.email", "t@t")
	p.git(p.dir, "config", "core.autocrlf", "false")
	p.git(p.dir, "remote", "add", "origin", p.remote)
	p.write("a.txt", "one\n")
	p.git(p.dir, "add", "-A")
	p.git(p.dir, "commit", "-q", "-m", "init")
	p.git(p.dir, "push", "-q", "origin", "dev")
	p.git(p.dir, "switch", "-q", "-c", "mimamori/1")
	t.Setenv("MIMA_FAKE_GH", p.fake)
	return p
}

func (p place) git(dir string, args ...string) string {
	p.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p place) write(name, text string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(text), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

func (p place) hook(name, script string) {
	p.t.Helper()
	path := filepath.Join(p.dir, ".git", "hooks", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

func ok(t *testing.T, failure *Failure) {
	t.Helper()
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
}

func is(t *testing.T, failure *Failure, code, said string) {
	t.Helper()
	if failure == nil || failure.Code != code || !strings.Contains(failure.Detail, said) {
		t.Errorf("failure %+v, want %s saying %q", failure, code, said)
	}
}

func TestCommitPushAndOpen(t *testing.T) {
	p, ctx := newPlace(t), context.Background()
	p.write("a.txt", "two\n")
	p.write("new.txt", "x\n")
	hash, failure := Commit(ctx, p.dir, "", "Fix it\n\n# Not a comment\n")
	ok(t, failure)
	if got := p.git(p.dir, "log", "-1", "--format=%B"); got != "Fix it\n\n# Not a comment" {
		t.Errorf("message %q", got)
	}
	if p.git(p.dir, "status", "--porcelain") != "" || hash != p.git(p.dir, "rev-parse", "--short", "HEAD") {
		t.Errorf("left behind, or not the commit: %s", hash)
	}
	pushed, failure := Push(ctx, p.dir, "origin", "mimamori/1")
	ok(t, failure)
	if got := p.git(p.remote, "rev-parse", "--short", "mimamori/1"); pushed != hash || got != hash {
		t.Errorf("pushed %s, the remote has %s, want %s", pushed, got, hash)
	}
	pull, failure := p.gh.Open(ctx, p.dir, "mimamori/1", "--Fix it", "Why\n", "dev")
	ok(t, failure)
	if pull.Number != 1 || pull.Title != "--Fix it" || pull.State != "open" || pull.Into != "dev" || pull.Checks != "none" || pull.URL == "" {
		t.Errorf("pull %+v", pull)
	}
	if got := fakegh.Read(p.fake).Body; got != "Why\n" {
		t.Errorf("body %q", got)
	}

	// Again: nothing to commit, nothing to push, and the same pull request.
	again, failure := Commit(ctx, p.dir, "", "Fix it")
	ok(t, failure)
	_, failure = Push(ctx, p.dir, "origin", "mimamori/1")
	ok(t, failure)
	pull, failure = p.gh.Open(ctx, p.dir, "mimamori/1", "Other", "", "dev")
	ok(t, failure)
	if again != hash || pull.Number != 1 || pull.Title != "--Fix it" {
		t.Errorf("again %s %+v", again, pull)
	}
}

func TestCommitFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("no identity", func(t *testing.T) {
		p := newPlace(t)
		p.git(p.dir, "config", "--unset", "user.name")
		p.git(p.dir, "config", "--unset", "user.email")
		p.git(p.dir, "config", "user.useConfigOnly", "true")
		p.write("a.txt", "two\n")
		_, failure := Commit(ctx, p.dir, "", "Fix it")
		is(t, failure, Identity, "")
	})
	t.Run("a hook refuses", func(t *testing.T) {
		p := newPlace(t)
		p.hook("pre-commit", "echo 'lint: 2 errors' >&2\nexit 1\n")
		p.write("a.txt", "two\n")
		_, failure := Commit(ctx, p.dir, "", "Fix it")
		is(t, failure, CommitRefused, "lint: 2 errors")
	})
	t.Run("conflicts left", func(t *testing.T) {
		p := newPlace(t)
		p.write("a.txt", "mine\n")
		p.git(p.dir, "commit", "-q", "-am", "mine")
		p.git(p.dir, "switch", "-q", "dev")
		p.write("a.txt", "theirs\n")
		p.git(p.dir, "commit", "-q", "-am", "theirs")
		p.git(p.dir, "switch", "-q", "mimamori/1")
		_ = exec.Command("git", "-C", p.dir, "merge", "dev").Run()
		_, failure := Commit(ctx, p.dir, "", "Merge")
		is(t, failure, CommitRefused, "a.txt")
		// Resolved to what was there: no line changes, and the merge still has to be committed.
		p.write("a.txt", "mine\n")
		p.git(p.dir, "add", "a.txt")
		_, failure = Commit(ctx, p.dir, "", "Merge dev")
		ok(t, failure)
		if got := p.git(p.dir, "log", "-1", "--format=%s"); got != "Merge dev" {
			t.Errorf("the merge is not committed: %s", got)
		}
	})
}

func TestPushFailures(t *testing.T) {
	p, ctx := newPlace(t), context.Background()
	p.write("a.txt", "two\n")
	_, failure := Commit(ctx, p.dir, "", "Fix it")
	ok(t, failure)

	p.hook("pre-push", "echo 'tests failed' >&2\nexit 1\n")
	_, failure = Push(ctx, p.dir, "origin", "mimamori/1")
	is(t, failure, Failed, "tests failed")
	_ = os.Remove(filepath.Join(p.dir, ".git", "hooks", "pre-push"))

	// Someone else's commit on the branch.
	other := t.TempDir()
	p.git(other, "clone", "-q", p.remote, ".")
	p.git(other, "switch", "-q", "-c", "mimamori/1")
	p.git(other, "-c", "user.name=o", "-c", "user.email=o@o", "commit", "-q", "--allow-empty", "-m", "theirs")
	p.git(other, "push", "-q", "origin", "mimamori/1")
	_, failure = Push(ctx, p.dir, "origin", "mimamori/1")
	is(t, failure, PushRejected, "rejected")
}

func TestWhatPushSays(t *testing.T) {
	for said, auth := range map[string]bool{
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled":                true,
		"git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.":     true,
		"remote: Repository not found.\nfatal: repository 'https://github.com/acme/api.git/' not found":     true,
		"fatal: unable to access 'https://github.com/acme/api.git/': The requested URL returned error: 403": true,
		"fatal: unable to access 'https://github.com/acme/api.git/': Could not resolve host: github.com":    false,
		" ! [remote rejected] mimamori/1 -> mimamori/1 (pre-receive hook declined)":                         false,
	} {
		if authWords.MatchString(said) != auth || behind.MatchString(said) {
			t.Errorf("%q: auth %v, behind %v", said, !auth, behind.MatchString(said))
		}
	}
}

func TestGhFailures(t *testing.T) {
	p, ctx := newPlace(t), context.Background()
	for mode, want := range map[string]string{"signed-out": GhSignedOut, "base-missing": BaseMissing, "refused": Failed} {
		fakegh.Write(p.fake, fakegh.State{Mode: mode})
		_, failure := p.gh.Open(ctx, p.dir, "mimamori/1", "Fix it", "", "dev")
		is(t, failure, want, "")
	}
}

func TestView(t *testing.T) {
	p, ctx := newPlace(t), context.Background()
	if pull, failure := p.gh.View(ctx, p.dir, "mimamori/1"); pull != nil || failure != nil {
		t.Errorf("none: %+v %+v", pull, failure)
	}
	const run, passed, red = `{"status":"IN_PROGRESS"}`, `{"status":"COMPLETED","conclusion":"SUCCESS"}`, `{"status":"COMPLETED","conclusion":"FAILURE"}`
	for checks, want := range map[string]string{
		``:                 "none",
		run + "," + passed: "running",
		passed + `,{"state":"SUCCESS"},{"status":"COMPLETED","conclusion":"SKIPPED"}`: "passed",
		run + "," + red:       "failed",
		`{"state":"PENDING"}`: "running",
		`{"state":"ERROR"}`:   "failed",
	} {
		fakegh.Write(p.fake, fakegh.State{Number: 7, Title: "T", State: "OPEN", Base: "dev", Mergeable: "CONFLICTING", Checks: "[" + checks + "]"})
		pull, failure := p.gh.View(ctx, p.dir, "mimamori/1")
		ok(t, failure)
		if pull.Checks != want || !pull.Conflict || pull.Number != 7 {
			t.Errorf("%s: %+v", want, pull)
		}
	}
	// A merged one is not the branch's next.
	fakegh.Write(p.fake, fakegh.State{Number: 7, Title: "T", State: "MERGED", Base: "dev"})
	pull, failure := p.gh.Open(ctx, p.dir, "mimamori/1", "Next", "", "dev")
	ok(t, failure)
	if pull.Number != 8 || pull.State != "open" {
		t.Errorf("after a merge: %+v", pull)
	}
}

// Fetched from one repository and pushed to another, through one remote.
func TestThePullRequestFollowsThePushURL(t *testing.T) {
	for name, c := range map[string]struct{ push, parent, repo, label string }{
		"its fork":           {"git@github.com:me/api.git", "acme/api", "github.com/acme/api", "me:mimamori/1"},
		"another repository": {"https://github.com/acme/other.git", "", "github.com/acme/other", "mimamori/1"},
	} {
		t.Run(name, func(t *testing.T) {
			p, ctx := newPlace(t), context.Background()
			p.git(p.dir, "remote", "set-url", "origin", "https://github.com/acme/api.git")
			p.git(p.dir, "remote", "set-url", "--push", "origin", c.push)
			fakegh.Write(p.fake, fakegh.State{Parent: c.parent})
			gh, failure := p.gh.At(ctx, p.dir, "origin")
			ok(t, failure)
			_, failure = gh.Open(ctx, p.dir, "mimamori/1", "Fix it", "", "dev")
			ok(t, failure)
			if got := fakegh.Read(p.fake); got.Repo != c.repo || got.Label != c.label {
				t.Errorf("opened in %q for %q", got.Repo, got.Label)
			}
		})
	}
	p, ctx := newPlace(t), context.Background()
	p.git(p.dir, "remote", "set-url", "origin", "https://github.com/acme/api.git")
	p.git(p.dir, "remote", "set-url", "--push", "origin", "https://gitlab.com/acme/api.git")
	if changes.OnGitHub(ctx, p.dir, "origin") {
		t.Error("pushed elsewhere, no pull request can be opened")
	}
}

// gh's own choice among several repositories may not be the one the branch was pushed to.
func TestThePullRequestGoesWhereTheBranchWent(t *testing.T) {
	for name, c := range map[string]struct{ second, parent, repo, label string }{
		"one repository":       {"", "acme/api", "", "mimamori/1"},
		"the same, twice":      {"git@github.com:me/api.git", "", "", "mimamori/1"},
		"another repository":   {"https://github.com/acme/other.git", "", "github.com/me/api", "mimamori/1"},
		"a fork of the other":  {"https://github.com/Acme/API.git", "acme/api", "github.com/acme/api", "me:mimamori/1"},
		"a fork of neither":    {"https://github.com/acme/other.git", "acme/api", "github.com/me/api", "mimamori/1"},
		"the other, elsewhere": {"https://gitlab.com/acme/api.git", "acme/api", "", "mimamori/1"},
	} {
		t.Run(name, func(t *testing.T) {
			p, ctx := newPlace(t), context.Background()
			p.git(p.dir, "remote", "set-url", "origin", "https://github.com/me/api.git")
			if c.second != "" {
				p.git(p.dir, "remote", "add", "second", c.second)
			}
			fakegh.Write(p.fake, fakegh.State{Parent: c.parent})
			gh, failure := p.gh.At(ctx, p.dir, "origin")
			ok(t, failure)
			pull, failure := gh.Open(ctx, p.dir, "mimamori/1", "Fix it", "", "dev")
			ok(t, failure)
			if got := fakegh.Read(p.fake); pull.Number != 1 || got.Repo != c.repo || got.Label != c.label {
				t.Errorf("opened in %q for %q", got.Repo, got.Label)
			}
		})
	}
}
