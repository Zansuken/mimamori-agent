package drive

import (
	"os"
	"slices"
	"testing"
	"time"
)

// Going back in a thread (MIM-138) beside the resume at a plan's reset (MIM-152): going back ends the resume, which would
// go on with what was taken back.

// hits has the thread reach its limit after a first turn, with these messages waiting, each under its own id.
func (s *setup) hits(waiting map[string]string, order ...string) []Entry {
	s.t.Helper()
	s.starts(AgentClaude, false, "do know PLUM")
	s.turned(1)
	s.says("limit-paused")
	s.waitFor(id, KindTool)
	for _, command := range order {
		s.m.At("").SendOnce(command, id, waiting[command], "default", "accept-edits")
	}
	if err := os.WriteFile(os.Getenv("MIMA_FAKE_CLAUDE")+".end", nil, 0o600); err != nil {
		s.t.Fatal(err)
	}
	entries := s.turned(2)
	if l := s.limitOf(id); l == nil || l.Resets == 0 {
		s.t.Fatalf("limit %+v", l)
	}
	return entries
}

func (s *setup) parkedTexts() []string {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var texts []string
	for _, p := range s.m.threads[id].state.Parked {
		texts = append(texts, p.Text)
	}
	return texts
}

// A thread at its limit is not running: it goes back, and its planned resume is over, even one just asked for.
func TestBackEndsAResume(t *testing.T) {
	s := remembering(t, AgentClaude)
	entries := s.hits(nil)
	s.plan(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.goBack(at(t, entries, KindPrompt, "limit-paused"), false, "do know OAK")
	s.allow(id, orderID, continues)
	entries = s.turned(3)
	if got := knows(entries); got != "do know PLUM|do know OAK" {
		t.Errorf("it remembers %q", got)
	}
	s.allow(id, orderID, continues)
	s.quiet(id)
	s.later(time.Hour)
	s.askedFor()
	s.prompted(id, "do know PLUM", "limit-paused", "do know OAK")
	if l, out := s.limitOf(id), s.m.Limits(); l != nil || len(out) != 0 {
		t.Errorf("limit %+v, reports %+v", l, out)
	}
}

// What waited for the reset was written after the point the thread goes back to: it is taken back too, unsent, in the
// thread for its owner to read.
func TestBackTakesWhatIsKept(t *testing.T) {
	s := remembering(t, AgentClaude)
	entries := s.hits(map[string]string{msgA: "do know FIG", msgB: "do know LIME"}, msgA, msgB)
	s.plan(id, orderID)
	s.goBack(at(t, entries, KindPrompt, "limit-paused"), false, "do know OAK")
	entries = s.turned(3)
	if got := kinds(entries); got != "prompt,text,turn,prompt,tool,turn,prompt,prompt,rewind,prompt,text,turn" {
		t.Fatalf("entries: %s", got)
	}
	if a, b := entries[6], entries[7]; a.Text != "do know FIG" || b.Text != "do know LIME" || a.Resume || b.Resume {
		t.Errorf("taken back: %+v, %+v", a, b)
	}
	if got := knows(entries); got != "do know PLUM|do know OAK" {
		t.Errorf("it remembers %q", got)
	}
	// Come again, across a restart, or after Undo, they run nothing.
	s.undoes(8)
	s.quiet(id)
	s.m.Close()
	s.open()
	s.m.opts.Codex = os.Executable
	s.m.At("").SendOnce(msgA, id, "do know FIG", "default", "accept-edits")
	s.says("do know NEXT")
	if got := knows(s.turned(4)); got != "do know PLUM|do know NEXT" {
		t.Errorf("after Undo it remembers %q", got)
	}
	if got := s.parkedTexts(); len(got) != 0 {
		t.Errorf("still kept: %q", got)
	}
}

// A thread that did not go back took nothing back: what waited still goes first with the next message, once.
func TestNotBackKeepsWhatWaits(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.hits(map[string]string{msgA: "do know FIG"}, msgA)
	s.goBack(99, false, "do know OAK")
	entries := s.turned(3)
	if got := rewinds(entries); len(got) != 1 || why(got[0]) != backNoPlace {
		t.Fatalf("rewinds %+v", got)
	}
	if got := s.parkedTexts(); !slices.Equal(got, []string{"do know FIG"}) {
		t.Fatalf("kept %q", got)
	}
	s.says("do know NEXT")
	s.turned(5)
	s.prompted(id, "do know PLUM", "limit-paused", "do know OAK", "do know FIG", "do know NEXT")
	if got := s.parkedTexts(); len(got) != 0 {
		t.Errorf("still kept: %q", got)
	}
}

// Written while the thread was going back, and it did not: what waited longer goes first.
func TestNotBackThenAMessage(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.hits(map[string]string{msgA: "do know FIG"}, msgA)
	s.goBack(99, false, "do know OAK")
	s.says("do know NEXT")
	s.turned(5)
	s.prompted(id, "do know PLUM", "limit-paused", "do know OAK", "do know FIG", "do know NEXT")
}

// Undoing takes back the turn that reached the limit: it is not resumed.
func TestUndoEndsAResume(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.starts(AgentClaude, false, "do know PLUM")
	s.turned(1)
	s.says("do know CEDAR")
	entries := s.turned(2)
	s.goBack(at(t, entries, KindPrompt, "do know CEDAR"), false, "limit")
	entries = s.turned(3)
	s.plan(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.undoes(slices.IndexFunc(entries, func(e Entry) bool { return e.Kind == KindRewind }))
	s.allow(id, orderID, continues)
	s.quiet(id)
	s.later(time.Hour)
	s.askedFor()
	if l, out := s.limitOf(id), s.m.Limits(); l != nil || len(out) != 0 {
		t.Errorf("limit %+v, reports %+v", l, out)
	}
	s.says("do know NEXT")
	if got := knows(s.turned(4)); got != "do know PLUM|do know CEDAR|do know NEXT" {
		t.Errorf("after Undo it remembers %q", got)
	}
}

// An order to go back that came while the turn ran is refused as always: kept, it would run later as any message, with
// the thread where it was.
func TestALateOrderBackIsNotKept(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.starts(AgentClaude, false, "do know PLUM")
	s.turned(1)
	s.says("limit-paused")
	s.waitFor(id, KindTool)
	s.goBack(0, false, "do know OAK")
	s.m.At("").SendOnce(msgA, id, "do know FIG", "default", "accept-edits")
	if err := os.WriteFile(os.Getenv("MIMA_FAKE_CLAUDE")+".end", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	entries := s.turned(3)
	if got := rewinds(entries); len(got) != 1 || why(got[0]) != backBusy {
		t.Errorf("rewinds %+v", got)
	}
	failedWith(t, entries, notBack)
	if got := s.parkedTexts(); !slices.Equal(got, []string{"do know FIG"}) {
		t.Errorf("kept %q", got)
	}
}
