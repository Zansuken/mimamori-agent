package drive

import (
	"os"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// A thread that moves to another conversation (back, forward again, another agent, one its agent lost) has its agent given
// the notes again, or told again that there are none: that conversation never had them, or had others.

// reader is a thread whose agent remembers, and is given notes.
type reader struct {
	*setup
	name string
	// gone is what its agent is given in the first turn without notes, after some with.
	gone notedTurn
	// front says the notes stand in front of the message in a conversation that began with others.
	front bool
}

func eachReader(t *testing.T, each func(*testing.T, reader)) {
	for _, m := range []reader{
		{name: AgentClaude},
		{name: AgentClaude, front: true, gone: notedTurn{Front: notes.Gone + "\n\n"}},
		{name: AgentCodex, gone: notedTurn{Own: "taken away"}},
		{name: AgentAntigravity, gone: notedTurn{Own: notes.Gone}},
		{name: AgentOpenCode},
	} {
		name := m.name
		if m.front {
			name = "an older " + name
		}
		t.Run(name, func(t *testing.T) {
			if m.front {
				t.Setenv("MIMA_FAKE_CLAUDE_OLD", "1")
			}
			m.setup = remembering(t, m.name)
			each(t, m)
		})
	}
}

func (m reader) with(given []string) Turns { return m.m.At("").Noting(Noted{Notes: given}) }

// says sends a message and returns what its turn, the n-th, was given.
func (m reader) says(n int, given []string) notedTurn {
	m.t.Helper()
	m.with(given).SendOnce("", id, "do know FIG", "default", "accept-edits")
	return m.last(n)
}

func (m reader) last(n int) notedTurn {
	m.t.Helper()
	m.turned(n)
	all := m.noted()
	if len(all) != n {
		m.t.Fatalf("%d turns were recorded, not %d", len(all), n)
	}
	last := all[n-1]
	last.Prompt = ""
	return last
}

func (m reader) begins(given []string) {
	m.t.Helper()
	m.with(given).StartAgent(m.name, id, "~/code/api", false, "do know PLUM", "default", "accept-edits")
	m.last(1)
}

// back returns to before the message of entry to.
func (m reader) back(n, to int, given []string) notedTurn {
	m.t.Helper()
	m.with(given).RewindOnce(newUUID(), id, to, false, "do know OAK", "default", "accept-edits")
	return m.last(n)
}

// read is how many readings the room is told of since the last time.
func (m reader) read(what string, want int) {
	m.t.Helper()
	if got := m.m.NotesRead(); len(got) != want || want == 1 && got[0].Count != len(firstNotes) {
		m.t.Errorf("%s: the room was told of %d readings, not %d", what, len(got), want)
	}
}

func TestNotesAreGivenAgainAfterGoingBackAndItsUndo(t *testing.T) {
	eachReader(t, func(t *testing.T, m reader) {
		block := notes.Block(firstNotes)
		has := func(what string, got notedTurn) {
			t.Helper()
			if got.Own != block || m.front != (got.Front != "") {
				t.Errorf("%s: the agent wasn't given the notes as it should be", what)
			}
		}
		m.begins(firstNotes)
		m.says(2, firstNotes)
		m.read("two messages", 1)
		has("back", m.back(3, 3, firstNotes))
		m.read("back", 1)
		m.undoes(6)
		m.quiet(id)
		has("undone", m.says(4, firstNotes))
		m.read("undone", 1)
		m.says(5, firstNotes)
		m.read("nothing new", 0)
	})
}

// An agent told that no note is left may go back to where it had some: it is told again.
func TestNotesTakenAwayStayAwayAfterGoingBack(t *testing.T) {
	eachReader(t, func(t *testing.T, m reader) {
		m.begins(firstNotes)
		if m.says(2, []string{}) != m.gone {
			t.Error("the agent isn't told that none is left")
		}
		if m.back(3, 3, []string{}) != m.gone {
			t.Error("back: the agent isn't told again")
		}
		if m.says(4, []string{}) != (notedTurn{}) {
			t.Error("the agent is told twice in one conversation")
		}
		m.back(5, 10, []string{})
		m.undoes(len(m.turned(5)) - 4)
		m.quiet(id)
		if m.says(6, []string{}) != m.gone {
			t.Error("undone: the agent isn't told again")
		}
	})
}

func TestANewAgentIsGivenTheNotes(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	codex := &setup{t: t, record: os.Getenv("MIMA_FAKE_CODEX")}
	s.startNoted(AgentClaude, "default", "reply", firstNotes)
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.NotesRead()
	s.m.At("").Noting(Noted{Notes: firstNotes}).To(AgentCodex).SendOnce(cmdN, id, "reply please", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 2)
	if got := codex.noted(); len(got) != 1 || got[0].Own != notes.Block(firstNotes) {
		t.Error("the new agent was given no notes")
	}
	if read := s.m.NotesRead(); len(read) != 1 || read[0].Count != 2 {
		t.Error("the room wasn't told")
	}
}

// Antigravity keeps no session whose first prompt never reached it: the next message opens one, which has none of it.
func TestNotesAreGivenAgainInAConversationThatWasLost(t *testing.T) {
	s := newAgySetup(t)
	s.startNoted(AgentAntigravity, "gemini-4-hydrogen-high", "crash", firstNotes)
	s.waitTurns(id, 1)
	s.m.NotesRead()
	s.sendNoted("gemini-4-hydrogen-high", "reply", firstNotes)
	s.waitTurns(id, 2)
	if got := s.noted(); len(got) == 0 || got[len(got)-1].Own != notes.Block(firstNotes) {
		t.Error("the new conversation was given no notes")
	}
	if read := s.m.NotesRead(); len(read) != 1 {
		t.Errorf("the room was told of %d readings, not 1", len(read))
	}
}

// A conversation that was told its notes are gone isn't one that never had any.
func TestNotesGone(t *testing.T) {
	for given, want := range map[string]string{"": "", "abc": notesUnknown, notesGone: notesUnknown, notesUnknown: notesUnknown} {
		one := &thread{state: state{NotesGiven: given}}
		one.notesLost()
		if one.state.NotesGiven != want {
			t.Errorf("%q becomes %q once lost", given, one.state.NotesGiven)
		}
	}
}
