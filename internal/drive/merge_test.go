package drive

import (
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

// opened ships the thread, then has its machine read the pull request's merge state.
func (s *setup) opened() Ship {
	s.t.Helper()
	got := s.ship(order)
	if got.Pull == nil {
		s.t.Fatalf("no pull %+v", got.Failure)
	}
	s.until("merge state read", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return s.m.threads[id].state.Ship.Pull.Head != ""
	})
	s.quiet(id)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return *s.m.threads[id].state.Ship
}

// look is the thread's page asking again: a whole report, the pull request read with it.
func (s *setup) look() *ShipMerge {
	s.t.Helper()
	s.quiet(id)
	s.m.mu.Lock()
	s.m.threads[id].comparedAt = time.Time{}
	s.m.mu.Unlock()
	s.m.Look(id)
	s.quiet(id)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.threads[id].state.Ship.Merge
}

func newHead(fake, letter string) {
	st := fakegh.Read(fake)
	st.Head = strings.Repeat(letter, 40)
	fakegh.Write(fake, st)
}

// The reason stays through the report that follows it and a later look, until the pull request changes after it.
func TestAMergeFailureStaysUntilThePullRequestChanges(t *testing.T) {
	s, _, fake := newShip(t)
	o := s.mergeOrder()
	newHead(fake, "c")
	s.merge("", o, s.m.opts.Now())
	for range 2 {
		if merge := s.look(); merge == nil || merge.Failure == nil || !strings.Contains(merge.Failure.Detail, "newer commit") {
			t.Fatalf("the reason is gone: %+v", merge)
		}
	}
	newHead(fake, "d")
	if merge := s.look(); merge != nil {
		t.Errorf("a later commit leaves it: %+v", merge.Failure)
	}
}

// fullHead gives the fake pull request the hash the order names.
func (s *setup) mergeOrder() MergeOrder {
	s.t.Helper()
	p := s.opened().Pull
	return MergeOrder{Number: p.Number, Head: p.Head, Into: p.Into, Method: p.Methods[0]}
}

func (s *setup) merge(command string, o MergeOrder, at time.Time) Ship {
	s.t.Helper()
	s.m.MergeOnce(command, id, o, at)
	return s.shipped(id)
}

func TestMergeAThread(t *testing.T) {
	s, _, fake := newShip(t)
	o := s.mergeOrder()
	got := s.merge(otherID, o, s.m.opts.Now())
	if got.Merge != nil || got.Pull.State != "merged" || got.Unshipped {
		t.Fatalf("merged %+v %+v %+v", got, got.Pull, got.Merge)
	}
	calls := len(fakegh.Read(fake).Calls)
	// Twice is once.
	s.m.MergeOnce(otherID, id, o, s.m.opts.Now())
	if s.shipped(id); len(fakegh.Read(fake).Calls) != calls {
		t.Error("it merged twice")
	}
}

func TestMergeRefused(t *testing.T) {
	for name, c := range map[string]struct {
		before func(s *setup, fake string, o *MergeOrder)
		age    time.Duration
		said   string
	}{
		"a late order":         {age: 4 * time.Minute, said: "too late"},
		"another pull request": {before: func(_ *setup, _ string, o *MergeOrder) { o.Number = 9 }, said: "no longer knows"},
		"a head that moved": {before: func(_ *setup, fake string, _ *MergeOrder) {
			st := fakegh.Read(fake)
			st.Head = strings.Repeat("c", 40)
			fakegh.Write(fake, st)
		}, said: "newer commit"},
		"a turn running": {before: func(s *setup, _ string, _ *MergeOrder) {
			s.m.mu.Lock()
			s.m.threads[id].busy = true
			s.m.mu.Unlock()
		}, said: "turn is running"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, fake := newShip(t)
			o := s.mergeOrder()
			if c.before != nil {
				c.before(s, fake, &o)
			}
			s.m.MergeOnce("", id, o, s.m.opts.Now().Add(-c.age))
			s.until("answered", func() bool {
				s.m.mu.Lock()
				defer s.m.mu.Unlock()
				m := s.m.threads[id].state.Ship.Merge
				return !s.m.threads[id].shipping && (m == nil || m.Failure != nil)
			})
			s.m.mu.Lock()
			merge := s.m.threads[id].state.Ship.Merge
			s.m.threads[id].busy = false
			s.m.mu.Unlock()
			if merge == nil || merge.Failure == nil || !strings.Contains(merge.Failure.Detail, c.said) {
				t.Errorf("merge %+v", merge)
			}
			if merge := s.look(); merge == nil || merge.Failure == nil || !strings.Contains(merge.Failure.Detail, c.said) {
				t.Errorf("after a whole report %+v", merge)
			}
			if calls := fakegh.Read(fake).Calls; len(calls) != 0 {
				t.Errorf("gh changed something: %v", calls)
			}
		})
	}
}

func TestAQueuedPullRequestIsNotMerged(t *testing.T) {
	s, _, fake := newShip(t)
	o := s.mergeOrder()
	st := fakegh.Read(fake)
	st.Queue = true
	fakegh.Write(fake, st)
	got := s.merge("", o, s.m.opts.Now())
	if got.Merge != nil || got.Pull.State != "open" || !got.Pull.Queued {
		t.Errorf("queued %+v %+v", got.Pull, got.Merge)
	}
}

func TestAMergeLeftRunningIsEndedByTheNextDaemon(t *testing.T) {
	s, _, _ := newShip(t)
	o := s.mergeOrder()
	s.m.mu.Lock()
	next := *s.m.threads[id].state.Ship
	next.Merge = &ShipMerge{MergeOrder: o}
	s.m.setShip(s.m.threads[id], next)
	s.m.mu.Unlock()
	s.m.Close()
	s.open()
	s.quiet(id)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	merge := s.m.threads[id].state.Ship.Merge
	if merge == nil || merge.Failure == nil || !strings.Contains(merge.Failure.Detail, "stopped before") {
		t.Errorf("merge %+v", merge)
	}
	s.m.mu.Unlock()
	after := s.look()
	s.m.mu.Lock()
	if after == nil || after.Failure == nil {
		t.Errorf("after a whole report %+v", after)
	}
}

// GitHub says why first: a long refusal keeps its beginning, cut at the end of a line (MIM-114).
func TestALongMergeRefusalKeepsItsBeginning(t *testing.T) {
	s, _, fake := newShip(t)
	o := s.mergeOrder()
	st := fakegh.Read(fake)
	st.MergeMode = "refused-long"
	fakegh.Write(fake, st)
	s.merge("", o, s.m.opts.Now())
	s.until("answered", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		m := s.m.threads[id].state.Ship.Merge
		return !s.m.threads[id].shipping && m != nil && m.Failure != nil
	})
	s.m.mu.Lock()
	said := s.m.threads[id].state.Ship.Merge.Failure.Detail
	s.m.mu.Unlock()
	if !strings.HasPrefix(said, "GraphQL: Repository rule violations found.\n") {
		t.Errorf("the reason is lost: %q", said)
	}
	if !strings.HasSuffix(said, "is expected.\n\u2026") || Length(said) > MaxShipDetail {
		t.Errorf("%d units, ending %q", Length(said), said[max(0, len(said)-60):])
	}
}

func TestFirstLines(t *testing.T) {
	for _, c := range []struct{ said, want string }{
		{"one\ntwo", "one\ntwo"},
		{"\x1b[31mred\x1b[0m\r\n", "red"},
		{"one\ntwo\nthree four", "one\ntwo\n\u2026"},
		{"one two three four", "one two \u2026"},
		{"no\nabcdefghijklmnop", "no\nabcdef\u2026"},
		{"0123456789abcdef", "012345678\u2026"},
		{"", ""},
	} {
		if got := firstLines(c.said, 10); got != c.want || Length(got) > 10 {
			t.Errorf("%q: %q", c.said, got)
		}
	}
}
