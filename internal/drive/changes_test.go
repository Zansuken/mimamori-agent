package drive

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (s *setup) git(dir string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo is a setup whose linked folder is a repository on `dev`, with one commit.
func newRepo(t *testing.T) *setup {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s := newSetup(t)
	s.git(s.folder, "init", "-q", "-b", "dev")
	s.git(s.folder, "config", "core.autocrlf", "false")
	s.put(filepath.Join(s.folder, ".gitignore"), "node_modules\n")
	s.git(s.folder, "add", "-A")
	s.git(s.folder, "commit", "-q", "-m", "init")
	return s
}

func (s *setup) put(path, text string) {
	s.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *setup) until(what string, ok func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// quiet waits until the thread neither works, nor is compared, nor is cleaned up after.
func (s *setup) quiet(thread string) {
	s.t.Helper()
	s.until("quiet", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		t, ok := s.m.threads[thread]
		return !ok || !t.busy && !t.reporting && !t.cleaning
	})
}

// latest is the thread's report the room has not stored.
func (s *setup) latest(thread string) Report {
	s.t.Helper()
	s.quiet(thread)
	for _, r := range s.m.Reports() {
		if r.Thread == thread {
			return r
		}
	}
	s.t.Fatal("no report")
	return Report{}
}

func names(c Changes) string {
	var all []string
	for _, f := range c.Files {
		all = append(all, fmt.Sprintf("%s %s", f.State, f.Path))
	}
	return strings.Join(all, "|")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (s *setup) tree() string { return filepath.Join(s.home, ".mimamori", "worktrees", id[:8]) }

// After a turn, a worktree thread reports its branch and what changed since it left its base; the next report has a
// higher rev, and one that says the same is not made.
func TestAWorktreeReportsItsChanges(t *testing.T) {
	s := newRepo(t)
	s.put(filepath.Join(s.folder, "mine.txt"), "not committed\n")
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	r := s.latest(id)
	c := r.Changes
	if r.Rev != 1 || c.Place != "worktree" || *c.Branch != "mimamori/"+id[:8] || *c.Base != "dev" || strings.Join(c.Into, ",") != "dev" || c.Reason != nil {
		t.Errorf("report %+v", r)
	}
	if got := names(c); got != "added edited.txt" || *c.Files[0].Patch != "@@ -0,0 +1 @@\n+edited 1\n" || c.Added != 1 {
		t.Errorf("files %s %+v", got, c)
	}

	s.m.AckChanges(id, 1)
	if got := s.m.Reports(); len(got) != 0 {
		t.Errorf("acked, still there: %+v", got)
	}
	s.m.Look(id)
	s.quiet(id)
	if got := s.m.Reports(); len(got) != 0 {
		t.Errorf("looked at too soon: %+v", got)
	}
	s.later(time.Minute)
	s.m.Look(id)
	s.quiet(id)
	if got := s.m.Reports(); len(got) != 0 {
		t.Errorf("nothing moved: %+v", got)
	}
	// Committed, then edited by hand: still against the base.
	s.git(s.tree(), "add", "-A")
	s.git(s.tree(), "commit", "-q", "-m", "work")
	s.put(filepath.Join(s.tree(), "more.txt"), "more\n")
	s.later(time.Minute)
	s.m.Look(id)
	if r := s.latest(id); r.Rev != 2 || names(r.Changes) != "added edited.txt|added more.txt" {
		t.Errorf("report %d %s", r.Rev, names(r.Changes))
	}
	// An ack of an older one changes nothing.
	s.m.AckChanges(id, 1)
	if len(s.m.Reports()) != 1 {
		t.Error("an old ack dropped the latest report")
	}
}

// Its changes looked at as soon as it has a folder, a thread is compared once its start is known, during its first turn
// (MIM-130).
func TestALookWhileTheThreadBegins(t *testing.T) {
	for _, worktree := range []bool{true, false} {
		t.Run(fmt.Sprintf("worktree %v", worktree), func(t *testing.T) {
			s := newRepo(t)
			s.m.Start(id, "~/code/api", worktree, "sleep", "default", "accept-all")
			var first Report
			s.until("a report during the turn", func() bool {
				s.m.Look(id)
				reports := s.m.Reports()
				if len(reports) == 0 {
					return false
				}
				first = reports[0]
				return true
			})
			if c := first.Changes; c.Reason != nil {
				t.Errorf("reason %s", *c.Reason)
			} else if worktree && (c.Base == nil || *c.Base != "dev") {
				t.Errorf("base %v", c.Base)
			}
			if s.m.Idle() {
				t.Error("the turn had ended")
			}
		})
	}
}

// In the project's folder, only what changed since the thread began is reported, never the member's earlier work.
func TestAFolderReportsWhatChangedSinceTheThread(t *testing.T) {
	s := newRepo(t)
	s.put(filepath.Join(s.folder, "mine.txt"), "my own work\n")
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	c := s.latest(id).Changes
	if c.Place != "folder" || *c.Branch != "dev" || c.Base != nil || len(c.Into) != 0 || names(c) != "added edited.txt" {
		t.Errorf("changes %s %+v", names(c), c)
	}
	s.m.Send(id, "edit", "default", "accept-all")
	s.waitTurns(id, 2)
	if c := s.latest(id).Changes; *c.Files[0].Patch != "@@ -0,0 +1,2 @@\n+edited 1\n+edited 2\n" {
		t.Errorf("patch %q", *c.Files[0].Patch)
	}
	ref := func() bool {
		return exec.Command("git", "-C", s.folder, "rev-parse", "-q", "--verify", "refs/mimamori/"+id[:8]).Run() == nil
	}
	if !ref() {
		t.Error("the snapshot is not kept")
	}
	s.m.Rest(id, true)
	// mima removes the state file, then the journal: wait for all that is checked.
	s.until("forgotten", func() bool { return !exists(s.m.statePath(id)) && !exists(s.m.journalPath(id)) && !ref() })
	if ref() || exists(s.m.journalPath(id)) || !exists(filepath.Join(s.folder, "edited.txt")) {
		t.Error("the snapshot and the thread's files go, the folder's stay")
	}
}

func TestAFolderWithoutGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	if c := s.latest(id).Changes; c.Reason == nil || *c.Reason != "no-git" || c.Files == nil || c.Into == nil {
		t.Errorf("changes %+v", c)
	}
}

// A report not stored when the daemon stopped is made again by the next one, with a higher rev.
func TestAReportSurvivesARestart(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.latest(id)
	s.m.Close()
	s.open()
	if r := s.latest(id); r.Rev != 2 || names(r.Changes) != "added edited.txt" {
		t.Errorf("report %+v", r)
	}
	s.m.AckChanges(id, 2)
	s.m.Close()
	s.open()
	s.quiet(id)
	if got := s.m.Reports(); len(got) != 0 {
		t.Errorf("stored, and reported again: %+v", got)
	}
}

// An archived thread's worktree goes only once its work is committed and on a remote; its branch stays, and the next
// message makes it again.
func TestAWorktreeGoesWhenNothingIsLost(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.Rest(id, false)
	s.quiet(id)
	if !exists(s.tree()) {
		t.Fatal("removed with a file not committed")
	}
	s.git(s.tree(), "add", "-A")
	s.git(s.tree(), "commit", "-q", "-m", "work")
	s.m.Sweep()
	s.quiet(id)
	if !exists(s.tree()) {
		t.Fatal("removed with a commit not pushed")
	}
	s.git(s.tree(), "update-ref", "refs/remotes/origin/work", "HEAD")
	s.m.Sweep()
	s.until("the worktree removed", func() bool { return !exists(s.tree()) })
	s.quiet(id)
	if s.git(s.folder, "branch", "--list", "mimamori/"+id[:8]) == "" {
		t.Error("the branch went")
	}
	if len(s.m.Reports()) != 1 {
		t.Error("its last changes went")
	}

	s.m.Send(id, "edit", "default", "accept-all")
	entries := s.waitTurns(id, 2)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Fatalf("turn %+v", last)
	}
	if c := s.latest(id).Changes; names(c) != "added edited.txt" || c.Added != 2 {
		t.Errorf("changes %s %+v", names(c), c)
	}
	if s.git(s.tree(), "branch", "--show-current") != "mimamori/"+id[:8] {
		t.Error("another branch")
	}
	s.m.Sweep()
	s.quiet(id)
	if !exists(s.tree()) {
		t.Error("in use again, yet removed")
	}
}

// Deleted while it works: the clean-up waits for the turn's end. What this machine kept goes with the worktree.
func TestADeletedThreadIsForgotten(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", true, "slow", "default", "accept-all")
	s.until("the worktree", func() bool { return exists(s.tree()) })
	s.m.Rest(id, true)
	// mima removes the state file, then the journal: wait for all that is checked.
	s.until("forgotten", func() bool {
		return !exists(s.m.statePath(id)) && !exists(s.m.journalPath(id)) && !exists(s.tree()) && len(s.m.Pending()) == 0
	})
	if exists(s.tree()) || exists(s.m.journalPath(id)) || len(s.m.Pending()) != 0 {
		t.Error("something is left")
	}
	// One this machine never had.
	s.m.Rest(otherID, true)
}

// A deleted thread with work that is nowhere else stays until it is pushed.
func TestADeletedThreadKeepsUnsavedWork(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.m.Rest(id, true)
	s.quiet(id)
	if !exists(s.tree()) || !exists(s.m.statePath(id)) {
		t.Fatal("unsaved work is lost")
	}
	s.m.Close()
	s.open()
	if err := os.Remove(filepath.Join(s.tree(), "edited.txt")); err != nil {
		t.Fatal(err)
	}
	s.quiet(id)
	s.m.Sweep()
	s.until("forgotten", func() bool { return !exists(s.m.statePath(id)) })
	if exists(s.tree()) {
		t.Error("the worktree stays")
	}
}

func TestAnIdleThreadIsCleanedUp(t *testing.T) {
	s := newRepo(t)
	s.m.Start(id, "~/code/api", true, "reply", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.later(89 * 24 * time.Hour)
	s.m.Sweep()
	s.quiet(id)
	if !exists(s.tree()) {
		t.Fatal("removed before 90 days")
	}
	s.later(2 * 24 * time.Hour)
	s.m.Sweep()
	s.until("the worktree removed", func() bool { return !exists(s.tree()) })
	s.quiet(id)
	if !exists(s.m.statePath(id)) {
		t.Fatal("forgotten too soon")
	}
	s.later(7 * 24 * time.Hour)
	s.m.Sweep()
	s.until("forgotten", func() bool { return !exists(s.m.statePath(id)) })
}

// A secret first seen in a diff stays masked in the thread: in its later reports and in what its agent says.
func TestASecretSeenInADiffStaysMasked(t *testing.T) {
	s := newRepo(t)
	config := filepath.Join(s.folder, "config.ts")
	s.put(config, "start\n")
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	const secret = "secret-demo-12345"
	for turn, text := range []string{"apiKey = \"" + secret + "\"\n", secret + "\n"} {
		s.put(config, text)
		s.m.Send(id, "edit", "default", "accept-all")
		s.waitTurns(id, turn+2)
		for _, f := range s.latest(id).Changes.Files {
			if f.Patch != nil && strings.Contains(*f.Patch, secret) {
				t.Errorf("%s: %q", f.Path, *f.Patch)
			}
		}
	}
	if got := s.m.threads[id].masker.Text("it is " + secret); got != "it is [masked]" {
		t.Errorf("the agent's words: %q", got)
	}
}

// detachedRepo is newRepo with the project's clone left on an old commit and no branch: its remote has `main` at that
// commit and `dev` two commits ahead (MIM-244).
func detachedRepo(t *testing.T) *setup {
	t.Helper()
	s := newRepo(t)
	old := s.git(s.folder, "rev-parse", "HEAD")
	s.git(s.folder, "branch", "main")
	s.put(filepath.Join(s.folder, "dev-one.txt"), "1\n")
	s.git(s.folder, "add", "-A")
	s.git(s.folder, "commit", "-q", "-m", "dev one")
	s.put(filepath.Join(s.folder, "dev-two.txt"), "2\n")
	s.git(s.folder, "add", "-A")
	s.git(s.folder, "commit", "-q", "-m", "dev two")
	remote := filepath.Join(t.TempDir(), "origin.git")
	s.git(t.TempDir(), "init", "-q", "--bare", remote)
	s.git(s.folder, "remote", "add", "origin", remote)
	s.git(s.folder, "push", "-q", "origin", "main", "dev")
	s.git(s.folder, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s.git(s.folder, "checkout", "-q", "--detach", old)
	return s
}

// A clone on no branch: the thread's branch moved to the remote's latest `dev` and its agent wrote nothing, so the thread
// changed nothing (MIM-244). What `dev` gained since the clone's commit is other people's work.
func TestAThreadOnADetachedCloneShowsOnlyWhatItChanged(t *testing.T) {
	s := detachedRepo(t)
	s.m.Start(id, "~/code/api", true, "reply", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	// The agent fetched and put its branch on origin/dev.
	s.git(s.tree(), "reset", "-q", "--hard", "origin/dev")
	s.later(time.Minute)
	s.m.Look(id)
	r := s.latest(id)
	c := r.Changes
	if c.Reason != nil || len(c.Files) != 0 || c.More != 0 || c.Added != 0 || c.Removed != 0 {
		t.Fatalf("what dev gained is shown, or the start can't be told: %+v", c)
	}
	if got := strings.Join(c.Into, ","); got != "dev,main" {
		t.Errorf("a pull request may go into %q, want dev and main", got)
	}
	// A ship is checked against the branches the panel offers: dev is one of them.
	s.m.mu.Lock()
	st := s.m.threads[id].state
	s.m.mu.Unlock()
	if got := intoOf(context.Background(), s.tree(), st); strings.Join(got, ",") != "dev,main" {
		t.Errorf("a ship may go into %q, want dev and main", got)
	}
	// One change of its own, committed and pushed on its own branch: still that one change, not none.
	s.put(filepath.Join(s.tree(), "mine.txt"), "mine\n")
	s.git(s.tree(), "add", "-A")
	s.git(s.tree(), "commit", "-q", "-m", "mine")
	s.git(s.tree(), "push", "-q", "origin", "mimamori/"+id[:8])
	s.later(time.Minute)
	s.m.Look(id)
	if r := s.latest(id); names(r.Changes) != "added mine.txt" || r.Changes.Reason != nil {
		t.Errorf("its own change, pushed: %s %+v", names(r.Changes), r.Changes.Reason)
	}
}

// When no branch of origin's shares a commit with the thread's, nothing is listed and the panel says why.
func TestAThreadWhoseStartCantBeToldSaysSo(t *testing.T) {
	s := detachedRepo(t)
	s.m.Start(id, "~/code/api", true, "reply", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	// Origin's branches are another history's.
	unrelated := s.git(s.tree(), "commit-tree", "-m", "alone", s.git(s.tree(), "mktree"))
	for _, name := range []string{"main", "dev"} {
		s.git(s.tree(), "update-ref", "refs/remotes/origin/"+name, unrelated)
	}
	s.later(time.Minute)
	s.m.Look(id)
	c := s.latest(id).Changes
	if c.Reason == nil || *c.Reason != "no-start" || len(c.Files) != 0 || c.Files == nil {
		t.Errorf("report %+v", c)
	}
}

// A clone on a branch is counted from that branch as before.
func TestAThreadOnABranchKeepsItsBase(t *testing.T) {
	s := detachedRepo(t)
	s.git(s.folder, "checkout", "-q", "main")
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	c := s.latest(id).Changes
	if c.Base == nil || *c.Base != "main" || names(c) != "added edited.txt" {
		t.Errorf("base %v, files %s", c.Base, names(c))
	}
}

// A detached clone with no branch of origin's at all has nothing to compare with: the thread keeps the commit its worktree
// was made from, as before.
func TestAThreadOnADetachedCloneWithNoOriginBranchKeepsItsFirstStart(t *testing.T) {
	s := newRepo(t)
	s.git(s.folder, "checkout", "-q", "--detach")
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	c := s.latest(id).Changes
	if c.Reason != nil || names(c) != "added edited.txt" {
		t.Errorf("reason %v, files %s", c.Reason, names(c))
	}
}
