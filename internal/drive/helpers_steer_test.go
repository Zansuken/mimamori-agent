package drive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Helper threads and the messages sent into a running turn (MIM-135 with MIM-151, decisions 0113 and 0114).

// held reads a thread under the lock.
func (l *led) held(name string, read func(*thread)) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	read(l.m.threads[name])
}

// A message on its way into the turn of a helper that can't change its mode before the end: its lead gets stricter, so
// it does not go in, and runs next no looser than its lead.
func TestSteerUnderLead(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	release := l.slowImage()
	codexRecord := filepath.Join(t.TempDir(), "codex.jsonl")
	t.Setenv("MIMA_FAKE_CODEX", codexRecord)
	l.m.opts.Codex = os.Executable
	l.starts(key, otherID, 1, AgentCodex, "paused", "accept-all")
	l.waitFor(otherID, KindTool)
	l.m.At("").SteerOnce(msgA, otherID, "reply later", "default", "accept-all", png)
	until(l.record + ".downloading")

	l.m.Mode(id, "ask")
	l.held(otherID, func(h *thread) {
		if len(h.sending) != 1 || h.sending[0].msg.mode != "ask" {
			t.Errorf("on its way: %+v", h.sending)
		}
	})
	release(nil)
	l.until("the message off its way", func() (off bool) {
		l.held(otherID, func(h *thread) { off = len(h.sending) == 0 })
		return off
	})
	if err := os.WriteFile(codexRecord+".end", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	entries := l.waitTurns(otherID, 2)
	ranNext(t, entries)
	for _, e := range entries {
		if e.Message == msgA && (e.Mode != "ask" || e.From != "") {
			t.Errorf("ran %+v", e)
		}
	}
	l.m.Stop(id)
}

// The owner's "Send now" to a lead changes nothing for its helpers; its mode does.
func TestSteerALead(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "sleep", "accept-all")
	l.until("the helper's process", func() (on bool) {
		l.held(otherID, func(h *thread) { on = h.cmd != nil })
		return on
	})
	mode := func() (got string) {
		l.held(otherID, func(h *thread) { got = h.mode })
		return got
	}
	l.m.At("").Helping(true).SteerOnce(msgA, id, "not that file", "default", "ask")
	if got := mode(); got != "accept-all" || !l.busy(otherID) {
		t.Errorf("the helper went to %s", got)
	}
	l.m.At("").Under(&Rules{Mode: "accept-all"}).NowOnce(cmdN, id, msgB)
	if got := mode(); got != "accept-all" {
		t.Errorf("the helper went to %s", got)
	}
	l.m.Mode(id, "ask")
	if got := mode(); got != "ask" {
		t.Errorf("the helper stays in %s", got)
	}
	l.m.Stop(id)
}

// A lead's message waits for the end of its helper's turn: nothing puts it into the running one.
func TestALeadsMessageWaits(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "waits", "accept-all")
	l.waitFor(otherID, KindTool)
	done := l.call(key, HelperCall{Action: "message", Helper: 1, Text: "reply again"})
	if !l.m.At("").SendAsked(msgA, otherID, l.asked().Ask, "reply again", "default", "accept-all") {
		t.Fatal("not taken")
	}
	reply(t, done)
	l.m.NowOnce(cmdN, otherID, msgA)
	l.held(otherID, func(h *thread) {
		if len(h.sending) != 0 || len(h.queue) != 1 || h.queue[0].now != 0 || h.queue[0].from != FromLead {
			t.Errorf("queue %+v, sending %+v", h.queue, h.sending)
		}
	})
	l.m.Stop(id)
}

// While results wait, the owner's "Send now" goes first, and the lead is told once nothing runs nor waits.
func TestSteerBeforeResults(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "reply", "accept-all")
	l.waitTurns(otherID, 1)
	l.until("a result", func() bool { return len(l.state(id).Results) == 1 })
	l.done()
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	l.m.At("").Helping(true).SteerOnce(msgA, id, "slow", "default", "accept-all")
	// The room's yes to the claim made before it comes too late.
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	if got := l.claims(); len(got) != 0 {
		t.Errorf("claims %+v while it runs", got)
	}
	l.until("the owner's turn", func() bool { return !l.busy(id) })
	var last Entry
	for _, e := range l.waitTurns(id, 3) {
		if e.Kind == KindPrompt {
			last = e
		}
	}
	if last.Text != "slow" || last.From != "" || last.Message != "" && last.Message != msgA {
		t.Errorf("ran %+v", last)
	}

	// A message on its way counts as one that waits, before the claim and at the room's answer to it.
	onItsWay := func(on bool) {
		l.held(id, func(h *thread) {
			if h.sending = nil; on {
				h.sending = []*steering{{}}
			}
		})
	}
	l.held(id, func(h *thread) { h.wakeClaim = nil })
	onItsWay(true)
	if got := l.claims(); len(got) != 0 {
		t.Errorf("claims %+v while a message is on its way", got)
	}
	onItsWay(false)
	claims = l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	onItsWay(true)
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	if l.busy(id) {
		t.Error("woken while a message is on its way")
	}
	onItsWay(false)
	l.until("idle", func() bool { return !l.busy(id) })
	if len(l.state(id).Results) != 1 {
		t.Errorf("results %+v", l.state(id).Results)
	}
}

// A message nobody can tell the fate of is written after the helper's last words: they are still what its lead reads.
func TestReplyAfterUnsure(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "waits", "accept-all")
	l.waitFor(otherID, KindTool)
	l.m.At("").SteerOnce(msgA, otherID, "not that file", "default", "accept-all")
	l.waitFor(otherID, KindText)
	l.held(otherID, func(h *thread) { go killTree(h.cmd, h.done) })
	entries := l.waitTurns(otherID, 1)
	if !strings.Contains(shape(entries), "prompt:unsure(not that file)") {
		t.Fatalf("entries %s", shape(entries))
	}
	l.until("a result", func() bool { return len(l.state(id).Results) == 1 })
	if r := l.state(id).Results[0]; r.Reply != "Read." {
		t.Errorf("result %+v", r)
	}
	l.m.Stop(id)
}
