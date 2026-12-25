package drive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	theirs  = "mimamori/1c2d3e4f"
	command = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"
)

// newContinue is a teammate's setup: their linked folder and an owner's clone share a bare remote, where the owner's
// branch has one commit on top of dev. ownerDir keeps one more commit that was never pushed.
func newContinue(t *testing.T) (s *setup, remote, ownerDir string) {
	t.Helper()
	s = newRepo(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	remote, ownerDir = filepath.ToSlash(t.TempDir()), t.TempDir()
	s.git(remote, "init", "-q", "--bare", "-b", "dev")
	s.git(s.folder, "remote", "add", "origin", remote)
	s.git(s.folder, "push", "-q", "origin", "dev")
	s.git(ownerDir, "clone", "-q", "-c", "core.autocrlf=false", remote, ".")
	s.git(ownerDir, "switch", "-q", "-c", theirs)
	s.put(filepath.Join(ownerDir, "pushed.txt"), "pushed\n")
	s.git(ownerDir, "add", "-A")
	s.git(ownerDir, "commit", "-q", "-m", "pushed work")
	s.git(ownerDir, "push", "-q", "origin", theirs)
	s.put(filepath.Join(ownerDir, "later.txt"), "not pushed\n")
	s.git(ownerDir, "add", "-A")
	s.git(ownerDir, "commit", "-q", "-m", "later work")
	return s, remote, ownerDir
}

// bring asks for branch to be fetched and waits for the answer.
func (s *setup) bring(path, branch, base string) string {
	s.t.Helper()
	s.m.Fetch(command, id, path, branch, base)
	var answers []Fetched
	s.until("fetched", func() bool {
		answers = append(answers, s.m.Fetched()...)
		return len(answers) > 0
	})
	if a := answers[0]; len(answers) != 1 || a.Thread != id || a.Command != command {
		s.t.Fatalf("answers %+v", answers)
	}
	return answers[0].Failure
}

// untouched fails if anything was made for the thread.
func (s *setup) untouched() {
	s.t.Helper()
	if refs := s.git(s.folder, "for-each-ref", "--format=%(refname)", "refs/mimamori", "refs/heads/mimamori"); refs != "" {
		s.t.Errorf("left %s", refs)
	}
	if exists(s.tree()) || len(s.m.Pending()) != 0 || len(s.calls()) != 0 {
		s.t.Error("something started")
	}
}

func TestAThreadContinuesFromTheLastPushedCommit(t *testing.T) {
	s, remote, _ := newContinue(t)
	before := s.git(s.folder, "for-each-ref", "refs/heads")
	head := s.git(s.folder, "symbolic-ref", "HEAD")
	if failure := s.bring("~/code/api", theirs, "dev"); failure != "" {
		t.Fatalf("fetch %s", failure)
	}
	if got := s.git(s.folder, "for-each-ref", "refs/heads"); got != before {
		t.Errorf("the fetch moved a branch: %s", got)
	}
	s.m.StartFrom("", id, "~/code/api", "dev", "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	if !exists(filepath.Join(s.tree(), "pushed.txt")) || exists(filepath.Join(s.tree(), "later.txt")) {
		t.Error("the worktree is not at the last pushed commit")
	}
	if got, want := s.git(s.tree(), "rev-parse", "HEAD"), s.git(remote, "rev-parse", theirs); got != want {
		t.Errorf("head %s, pushed %s", got, want)
	}
	if got := s.git(s.tree(), "symbolic-ref", "--short", "HEAD"); got != "mimamori/"+id[:8] {
		t.Errorf("on %s", got)
	}
	// Its own branch beside theirs, their checkout as it was, and nothing of the fetch left.
	// What is left is the copy of its files from before the turn (decision 0116).
	if got := s.git(s.folder, "for-each-ref", "--format=%(refname)", "refs/mimamori"); got != turnRefs(id)+"0" {
		t.Errorf("left %s", got)
	}
	if s.git(s.folder, "symbolic-ref", "HEAD") != head || exists(filepath.Join(s.folder, "pushed.txt")) {
		t.Error("the member's checkout moved")
	}
	// Its changes are counted from where the original branch left its base: the whole work.
	r := s.latest(id)
	if r.Changes.Base == nil || *r.Changes.Base != "dev" || names(r.Changes) != "added edited.txt|added pushed.txt" {
		t.Errorf("changes %v %s", r.Changes.Base, names(r.Changes))
	}
}

// The base is counted as the remote that had the branch has it, whatever its name (decision 0098).
func TestAContinuedThreadCountsItsChangesFromAnyRemotesBase(t *testing.T) {
	// continued checks the changes of a thread that continues branch, from dev.
	continued := func(s *setup, branch string) {
		s.t.Helper()
		if failure := s.bring("~/code/api", branch, "dev"); failure != "" {
			s.t.Fatalf("fetch %s", failure)
		}
		s.m.StartFrom("", id, "~/code/api", "dev", "edit", "default", "accept-all")
		s.waitTurns(id, 1)
		s.quiet(id)
		if got := names(s.latest(id).Changes); got != "added edited.txt|added pushed.txt" {
			s.t.Errorf("changes %s", got)
		}
	}
	t.Run("the only remote is not origin, and no local base", func(t *testing.T) {
		s, _, _ := newContinue(t)
		s.git(s.folder, "remote", "rename", "origin", "upstream")
		s.git(s.folder, "update-ref", "-d", "refs/remotes/upstream/dev")
		s.git(s.folder, "switch", "-q", "-c", "work")
		s.git(s.folder, "branch", "-q", "-D", "dev")
		continued(s, theirs)
	})
	t.Run("origin has an older base than the remote the branch comes from", func(t *testing.T) {
		s, _, ownerDir := newContinue(t)
		upstream, branch := filepath.ToSlash(t.TempDir()), "mimamori/5a6b7c8d"
		s.git(upstream, "init", "-q", "--bare", "-b", "dev")
		s.git(ownerDir, "switch", "-q", "dev")
		s.put(filepath.Join(ownerDir, "newer.txt"), "on upstream's dev\n")
		s.git(ownerDir, "add", "-A")
		s.git(ownerDir, "commit", "-q", "-m", "newer dev")
		s.git(ownerDir, "push", "-q", upstream, "dev")
		s.git(ownerDir, "switch", "-q", "-c", branch)
		s.put(filepath.Join(ownerDir, "pushed.txt"), "pushed\n")
		s.git(ownerDir, "add", "-A")
		s.git(ownerDir, "commit", "-q", "-m", "pushed work")
		s.git(ownerDir, "push", "-q", upstream, branch)
		s.git(s.folder, "remote", "add", "upstream", upstream)
		continued(s, branch)
	})
}

func TestAFetchThatFailsStartsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		before       func(s *setup, remote string)
		path, branch string
		want         string
	}{
		"branch gone": {func(s *setup, remote string) { s.git(remote, "update-ref", "-d", "refs/heads/"+theirs) }, "~/code/api", theirs, "branch-gone"},
		"refused": {func(s *setup, _ string) {
			s.git(s.folder, "remote", "set-url", "origin", filepath.ToSlash(filepath.Join(s.t.TempDir(), "nowhere")))
		}, "~/code/api", theirs, "fetch-failed"},
		"no remote":  {func(s *setup, _ string) { s.git(s.folder, "remote", "remove", "origin") }, "~/code/api", theirs, "no-remote"},
		"not linked": {func(*setup, string) {}, "~/code/other", theirs, "not-linked"},
	} {
		t.Run(name, func(t *testing.T) {
			s, remote, _ := newContinue(t)
			c.before(s, remote)
			if got := s.bring(c.path, c.branch, "dev"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			s.untouched()
		})
	}
}

func TestAFetchLooksInTheOtherRemotes(t *testing.T) {
	s, remote, _ := newContinue(t)
	empty := filepath.ToSlash(t.TempDir())
	s.git(empty, "init", "-q", "--bare", "-b", "dev")
	s.git(s.folder, "remote", "set-url", "origin", empty)
	s.git(s.folder, "remote", "add", "upstream", remote)
	if got := s.bring("~/code/api", theirs, ""); got != "" {
		t.Errorf("fetch %s", got)
	}
}

func TestAFetchForAThreadThatNeverStartsIsForgotten(t *testing.T) {
	s, _, _ := newContinue(t)
	if failure := s.bring("~/code/api", theirs, "dev"); failure != "" {
		t.Fatal(failure)
	}
	s.m.Rest(id, true)
	s.until("forgotten", func() bool {
		return s.git(s.folder, "for-each-ref", "refs/mimamori") == ""
	})
}

// push asks for a teammate's push and says how it ended.
func (s *setup) push(branch string) Ship {
	s.t.Helper()
	s.m.PushOnce("", id, branch, "Work in progress from Fix the login")
	return s.shipped(id)
}

func TestATeammatesPush(t *testing.T) {
	s, remote, fake := newShip(t)
	branch := "mimamori/" + id[:8]
	got := s.push(branch)
	if got.Step != "done" || got.Failure != nil || got.Unshipped || got.Order != nil || got.Pull != nil || got.Pushed == nil || *got.Commit != *got.Pushed {
		t.Fatalf("push %+v %+v", got, got.Failure)
	}
	if hash := s.git(remote, "rev-parse", "--short", branch); hash != *got.Pushed {
		t.Errorf("the remote has %s", hash)
	}
	if subject := s.git(remote, "log", "-1", "--format=%s", branch); subject != "Work in progress from Fix the login" {
		t.Errorf("subject %q", subject)
	}
	// No pull request was opened.
	if _, err := os.Stat(filepath.Join(fake, "gh.json")); err == nil {
		t.Error("gh was called to open one")
	}

	// Partly pushed: a later turn's work goes on top.
	s.m.Send(id, "edit", "default", "accept-all")
	s.waitTurns(id, 2)
	first := *got.Pushed
	if got = s.shipped(id); !got.Unshipped || *got.Pushed != first {
		t.Fatalf("after a turn %+v", got)
	}
	if got = s.push(branch); got.Failure != nil || got.Unshipped || *got.Pushed == first {
		t.Errorf("again %+v %+v", got, got.Failure)
	}
}

func TestATeammatesPushNeverForces(t *testing.T) {
	s, remote, _ := newShip(t)
	branch := "mimamori/" + id[:8]
	// Someone else pushed to that branch meanwhile.
	other := t.TempDir()
	s.git(other, "clone", "-q", remote, ".")
	s.git(other, "switch", "-q", "-c", branch)
	s.put(filepath.Join(other, "other.txt"), "other\n")
	s.git(other, "add", "-A")
	s.git(other, "commit", "-q", "-m", "other")
	s.git(other, "push", "-q", "origin", branch)
	theirs := s.git(remote, "rev-parse", branch)
	got := s.push(branch)
	if got.Failure == nil || got.Failure.Code != "push-rejected" || got.Step != "push" || got.Pushed != nil {
		t.Fatalf("push %+v %+v", got, got.Failure)
	}
	if s.git(remote, "rev-parse", branch) != theirs {
		t.Error("the remote branch was rewritten")
	}
}

func TestATeammatesPushWaitsForNoTurn(t *testing.T) {
	s, remote, _ := newShip(t)
	branch := "mimamori/" + id[:8]
	s.m.Send(id, "sleep", "default", "accept-all")
	head := s.git(s.tree(), "rev-parse", "HEAD")
	s.m.PushOnce("", id, branch, "m")
	s.until("refused", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		ship := s.m.threads[id].state.Ship
		return !s.m.threads[id].shipping && ship != nil && ship.Failure != nil
	})
	s.m.mu.Lock()
	failure := s.m.threads[id].state.Ship.Failure.Detail
	s.m.mu.Unlock()
	if failure != shipTurning || s.git(s.tree(), "rev-parse", "HEAD") != head || s.git(remote, "for-each-ref", "refs/heads/"+branch) != "" {
		t.Errorf("refused with %q", failure)
	}
	s.m.Stop(id)
	s.quiet(id)
}

func TestATeammatesPushTakesOnlyThatBranch(t *testing.T) {
	s, remote, _ := newShip(t)
	s.git(s.tree(), "switch", "-q", "-c", "else/where")
	got := s.push("mimamori/" + id[:8])
	if got.Failure == nil || !strings.Contains(got.Failure.Detail, "else/where") || got.Commit != nil {
		t.Fatalf("push %+v %+v", got, got.Failure)
	}
	// Nor the base branch, whatever it was asked for.
	s.git(s.folder, "switch", "-q", "--detach")
	s.git(s.tree(), "switch", "-q", "dev")
	dev := s.git(remote, "rev-parse", "dev")
	if got = s.push("dev"); got.Failure == nil || s.git(remote, "rev-parse", "dev") != dev || got.Commit != nil {
		t.Errorf("base %+v %+v", got, got.Failure)
	}
}

func TestAPushCommandRunsOnce(t *testing.T) {
	s, _, _ := newShip(t)
	s.m.PushOnce(command, id, "mimamori/"+id[:8], "m")
	s.shipped(id)
	rev := s.m.Ships()[0].Rev
	s.m.PushOnce(command, id, "mimamori/"+id[:8], "m")
	if s.shipped(id); s.m.Ships()[0].Rev != rev {
		t.Error("it ran twice")
	}
}

// Decision 0098: after a turn or a look, mima says what is pushed and left, with nothing pushed yet and for a branch
// pushed without it.
func TestWhatIsPushedIsSaid(t *testing.T) {
	s, remote, _ := newShip(t)
	got := s.shipped(id)
	if got.Pushed != nil || !got.Unshipped || got.Step != "done" || got.Order != nil || got.Failure != nil {
		t.Fatalf("nothing pushed %+v", got)
	}
	// The agent commits and pushes by itself; the next turn changes nothing.
	s.git(s.tree(), "add", "-A")
	s.git(s.tree(), "commit", "-q", "-m", "by the agent")
	s.git(s.tree(), "push", "-q", "-u", "origin", "HEAD")
	s.m.Send(id, "slow", "default", "accept-all")
	s.waitTurns(id, 2)
	got = s.shipped(id)
	if hash := s.git(remote, "rev-parse", "--short", "mimamori/"+id[:8]); got.Pushed == nil || *got.Pushed != hash || got.Unshipped {
		t.Errorf("pushed by hand %+v", got)
	}
}
