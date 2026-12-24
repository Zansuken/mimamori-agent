package drive

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

const (
	watchID = "5e1a9c3b-7d42-4c8e-b0f1-2a6d8e4c9b17"
	failed  = `[{"state":"FAILURE"}]`
	passed  = `[{"state":"SUCCESS"}]`
	pending = `[{"state":"FAILURE"},{"state":"PENDING"}]`
)

type watched struct {
	*setup
	fake, remote, branch string
}

// newWatch is a thread with its pull request open, its checks as given, and its watch on.
func newWatch(t *testing.T, checks string) *watched {
	t.Helper()
	s, remote, fake := newShip(t)
	if got := s.ship(order); got.Failure != nil || got.Pull == nil {
		t.Fatalf("ship: %+v", got)
	}
	w := &watched{setup: s, fake: fake, remote: remote}
	w.branch = strings.TrimSpace(w.output(w.dir(), "branch", "--show-current"))
	w.github(func(g *fakegh.State) { g.Checks = checks })
	w.on()
	return w
}

func (w *watched) dir() string {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.m.threads[id].state.Dir
}

func (w *watched) output(dir string, args ...string) string {
	w.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		w.t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func (w *watched) github(change func(*fakegh.State)) {
	g := fakegh.Read(w.fake)
	change(&g)
	fakegh.Write(w.fake, g)
}

func (w *watched) on() {
	w.m.WatchOnce("", id, WatchOrder{Watch: watchID, On: true, Branch: w.branch, Message: "Changes from the watch",
		Until: w.m.opts.Now().Add(14 * 24 * time.Hour)})
}

func (w *watched) watch() *watchState {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if s := w.m.threads[id].state.Watch; s != nil {
		c := *s
		return &c
	}
	return nil
}

// look moves the clock past the next look, waits for it, and returns what it asked.
func (w *watched) look() []WatchClaim {
	w.t.Helper()
	w.quiet(id)
	w.later(watchIdle)
	w.m.LookWatches()
	w.until("looked", func() bool {
		w.m.mu.Lock()
		defer w.m.mu.Unlock()
		return !w.m.threads[id].looking
	})
	return w.m.Claims()
}

func (w *watched) claim(step, event string) {
	w.t.Helper()
	got := w.look()
	if want := []WatchClaim{{Thread: id, Watch: watchID, Step: step, Event: event}}; !slices.Equal(got, want) {
		w.t.Fatalf("claims %+v, want %+v (watch %+v, reports %+v)", got, want, w.watch(), w.m.Watches())
	}
}

func (w *watched) quietLook() {
	w.t.Helper()
	if got := w.look(); len(got) != 0 {
		w.t.Fatalf("claims %+v, want none", got)
	}
}

// turn allows the claimed turn, which does what text says, and waits for it.
func (w *watched) turn(text string) {
	w.t.Helper()
	before := w.turns()
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "turn", OK: true, Text: text, Model: "default", Mode: "accept-all"})
	w.waitTurns(id, before+1)
	w.quiet(id)
}

func (w *watched) turns() int {
	n := 0
	for _, e := range w.m.Pending() {
		if e.Thread == id && e.Entry.Kind == KindTurn {
			n++
		}
	}
	return n
}

// push allows the claimed push and waits for it.
func (w *watched) push() Ship {
	w.t.Helper()
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "push", OK: true})
	return w.shipped(id)
}

// newHead says GitHub now sees the branch's pushed commit, with these checks.
func (w *watched) newHead(checks string) {
	head := strings.TrimSpace(w.output(w.remote, "rev-parse", w.branch))
	w.github(func(g *fakegh.State) { g.Head, g.Checks = head, checks })
}

func (w *watched) stopped(reason string) {
	w.t.Helper()
	if w.watch() != nil {
		w.t.Fatalf("still watching, want stopped %q", reason)
	}
	got := w.m.Watches()
	if len(got) != 1 || got[0].Stopped != reason || got[0].Watch != watchID {
		w.t.Fatalf("reports %+v, want stopped %q", got, reason)
	}
}

func TestAWatchTurnsAFailureIntoOneTurnAndAPush(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit the failing checks")

	entries := w.waitTurns(id, 2)
	var prompt Entry
	for _, e := range entries {
		if e.Kind == KindPrompt {
			prompt = e
		}
	}
	if !prompt.Watch || prompt.Text != "edit the failing checks" || prompt.Mode != "accept-all" {
		t.Fatalf("prompt %+v", prompt)
	}
	w.claim("push", "")
	got := w.push()
	if got.Failure != nil || got.Unshipped {
		t.Fatalf("push: %+v", got)
	}
	if subject := w.output(w.remote, "log", "-1", "--format=%s", w.branch); strings.TrimSpace(subject) != "Changes from the watch" {
		t.Errorf("pushed %q", subject)
	}
	// The same commit and event never give a second turn, a restart of mima included.
	w.quietLook()
	w.m.Close()
	w.open()
	w.quietLook()
	if n := w.watch(); n == nil || n.Turns != 1 {
		t.Errorf("watch %+v", n)
	}
}

func TestAWatchWaitsWhileChecksRun(t *testing.T) {
	w := newWatch(t, pending)
	w.quietLook()
	w.m.mu.Lock()
	wait := w.m.threads[id].lookAt.Sub(w.m.opts.Now())
	w.m.mu.Unlock()
	if wait != watchRunning {
		t.Errorf("next look in %s", wait)
	}
	w.github(func(g *fakegh.State) { g.Checks = passed })
	w.quietLook()
	w.m.mu.Lock()
	wait = w.m.threads[id].lookAt.Sub(w.m.opts.Now())
	w.m.mu.Unlock()
	if wait != watchIdle {
		t.Errorf("next look in %s", wait)
	}
}

func TestAWatchAnswersAConflictOnce(t *testing.T) {
	w := newWatch(t, "")
	w.quietLook()
	w.github(func(g *fakegh.State) { g.Mergeable = "CONFLICTING" })
	w.claim("turn", "conflict")
	w.turn("reply")
	// Nothing changed, nothing to push, and the same commit's conflict is done with.
	w.quietLook()
	w.quietLook()
}

func TestAWatchStartsNothingWhileATurnRunsOrAMessageWaits(t *testing.T) {
	w := newWatch(t, failed)
	w.m.Send(id, "sleep", "default", "accept-all")
	w.later(watchIdle)
	w.m.LookWatches()
	if got := w.m.Claims(); len(got) != 0 {
		t.Fatalf("claims %+v while a turn runs", got)
	}
	w.m.Stop(id)
	if w.watch() != nil || len(w.m.Watches()) != 0 {
		t.Fatalf("a stop ends the watch without a word: %+v", w.m.Watches())
	}
}

func TestAWatchDoesNothingWithoutAYes(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "turn"})
	if w.turns() != 1 {
		t.Fatal("a turn started on a no")
	}
	// Asked again later, the event not being used up.
	w.claim("turn", "checks")
	// Turned off meanwhile: the yes that comes late starts nothing.
	w.m.WatchOnce("", id, WatchOrder{Watch: watchID})
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "turn", OK: true, Text: "edit", Model: "default", Mode: "ask"})
	w.quiet(id)
	if w.turns() != 1 {
		t.Fatal("a turn started on a stopped watch")
	}
}

func TestAStoppedWatchNeverPushes(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit")
	w.claim("push", "")
	before := w.output(w.remote, "rev-parse", w.branch)
	w.m.WatchOnce("", id, WatchOrder{Watch: watchID})
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "push", OK: true})
	w.quiet(id)
	if after := w.output(w.remote, "rev-parse", w.branch); after != before {
		t.Fatal("pushed after the stop")
	}
}

// The room's yes can cross its stop: a push already allowed is cut.
func TestAStopCutsAPushAlreadyAllowed(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit")
	w.claim("push", "")
	before := w.output(w.remote, "rev-parse", w.branch)
	// A hook holds the push, so that the stop comes while it runs.
	marks := filepath.ToSlash(t.TempDir())
	hooks := strings.TrimSpace(w.output(w.dir(), "rev-parse", "--path-format=absolute", "--git-path", "hooks"))
	script := "#!/bin/sh\ntouch '" + marks + "/held'\nwhile [ ! -f '" + marks + "/go' ]; do sleep 0.1; done\ntouch '" + marks + "/left'\n"
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(marks, name))
		return err == nil
	}
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "push", OK: true})
	w.until("held", func() bool { return there("held") })
	w.m.WatchOnce("", id, WatchOrder{Watch: watchID})
	w.quiet(id)
	if err := os.WriteFile(filepath.Join(marks, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Whatever of git outlived the cut has all it needs to push now.
	w.until("left", func() bool { return there("left") })
	time.Sleep(2 * time.Second)
	if after := w.output(w.remote, "rev-parse", w.branch); after != before {
		t.Fatal("pushed after the stop")
	}
	if w.watch() != nil || len(w.m.Watches()) != 0 {
		t.Fatalf("watch %+v, reports %+v", w.watch(), w.m.Watches())
	}
}

func TestAWatchStopsAfterThreeTurns(t *testing.T) {
	w := newWatch(t, failed)
	for turn := range 3 {
		w.claim("turn", "checks")
		w.turn("edit")
		w.claim("push", "")
		if got := w.push(); got.Failure != nil {
			t.Fatalf("turn %d: %+v", turn, got)
		}
		w.newHead(failed)
	}
	w.quietLook()
	w.stopped("limit")
}

func TestAWatchStopsAfterThreeTurnsThatChangedNothing(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit")
	w.claim("push", "")
	w.push()
	w.newHead(failed)
	w.claim("turn", "checks")
	w.turn("edit")
	w.claim("push", "")
	w.push()
	w.newHead(failed)
	w.claim("turn", "checks")
	w.turn("reply")
	w.quietLook()
	w.stopped("limit")
}

// twice plays two watch turns whose pushes leave the checks failing: the next turn is the watch's last.
func (w *watched) twice() {
	w.t.Helper()
	for turn := range watchTurns - 1 {
		w.claim("turn", "checks")
		w.turn("edit")
		w.claim("push", "")
		if got := w.push(); got.Failure != nil {
			w.t.Fatalf("turn %d: %+v", turn, got)
		}
		w.newHead(failed)
	}
}

// die starts the claimed turn and stops mima while it runs, then starts mima again.
func (w *watched) die() {
	w.t.Helper()
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "turn", OK: true, Text: "sleep", Model: "default", Mode: "accept-all"})
	w.m.Close()
	w.open()
}

func TestAWatchStopsWhenItsLastTurnFails(t *testing.T) {
	w := newWatch(t, failed)
	w.twice()
	w.claim("turn", "checks")
	w.turn("fail")
	w.stopped("limit")
}

func TestAWatchStopsWhenMimaDiesInItsLastTurn(t *testing.T) {
	w := newWatch(t, failed)
	w.twice()
	w.claim("turn", "checks")
	w.die()
	w.stopped("limit")
}

func TestAWatchGoesOnWhenMimaDiesInAnEarlierTurn(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.die()
	if n := w.watch(); n == nil || n.Push || n.Turns != 1 {
		t.Fatalf("watch %+v", n)
	}
}

// The third push's checks may still pass: the owner's own failed turn says nothing of them.
func TestTheOwnersFailedTurnLeavesTheWatchOn(t *testing.T) {
	for name, end := range map[string]func(*watched){
		"failed": func(w *watched) {
			before := w.turns()
			w.m.Send(id, "fail", "default", "accept-all")
			w.waitTurns(id, before+1)
			w.quiet(id)
		},
		"ended with mima": func(w *watched) {
			w.m.Send(id, "sleep", "default", "accept-all")
			w.m.Close()
			w.open()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t, failed)
			w.twice()
			w.claim("turn", "checks")
			w.turn("edit")
			w.claim("push", "")
			w.push()
			end(w)
			if n := w.watch(); n == nil || n.Turns != watchTurns {
				t.Fatalf("watch %+v, reports %+v", n, w.m.Watches())
			}
		})
	}
}

func TestChecksThatPassStartTheCountAgain(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit")
	w.claim("push", "")
	w.push()
	w.newHead(passed)
	w.quietLook()
	if n := w.watch(); n == nil || n.Turns != 0 {
		t.Errorf("watch %+v", n)
	}
}

func TestAWatchStopsWithItsPullRequest(t *testing.T) {
	for state, reason := range map[string]string{"MERGED": "merged", "CLOSED": "closed"} {
		t.Run(reason, func(t *testing.T) {
			w := newWatch(t, failed)
			w.github(func(g *fakegh.State) { g.State = state })
			w.quietLook()
			w.stopped(reason)
		})
	}
}

func TestAWatchStopsAfterFourteenDays(t *testing.T) {
	w := newWatch(t, passed)
	w.later(14 * 24 * time.Hour)
	w.m.LookWatches()
	w.stopped("expired")
}

func TestAWatchStopsWithoutGh(t *testing.T) {
	t.Run("signed out", func(t *testing.T) {
		w := newWatch(t, failed)
		w.github(func(g *fakegh.State) { g.Mode = "signed-out" })
		w.quietLook()
		w.stopped("gh-signed-out")
	})
	t.Run("missing", func(t *testing.T) {
		w := newWatch(t, failed)
		t.Setenv("MIMA_FAKE_GH", "")
		w.quietLook()
		w.stopped("gh-missing")
	})
}

func TestARateLimitWaitsForTheNextLook(t *testing.T) {
	w := newWatch(t, failed)
	w.github(func(g *fakegh.State) { g.Mode = "rate-limited" })
	w.quietLook()
	if w.watch() == nil || len(w.m.Watches()) != 0 {
		t.Fatalf("reports %+v", w.m.Watches())
	}
	w.github(func(g *fakegh.State) { g.Mode = "" })
	w.claim("turn", "checks")
}

func TestAWatchStopsOnceItsWorktreeIsElsewhere(t *testing.T) {
	w := newWatch(t, failed)
	w.output(w.dir(), "switch", "-q", "-c", "other")
	w.quietLook()
	w.stopped("lost")
}

func TestARefusedPushStopsTheWatch(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("edit")
	// The remote moved on: a push that would need force is refused.
	other := filepath.ToSlash(t.TempDir())
	w.git(other, "clone", "-q", w.remote, "copy")
	copyDir := filepath.Join(other, "copy")
	w.git(copyDir, "switch", "-q", w.branch)
	if err := os.WriteFile(filepath.Join(copyDir, "theirs.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.git(copyDir, "add", "-A")
	w.git(copyDir, "-c", "user.name=o", "-c", "user.email=o@o", "commit", "-qm", "theirs")
	w.git(copyDir, "push", "-q", "origin", w.branch)
	before := w.output(w.remote, "rev-parse", w.branch)
	w.claim("push", "")
	if got := w.push(); got.Failure == nil || got.Failure.Code != "push-rejected" {
		t.Fatalf("push: %+v", got)
	}
	w.stopped("push-failed")
	if after := w.output(w.remote, "rev-parse", w.branch); after != before {
		t.Fatal("the push was forced")
	}
}

func TestAFailedTurnPushesNothing(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.turn("fail")
	w.quietLook()
	if n := w.watch(); n == nil || n.Push {
		t.Errorf("watch %+v", n)
	}
}

func TestAWatchEndsWithItsThreadsRestPlanAndDriving(t *testing.T) {
	for name, end := range map[string]func(*watched){
		"archived":     func(w *watched) { w.m.Rest(id, false) },
		"plan":         func(w *watched) { w.m.Mode(id, "plan") },
		"a plan asked": func(w *watched) { w.m.Send(id, "reply", "default", "plan") },
		"driving off":  func(w *watched) { w.m.StopAll() },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t, passed)
			end(w)
			if w.watch() != nil || len(w.m.Watches()) != 0 {
				t.Fatalf("watch %+v, reports %+v", w.watch(), w.m.Watches())
			}
		})
	}
}

func TestAWatchCountsOthersNewCommentsOnly(t *testing.T) {
	w := newWatch(t, passed)
	now := w.m.opts.Now()
	at := func(after time.Duration) string { return now.Add(after).Format(time.RFC3339) }
	w.github(func(g *fakegh.State) {
		g.Comments = []fakegh.Comment{
			{Author: "reviewer", At: at(-time.Hour), Body: "old"},
			{Author: "reviewer", At: at(time.Minute), Body: "new"},
			{Author: "me", At: at(time.Minute), Body: "mine"},
			{Author: "reviewer", At: at(time.Minute), Review: true, Body: "A word."},
			{Author: "reviewer", At: at(time.Minute), Review: true},
		}
	})
	w.quietLook()
	got := w.m.Watches()
	if len(got) != 1 || got[0].Comments != 2 || got[0].Stopped != "" {
		t.Fatalf("reports %+v", got)
	}
	w.m.AckWatch(id, got[0].Rev)
	w.quietLook()
	if got := w.m.Watches(); len(got) != 0 {
		t.Fatalf("counted twice: %+v", got)
	}
	if w.turns() != 1 {
		t.Fatal("a comment started a turn")
	}
}

// The room refuses a report over the contract's bound (packages/protocol MAX_WATCH_COMMENTS), so every one is under it.
func TestAWatchReportsNoMoreCommentsThanTheContractTakes(t *testing.T) {
	w := newWatch(t, passed)
	now := w.m.opts.Now()
	more := func(after time.Duration) {
		w.github(func(g *fakegh.State) {
			for range 600 {
				g.Comments = append(g.Comments, fakegh.Comment{Author: "reviewer", At: now.Add(after).Format(time.RFC3339)})
			}
		})
		w.quietLook()
	}
	said := func(stopped string) {
		t.Helper()
		if got := w.m.Watches(); len(got) != 1 || got[0].Comments != 1_000 || got[0].Stopped != stopped {
			t.Fatalf("reports %+v", got)
		}
	}
	more(time.Minute)
	more(2 * time.Minute)
	said("")
	w.github(func(g *fakegh.State) { g.State = "MERGED" })
	w.quietLook()
	said("merged")
}

func TestAWatchIsSaidAgainOnANewConnection(t *testing.T) {
	w := newWatch(t, passed)
	w.m.Reconnected()
	got := w.m.Watches()
	if len(got) != 1 || got[0].Stopped != "" || got[0].Watch != watchID {
		t.Fatalf("reports %+v", got)
	}
}

func TestAWatchOnAThreadItDoesNotHaveSaysSo(t *testing.T) {
	s := newSetup(t)
	s.m.WatchOnce("", otherID, WatchOrder{Watch: watchID, On: true, Branch: "mimamori/x", Message: "m", Until: s.m.opts.Now().Add(time.Hour)})
	got := s.m.Watches()
	if len(got) != 1 || got[0].Stopped != "lost" {
		t.Fatalf("reports %+v", got)
	}
}
