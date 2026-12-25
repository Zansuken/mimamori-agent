package drive

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Going back in a thread that has helpers, or is one (decisions 0113 and 0116).

// newRemembering is a lead whose agent, and whose helpers', remember, after a first turn.
func newRemembering(t *testing.T) *led {
	t.Helper()
	l := &led{newSetup(t).remembers(AgentClaude)}
	l.repo()
	l.m.Start(id, "~/code/api", true, "do know PLUM", "default", "accept-all")
	l.turned(1)
	return l
}

func (l *led) idle(thread string) {
	l.t.Helper()
	l.until(thread+" to be idle", func() bool { return !l.busy(thread) })
	l.quiet(thread)
}

func (l *led) returns(thread string, to int, prompt string) {
	l.m.At("").RewindOnce(newUUID(), thread, to, false, prompt, "default", "accept-all")
}

func TestALeadGoesBack(t *testing.T) {
	l := newRemembering(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "do write helper.txt one", "accept-all")
	l.idle(otherID)
	l.done()
	l.quiet(id)
	helper, head := l.state(otherID), l.git(l.tree(otherID), "rev-parse", "HEAD")
	if len(l.state(id).Results) != 1 {
		t.Fatalf("results %+v", l.state(id).Results)
	}

	// Its helper's thread, branch and folder stay, and the result it has not had still waits.
	l.returns(id, 3, "do know OAK")
	entries := l.turned(3)
	if got := knows(entries); got != "do know PLUM|do know OAK" {
		t.Errorf("it remembers %q: %+v", got, entries)
	}
	if slices.ContainsFunc(entries, func(e Entry) bool { return e.From == FromHelper }) {
		t.Errorf("a result was told by going back: %+v", entries)
	}
	if got := l.state(id).Results; len(got) != 1 || got[0] != *helper.Last {
		t.Errorf("results %+v", got)
	}
	if now := l.state(otherID); now.Session != helper.Session || now.Next != helper.Next || now.Lead != id || *now.Last != *helper.Last {
		t.Errorf("the helper changed: %+v", now)
	}
	if now := l.git(l.tree(otherID), "rev-parse", "HEAD"); now != head {
		t.Error("the helper's branch moved")
	}
	if _, err := os.Stat(filepath.Join(l.tree(otherID), "helper.txt")); err != nil {
		t.Error("the helper's file is gone")
	}

	// Then it is told, once. That turn is no owner's message: nothing goes back to it, and what went before is not undone.
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	entries = l.turned(4)
	told := slices.IndexFunc(entries, func(e Entry) bool { return e.From == FromHelper })
	if told < 0 || len(l.state(id).Results) != 0 {
		t.Fatalf("the result was not told: %+v", entries)
	}
	if last := entries[len(entries)-1]; last.Back != "" {
		t.Errorf("the turn on a result can be gone back to: %+v", last)
	}
	l.undoes(6)
	l.quiet(id)
	l.returns(id, told, "do know FIG")
	entries = l.turned(5)
	if got := rewinds(entries); len(got) != 3 || why(got[1]) != backTooLate || why(got[2]) != backNoPlace {
		t.Errorf("rewinds %+v", got)
	}
}

func TestNoGoingBackWhileHelped(t *testing.T) {
	l := newRemembering(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "sleep", "accept-all")
	l.done()
	l.quiet(id)
	l.returns(id, 3, "do know OAK")
	entries := l.turned(3)
	if got := rewinds(entries); len(got) != 1 || why(got[0]) != backHelped || why(entries[len(entries)-1]) != notBack {
		t.Errorf("entries %+v", entries)
	}
	if !l.busy(otherID) {
		t.Error("its helper was stopped")
	}
	l.m.Stop(otherID)
	l.idle(otherID)

	// One that starts while its lead goes back is seen right before anything moves.
	l.m.mu.Lock()
	lead := l.m.threads[id]
	l.m.mu.Unlock()
	lead.tree.Lock()
	l.returns(id, 3, "do know OAK")
	l.m.Send(otherID, "sleep", "default", "accept-all")
	lead.tree.Unlock()
	entries = l.turned(4)
	if got := rewinds(entries); len(got) != 2 || why(got[1]) != backHelped {
		t.Errorf("rewinds %+v", got)
	}
	l.m.Stop(otherID)
	l.idle(otherID)

	l.returns(id, 3, "do know OAK")
	entries = l.turned(5)
	went := len(entries) - 4
	if entries[went].Kind != KindRewind || entries[went].Error != nil {
		t.Fatalf("it did not go back: %+v", entries)
	}
	l.m.Send(otherID, "sleep", "default", "accept-all")
	l.undoes(went)
	l.quiet(id)
	entries = l.turned(5)
	if e := entries[len(entries)-1]; e.Kind != KindRewind || !e.Undo || why(e) != backHelped {
		t.Errorf("the undo says %+v", e)
	}
	l.m.Stop(otherID)
	l.idle(otherID)
}

func TestAHelperGoesBack(t *testing.T) {
	l := newRemembering(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "do know ELM", "accept-all")
	l.idle(otherID)
	l.done()
	l.quiet(id)
	l.m.Send(otherID, "do know ASH", "default", "accept-all")
	l.waitTurns(otherID, 2)
	l.idle(otherID)
	reply := func() string { return l.state(otherID).Last.Reply }
	waits := func() string {
		if got := l.state(id).Results; len(got) == 1 {
			return got[0].Reply
		}
		return ""
	}
	if waits() != "do know ELM|do know ASH" {
		t.Fatalf("its lead waits to hear %q", waits())
	}

	// Its lead has not had its result yet: it will have the one that holds now.
	l.returns(otherID, 3, "do know YEW")
	l.waitTurns(otherID, 3)
	l.idle(otherID)
	if reply() != "do know ELM|do know YEW" || waits() != reply() {
		t.Errorf("it says %q, its lead waits to hear %q", reply(), waits())
	}
	l.m.UndoOnce(newUUID(), otherID, 6)
	l.idle(otherID)
	if reply() != "do know ELM|do know ASH" || waits() != reply() {
		t.Errorf("undone, it says %q, its lead waits to hear %q", reply(), waits())
	}

	// Once told, the lead is not woken by it.
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	l.turned(3)
	l.returns(otherID, 3, "do know FIR")
	entries := l.waitTurns(otherID, 4)
	l.idle(otherID)
	if got := knows(entries); got != "do know ELM|do know FIR" {
		t.Errorf("it remembers %q", got)
	}
	l.m.UndoOnce(newUUID(), otherID, 11)
	l.idle(otherID)
	// Nor by one that did not go back: its lead wrote its first message.
	l.returns(otherID, 0, "do know BAY")
	entries = l.waitTurns(otherID, 5)
	l.idle(otherID)
	if got := rewinds(entries); why(got[len(got)-1]) != backNoPlace {
		t.Errorf("rewinds %+v", got)
	}
	if got := l.claims(); len(got) != 0 || waits() != "" {
		t.Errorf("its lead is woken: %+v", got)
	}
	// Its owner's next message counts again.
	l.m.Send(otherID, "do know IVY", "default", "accept-all")
	l.waitTurns(otherID, 6)
	l.idle(otherID)
	if waits() != "do know ELM|do know ASH|do know IVY" {
		t.Errorf("then its lead waits to hear %q", waits())
	}
}
