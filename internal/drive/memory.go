package drive

import (
	"slices"
	"strings"
	"unicode"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// A member's memory (MIM-253, decision 0132, packages/protocol notes.ts): short notes about how they like to work, which
// the room sends with each command that starts a turn. mima gives them to the agent by the agent's own way and keeps none
// on disk past the turn: the latest list is in the daemon's memory. No log, error or test failure prints one: they are
// the member's words about themselves.

// The contract's bounds (packages/protocol notes.ts).
const (
	MaxNotes     = 60
	maxNote      = 200
	minNoteQuote = 10
	maxNoteQuote = 500
)

// offerAgents are the agents that may offer a note: NOTE_OFFER_AGENTS, one list for both sides
// (testdata/contract/note-agents.json). The others only read them.
var offerAgents = []string{AgentClaude, AgentCodex, AgentAntigravity, AgentOpenCode}

// ValidNote is packages/protocol's NoteText: one line, of 1 to 200 characters, with no space around it and nothing nobody
// sees.
func ValidNote(note string) bool {
	return note != "" && Length(note) <= maxNote && strings.TrimSpace(note) == note && notes.Seen(note) == note && !strings.ContainsFunc(note, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}

// Noted are what a command says of its member's notes. Notes is nil from a server that doesn't know them: such a server
// is told nothing of them either.
type Noted struct {
	Notes []string
	// Offers says this turn's agent may offer one: only on a message of the thread's owner.
	Offers bool
}

// Noting is the same starts and messages, with what their command said of the member's notes.
func (t Turns) Noting(noted Noted) Turns {
	t.noted = noted
	return t
}

// learnNotes keeps the member's latest list for the thread's turns that start from now on, its own project's in it: what waits for its turn is given the
// notes of that moment, not those of when it was sent. nil is a server that doesn't know them (an older one, put back):
// it is sent nothing about them. Called with the lock held.
func (t *thread) learnNotes(notes []string) { t.memory = slices.Clone(notes) }

// note puts what the command said of the notes on its message. Called with the lock held.
func (at Turns) note(t *thread, msg *message) {
	t.learnNotes(at.noted.Notes)
	msg.offers = at.noted.Offers && msg.from == ""
}

// NotesRead says the agent of the turn that the prompt Entry started was just given Count notes it had not been given.
type NotesRead struct {
	Thread       string
	Entry, Count int
}

// NoteAsk is a note an agent offers, with the member's words it comes from, both masked.
type NoteAsk struct {
	Thread, Ask string
	Note, Quote string
}

// noteAsking is an offer that waits for the room.
type noteAsking struct {
	NoteAsk
	sent bool
	done chan bool
}

// NoteAsks are the offers not yet sent.
func (m *Manager) NoteAsks() []NoteAsk {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []NoteAsk
	for _, id := range m.ids() {
		if a := m.threads[id].offering; a != nil && !a.sent {
			a.sent = true
			all = append(all, a.NoteAsk)
		}
	}
	return all
}

// AnswerNote is the room's answer to an offer: whether it waits for the member. One nobody waits for changes nothing.
func (m *Manager) AnswerNote(id, ask string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil && t.offering != nil && t.offering.Ask == ask {
		t.endOffer(ok)
	}
}

// NotesRead are the notes given to agents since it was last called: said once, and lost with a connection.
func (m *Manager) NotesRead() []NotesRead {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := m.notesRead
	m.notesRead = nil
	return all
}
