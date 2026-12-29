package drive

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The resume at a plan's reset (MIM-152) beside helper threads (MIM-135) and the watch (MIM-137): one turn at a time,
// each under the limits of its own thread.

func (l *led) resumes(thread, order, text, mode string) {
	l.m.AllowResume(thread, ResumeGo{Order: order, OK: true, Text: text, Model: "default", Mode: mode})
}

func (l *led) promptsOf(thread string) []Entry {
	var all []Entry
	for _, e := range l.m.Pending() {
		if e.Thread == thread && e.Entry.Kind == KindPrompt {
			all = append(all, e.Entry)
		}
	}
	return all
}

// A helper's limit reaches its lead as a turn that ended, with no word of the limit. Its resume holds the lead's mode, and
// its end wakes the lead as any other.
func TestLimitedHelper(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	// With no order of agents (MIM-246), the room's ack says nothing follows the limit: the lead hears of it then.
	l.m.AckLimit(otherID, l.m.Limits()[0].Rev, "")
	r := l.state(id).Results
	if len(r) != 1 || r[0].Status != StatusFailed || r[0].Error != noResultError || r[0].Reply != "" {
		t.Fatalf("results %+v", r)
	}
	l.plan(otherID, orderID)

	// Its lead can't write to it meanwhile: that would end the resume its owner planned.
	done := l.call(key, HelperCall{Action: "message", Helper: 1, Text: "reply"})
	if l.m.At("").SendAsked("", otherID, l.asked().Ask, "reply", "default", "accept-all") {
		t.Error("a message was taken by a helper that waits for its reset")
	}
	if got := reply(t, done); !got.Failed || got.Text != notNow || strings.Contains(got.Text, "limit") || strings.Contains(got.Text, "reset") {
		t.Errorf("reply %+v", got)
	}

	l.m.Mode(id, "ask")
	l.at(resetsAt.Add(resumeAfter))
	l.askedFor(orderID)
	l.resumes(otherID, orderID, "slow go", "accept-all")
	l.waitTurns(otherID, 2)
	l.quiet(otherID)
	if p := l.promptsOf(otherID); len(p) != 2 || !p[1].Resume || p[1].Mode != "ask" {
		t.Errorf("prompts %+v", p)
	}
	if r := l.state(id).Results; len(r) != 1 || r[0].Status != StatusDone {
		t.Errorf("results %+v", r)
	}
	l.m.Stop(id)
}

// What its lead wrote stays its lead's over the limit.
func TestLimitedHelperQueue(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit-paused", "accept-all")
	l.waitFor(otherID, KindTool)
	done := l.call(key, HelperCall{Action: "message", Helper: 1, Text: "slow later"})
	if !l.m.At("").SendAsked(msgA, otherID, l.asked().Ask, "slow later", "default", "accept-all") {
		t.Fatal("the message was not taken")
	}
	reply(t, done)
	if err := os.WriteFile(os.Getenv("MIMA_FAKE_CLAUDE")+".end", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	l.plan(otherID, orderID)
	l.at(resetsAt.Add(resumeAfter))
	l.askedFor(orderID)
	l.resumes(otherID, orderID, continues, "accept-all")
	l.waitTurns(otherID, 2)
	if p := l.promptsOf(otherID); len(p) != 2 || p[1].Text != "slow later" || p[1].From != FromLead || !p[1].Resume {
		t.Errorf("prompts %+v", p)
	}
	l.m.Stop(id)
}

// Three helpers at once, a resumed one included: it waits for a place, whatever the room said.
func TestCrowdedResume(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	l.plan(otherID, orderID)
	l.starts(key, thirdID, 2, "claude-code", "sleep", "accept-all")
	l.starts(key, fourthID, 3, "claude-code", "sleep", "accept-all")
	l.at(resetsAt.Add(resumeAfter))
	l.askedFor(orderID)
	const fifth = "3e4f5a6b-7c8d-4e9f-8a1b-2c3d4e5f6a7b"
	l.starts(key, fifth, 4, "claude-code", "sleep", "accept-all")
	l.resumes(otherID, orderID, "slow go", "accept-all")
	if l.busy(otherID) {
		t.Fatal("a fourth helper at once")
	}
	l.later(2 * claimLost)
	l.askedFor()
	l.m.Stop(fifth)
	l.quiet(fifth)
	l.askedFor(orderID)
	l.resumes(otherID, orderID, "slow go", "accept-all")
	l.waitTurns(otherID, 2)
	l.m.Stop(id)
	for _, thread := range []string{id, thirdID, fourthID} {
		l.quiet(thread)
	}
}

// A lead at its limit is not woken: its helpers' results wait for the reset, and for the resume its owner planned.
func TestLimitedLead(t *testing.T) {
	for name, planned := range map[string]bool{"planned": true, "not": false} {
		t.Run(name, func(t *testing.T) {
			l := newLed(t)
			key := l.works("accept-all")
			l.starts(key, otherID, 1, "claude-code", "reply", "accept-all")
			l.waitTurns(otherID, 1)
			l.until("a result", func() bool { return len(l.state(id).Results) == 1 })
			l.done()
			l.m.Send(id, "limit", "default", "accept-all")
			l.until("the limit", func() bool { return l.state(id).Limit != nil })
			l.quiet(id)
			if got := l.claims(); len(got) != 0 {
				t.Fatalf("claims %+v at the limit", got)
			}
			if planned {
				l.plan(id, orderID)
			}
			l.at(resetsAt.Add(resumeAfter))
			got := l.claims()
			if !planned {
				if len(got) != 1 {
					t.Errorf("claims %+v after the reset", got)
				}
				return
			}
			if len(got) != 0 {
				t.Fatalf("claims %+v before the resume", got)
			}
			l.askedFor(orderID)
			l.m.AllowResume(id, ResumeGo{Order: orderID, OK: true, Text: "slow go", Model: "default", Mode: "accept-all", Helpers: true})
			if got := l.claims(); len(got) != 0 {
				t.Errorf("claims %+v while it runs", got)
			}
			l.quiet(id)
			if got := l.claims(); len(got) != 1 {
				t.Errorf("claims %+v once it resumed", got)
			}
			calls := l.calls()
			if ourServer.FindString(strings.Join(calls[len(calls)-1].Args, " ")) == "" {
				t.Error("the resumed lead was not given its tools")
			}
		})
	}
}

// Whether a kept message's agent may ask for helpers is its owner's choice when it runs, not when it was written.
func TestKeptHelpers(t *testing.T) {
	for name, on := range map[string]bool{"off since": false, "on since": true} {
		t.Run(name, func(t *testing.T) {
			l := newLed(t)
			l.works("accept-all")
			l.done()
			l.m.At("").Helping(!on).SendOnce("", id, "limit-paused", "default", "accept-all")
			l.waitFor(id, KindTool)
			l.m.At("").Helping(!on).SendOnce(msgA, id, "slow kept", "default", "accept-all")
			if err := os.WriteFile(os.Getenv("MIMA_FAKE_CLAUDE")+".end", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			l.until("the limit", func() bool { return l.state(id).Limit != nil })
			l.quiet(id)
			l.plan(id, orderID)
			l.at(resetsAt.Add(resumeAfter))
			l.askedFor(orderID)
			l.m.AllowResume(id, ResumeGo{Order: orderID, OK: true, Text: continues, Model: "default", Mode: "accept-all", Helpers: on})
			l.quiet(id)
			calls := l.calls()
			if got := ourServer.FindString(strings.Join(calls[len(calls)-1].Args, " ")) != ""; got != on {
				t.Errorf("the kept message was given the tools: %v", got)
			}
			if p := l.promptsOf(id); p[len(p)-1].Text != "slow kept" {
				t.Errorf("prompts %+v", p)
			}
		})
	}
}

// The watch pushes after a resume as after the turn it goes on with: not when its owner did not start that one.
func TestWatchResume(t *testing.T) {
	for name, from := range map[string]string{"owner": "", "helper": FromHelper} {
		t.Run(name, func(t *testing.T) {
			w := newWatch(t, passed)
			l := &led{w.setup}
			w.quietLook()
			before := w.turns()
			w.m.mu.Lock()
			w.m.begin(w.m.threads[id], message{text: "limit", model: "default", mode: "accept-all", from: from})
			w.m.mu.Unlock()
			w.waitTurns(id, before+1)
			w.quiet(id)
			w.plan(id, orderID)
			w.quietLook()
			w.at(resetsAt.Add(resumeAfter))
			w.askedFor(orderID)
			l.resumes(id, orderID, "edit", "accept-all")
			w.waitTurns(id, before+2)
			w.quiet(id)
			w.later(time.Hour)
			if from == "" {
				w.claim("push", "")
			} else {
				w.quietLook()
			}
		})
	}
}
