package drive

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

var order = ShipOrder{Message: "Fix the login\n\nIt was slow.", Title: "Fix the login", Into: "dev"}

// newShip is a setup whose folder is pushed to a bare remote, which Git knows by a GitHub address, with one worktree
// thread that made a change. fake is where its `gh` keeps the pull request.
func newShip(t *testing.T) (s *setup, remote, fake string) {
	t.Helper()
	s = newRepo(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	remote, fake = filepath.ToSlash(t.TempDir()), t.TempDir()
	t.Setenv("MIMA_FAKE_GH", fake)
	s.git(remote, "init", "-q", "--bare", "-b", "dev")
	s.git(s.folder, "config", "user.name", "t")
	s.git(s.folder, "config", "user.email", "t@t")
	s.git(s.folder, "remote", "add", "origin", "https://github.com/acme/api.git")
	s.git(s.folder, "config", "url."+remote+".insteadOf", "https://github.com/acme/api.git")
	s.git(s.folder, "push", "-q", "origin", "dev")
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	return s, remote, fake
}

// shipped waits for the ship to end and says how.
func (s *setup) shipped(thread string) Ship {
	s.t.Helper()
	s.until("shipped", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return !s.m.threads[thread].shipping
	})
	s.quiet(thread)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.m.threads[thread].state.Ship == nil {
		s.t.Fatal("no ship")
	}
	return *s.m.threads[thread].state.Ship
}

func (s *setup) ship(o ShipOrder) Ship {
	s.t.Helper()
	s.m.ShipOnce("", id, o)
	return s.shipped(id)
}

// A junction in the worktree that leads to mima's own folder: nothing of it is in the thread's changes, in its commit nor
// on the remote, and the folder is no work left to ship.
func TestShipLeavesOutAJunctionToOwnFolder(t *testing.T) {
	s, remote, _ := newShip(t)
	own := filepath.Join(s.home, ".mimamori")
	if err := os.WriteFile(filepath.Join(own, "false.txt"), []byte("mima_FALSE_token_214\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lead := filepath.Join(s.m.treeOf(id), "lead")
	linked(t, lead, own)
	t.Cleanup(func() { _ = os.Remove(lead) })
	got := s.ship(order)
	if got.Failure != nil {
		t.Fatalf("ship %+v", got.Failure)
	}
	if runtime.GOOS == "windows" && got.Unshipped {
		t.Error("the folder counts as work to ship")
	}
	if all := names(s.latest(id).Changes); strings.Contains(all, "false.txt") || !strings.Contains(all, "edited.txt") {
		t.Errorf("the changes have %q", all)
	}
	if all := s.git(remote, "ls-tree", "-r", "--name-only", "mimamori/"+id[:8]); strings.Contains(all, "false.txt") || !strings.Contains(all, "edited.txt") {
		t.Errorf("the remote has %q", all)
	}
}

func TestShip(t *testing.T) {
	s, remote, fake := newShip(t)
	if r := s.latest(id); !r.Changes.Pulls {
		t.Error("its remote is on GitHub")
	}
	// What is left to ship is said before any order (decision 0098).
	if before := s.m.Ships(); len(before) != 1 || before[0].Ship.Order != nil || before[0].Ship.Pushed != nil || !before[0].Ship.Unshipped {
		t.Errorf("before any ship %+v", before)
	}
	got := s.ship(order)
	if got.Step != "done" || got.Failure != nil || got.Commit == nil || *got.Commit != *got.Pushed || got.Unshipped || *got.Order != order {
		t.Fatalf("ship %+v %+v", got, got.Failure)
	}
	if p := got.Pull; p == nil || p.Number != 1 || p.Title != "Fix the login" || p.State != "open" || p.Into != "dev" {
		t.Errorf("pull %+v", got.Pull)
	}
	if body := fakegh.Read(fake).Body; body != "It was slow." {
		t.Errorf("body %q", body)
	}
	if hash := s.git(remote, "rev-parse", "--short", "mimamori/"+id[:8]); hash != *got.Pushed {
		t.Errorf("the remote has %s", hash)
	}
	// Committed, its changes are still counted from the base.
	if r := s.latest(id); names(r.Changes) != "added edited.txt" {
		t.Errorf("changes %s", names(r.Changes))
	}

	// Its state goes out until acked.
	ships := s.m.Ships()
	if len(ships) != 1 || ships[0].Rev < 4 {
		t.Fatalf("ships %+v", ships)
	}
	s.m.AckShip(id, ships[0].Rev-1)
	if len(s.m.Ships()) != 1 {
		t.Error("an old ack counted")
	}
	s.m.AckShip(id, ships[0].Rev)
	if len(s.m.Ships()) != 0 {
		t.Error("acked, and still there")
	}

	// The next turn leaves something to push; shipping again pushes it to the same pull request.
	s.m.Send(id, "edit", "default", "accept-all")
	s.waitTurns(id, 2)
	if got = s.shipped(id); !got.Unshipped {
		t.Error("the turn's change is not said")
	}
	if got = s.ship(order); got.Pull.Number != 1 || got.Unshipped || got.Failure != nil {
		t.Errorf("again %+v", got)
	}
}

func TestAShipCommandRunsOnce(t *testing.T) {
	s, _, _ := newShip(t)
	s.m.ShipOnce(otherID, id, order)
	first := s.shipped(id)
	rev := s.m.Ships()[0].Rev
	s.m.ShipOnce(otherID, id, order)
	if s.shipped(id); s.m.Ships()[0].Rev != rev || first.Step != "done" {
		t.Error("it ran twice")
	}
}

func TestShipStopsWhereItFails(t *testing.T) {
	s, _, fake := newShip(t)
	fakegh.Write(fake, fakegh.State{Mode: "signed-out"})
	got := s.ship(order)
	if got.Step != "pull-request" || got.Failure == nil || got.Failure.Code != "gh-signed-out" || got.Pushed == nil || got.Pull != nil {
		t.Fatalf("signed out %+v %+v", got, got.Failure)
	}
	head := s.git(s.tree(), "rev-parse", "HEAD")
	fakegh.Write(fake, fakegh.State{})
	if got = s.ship(*got.Order); got.Step != "done" || got.Pull == nil || s.git(s.tree(), "rev-parse", "HEAD") != head {
		t.Errorf("retried %+v", got)
	}
}

func TestShipFailures(t *testing.T) {
	for name, c := range map[string]struct {
		before func(s *setup)
		into   string
		step   string
		code   string
	}{
		"no gh":            {before: func(s *setup) { s.t.Setenv("MIMA_FAKE_GH", "") }, step: "pull-request", code: "gh-missing"},
		"no remote":        {before: func(s *setup) { s.git(s.folder, "remote", "remove", "origin") }, step: "push", code: "no-remote"},
		"an unknown base":  {into: "release", step: "pull-request", code: "base-missing"},
		"on its base":      {before: func(s *setup) { s.git(s.folder, "switch", "-q", "--detach"); s.git(s.tree(), "switch", "-q", "dev") }, step: "commit", code: "failed"},
		"a secret in what": {before: func(s *setup) { s.refuse("echo 'apiKey = \"secret-demo-12345\"' >&2") }, step: "commit", code: "commit-refused"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := newShip(t)
			s.t = t
			if c.before != nil {
				c.before(s)
			}
			o := order
			if c.into != "" {
				o.Into = c.into
			}
			got := s.ship(o)
			if got.Step != c.step || got.Failure == nil || got.Failure.Code != c.code || got.Pull != nil {
				t.Errorf("%+v %+v", got, got.Failure)
			}
			if got.Failure != nil && strings.Contains(got.Failure.Detail, "secret-demo") {
				t.Errorf("a secret left: %q", got.Failure.Detail)
			}
		})
	}
}

// refuse makes the repository's pre-commit hook run script, then refuse.
func (s *setup) refuse(script string) {
	s.t.Helper()
	path := filepath.Join(s.folder, ".git", "hooks", "pre-commit")
	s.put(path, "#!/bin/sh\n"+script+"\nexit 1\n")
	if err := os.Chmod(path, 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func TestShipElsewhereOnlyPushes(t *testing.T) {
	s, remote, _ := newShip(t)
	s.git(s.folder, "remote", "set-url", "origin", remote)
	if got := s.ship(order); got.Step != "done" || got.Failure != nil || got.Pushed == nil || got.Pull != nil {
		t.Errorf("%+v %+v", got, got.Failure)
	}
	if s.latest(id).Changes.Pulls {
		t.Error("no pull request there")
	}
}

func TestAFolderOrALostThreadDoesNotShip(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.m.ShipOnce("", otherID, order)
	head := s.git(s.folder, "rev-parse", "HEAD")
	for _, got := range []Ship{s.ship(order), s.shipped(otherID)} {
		if got.Failure == nil || got.Failure.Code != "failed" || got.Failure.Detail == "" {
			t.Errorf("%+v", got)
		}
	}
	if s.git(s.folder, "rev-parse", "HEAD") != head {
		t.Error("it committed in the member's folder")
	}
}

// The daemon's stop leaves the ship running on disk: the next one says it failed, and it can be tried again.
func TestAShipCutByTheDaemonCanBeRetried(t *testing.T) {
	s, _, _ := newShip(t)
	s.refuse("sleep 20")
	s.m.ShipOnce("", id, order)
	s.until("the commit runs", func() bool { return len(s.m.Ships()) == 1 })
	if s.m.Idle() {
		t.Error("idle while it ships")
	}
	s.m.Close()
	if err := os.Remove(filepath.Join(s.folder, ".git", "hooks", "pre-commit")); err != nil {
		t.Fatal(err)
	}
	s.open()
	got := s.shipped(id)
	if got.Step != "commit" || got.Failure == nil || got.Failure.Detail != shipStopped {
		t.Fatalf("%+v %+v", got, got.Failure)
	}
	if got = s.ship(*got.Order); got.Step != "done" || got.Failure != nil {
		t.Errorf("retried %+v %+v", got, got.Failure)
	}
}

// A pull request the agent opened itself shows too, and each look reads it again.
func TestAPullRequestIsFollowed(t *testing.T) {
	s, _, fake := newShip(t)
	s.git(s.tree(), "add", "-A")
	s.git(s.tree(), "commit", "-q", "-m", "by the agent")
	s.git(s.tree(), "push", "-q", "origin", "HEAD")
	fakegh.Write(fake, fakegh.State{Number: 7, Title: "By the agent", State: "OPEN", Base: "dev", Mergeable: "CONFLICTING", Checks: `[{"status":"IN_PROGRESS"}]`})
	s.later(time.Minute)
	s.m.Look(id)
	got := s.shipped(id)
	if got.Pull == nil || got.Pull.Number != 7 || !got.Pull.Conflict || got.Pull.Checks != "running" || got.Order != nil || got.Unshipped {
		t.Fatalf("%+v %+v", got, got.Pull)
	}
	rev := s.m.Ships()[0].Rev
	s.later(time.Minute)
	s.m.Look(id)
	if s.shipped(id); s.m.Ships()[0].Rev != rev {
		t.Error("the same state, said again")
	}
}

// Squashed into the base and its remote branch gone, a merged pull request's work is nowhere by its own commits.
func TestAMergedWorktreeGoes(t *testing.T) {
	s, remote, fake := newShip(t)
	s.ship(order)
	s.git(remote, "branch", "-D", "mimamori/"+id[:8])
	s.git(s.folder, "fetch", "-q", "--prune", "origin")
	s.m.Rest(id, false)
	s.quiet(id)
	if !exists(s.tree()) {
		t.Fatal("removed with its pull request open")
	}
	pull := fakegh.Read(fake)
	pull.State = "MERGED"
	fakegh.Write(fake, pull)
	s.later(time.Minute)
	s.m.Look(id)
	if got := s.shipped(id); got.Pull.State != "merged" || got.Unshipped {
		t.Errorf("followed %+v %+v", got, got.Pull)
	}
	s.m.Sweep()
	s.quiet(id)
	if exists(s.tree()) {
		t.Error("merged, and still there")
	}
}

func TestLastLines(t *testing.T) {
	for _, c := range []struct{ said, want string }{
		{"one\ntwo\nthree", "two\nthree"}, {"\x1b[31mred\x1b[0m\n", "red"}, {"0123456789abcdef", "6789abcdef"}, {"", ""},
	} {
		if got := lastLines(c.said, 10); got != c.want {
			t.Errorf("%q: %q", c.said, got)
		}
	}
}
