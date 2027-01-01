package drive

import (
	"fmt"
	"testing"
	"time"
)

// A thread that resumes at each reset (MIM-241, decision 0115 as amended): the room plans each one with the order mima
// knows. What mima has to hold: several resets in a row, a restart between, the entries the room tells a limit that came
// back at once by, helpers in the order they stopped, and a lead that is not woken by what is only waiting.

// between is how many entries the thread's last turn has between its message and its end.
func (s *setup) between(thread string) int {
	s.t.Helper()
	n := 0
	for _, e := range s.m.Pending() {
		if e.Thread != thread {
			continue
		}
		switch e.Entry.Kind {
		case KindPrompt:
			n = 0
		case KindTurn:
		default:
			n++
		}
	}
	return n
}

// resetsNext makes the fakes say that their next limit resets then.
func (s *setup) resetsNext(t *testing.T, at time.Time) {
	t.Setenv("MIMA_FAKE_RESETS", fmt.Sprint(at.Unix()))
}

func TestThreeResetsAndARestart(t *testing.T) {
	s := newSetup(t)
	reset := resetsAt
	s.limit(id, orderID)
	orders := []string{orderID, orderTwo, watchID}
	for i, order := range orders {
		s.at(reset.Add(30 * time.Second))
		s.askedFor()
		if i == 1 {
			// The daemon ends while it waits, and is back after the reset.
			s.m.Close()
			s.at(reset.Add(2 * time.Hour))
			s.open()
			s.quiet(id)
		}
		s.at(maxTime(s.m.opts.Now(), reset.Add(resumeAfter)))
		s.askedFor(order)
		reset = s.m.opts.Now().Add(5 * time.Hour).Truncate(time.Second)
		s.resetsNext(t, reset)
		s.allow(id, order, "limit-late")
		s.waitTurns(id, i+2)
		s.quiet(id)
		if n := s.between(id); n == 0 {
			t.Error("a turn that did some work shows none: the room would take it for a limit that came back at once")
		}
		if got := s.limitOf(id); got == nil || got.Order != "" || got.Resets != reset.UnixMilli() {
			t.Fatalf("after resume %d: limit %+v, want the reset %v and no order", i+1, got, reset)
		}
		if i+1 < len(orders) {
			s.plan(id, orders[i+1])
		}
	}
	// The room plans no fourth: nothing starts, however long it waits.
	s.at(reset.Add(time.Hour))
	s.askedFor()
	s.prompted(id, "limit", "resumed: limit-late", "resumed: limit-late", "resumed: limit-late")
	if n := len(s.calls()); n != 4 {
		t.Errorf("%d runs, want 4", n)
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// What the room tells a limit that came back at once by: nothing between the resumed message and its turn's end.
func TestALimitBackAtOnceShowsNoWork(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.resetsNext(t, resetsAt.Add(5*time.Hour))
	s.allow(id, orderID, "limit")
	s.waitTurns(id, 2)
	s.quiet(id)
	if n := s.between(id); n != 0 {
		t.Errorf("%d entries between the message and the end of a turn that did nothing", n)
	}
}

// A lead whose helpers are all limited: it hears of none of it while their resumes are planned, they go in the order they
// stopped, one after the other, and each gives it one result, its resumed turn's.
func TestALeadWaitsForHelpersThatAreAllLimited(t *testing.T) {
	l := newLed(t)
	l.m.Orders(true)
	key := l.works("accept-all")
	helpers := []string{otherID, thirdID}
	orders := []string{orderTwo, orderID}
	for i, h := range helpers {
		l.starts(key, h, i+1, "claude-code", "limit", "accept-all")
		l.waitTurns(h, 1)
		l.quiet(h)
		for _, r := range l.m.Limits() {
			l.m.AckLimit(r.Thread, r.Rev, "wait")
		}
		l.plan(h, orders[i])
		l.later(time.Minute)
	}
	l.m.Stop(id)
	l.quiet(id)
	l.at(resetsAt.Add(30 * time.Second))
	l.m.LookHelpers()
	if r := l.state(id).Results; len(r) != 0 {
		t.Fatalf("the lead was told of a helper that only waits: %+v", r)
	}
	l.at(resetsAt.Add(resumeAfter))
	for i, h := range helpers {
		l.askedFor(orders[i])
		l.m.AllowResume(h, ResumeGo{Order: orders[i], OK: true, Text: "reply", Model: "default", Mode: "accept-all"})
		l.waitTurns(h, 2)
		l.quiet(h)
		l.until("its result", func() bool { return len(l.state(id).Results) == i+1 })
		if r := l.state(id).Results[i]; r.Status != StatusDone {
			t.Errorf("result %+v", r)
		}
	}
}
