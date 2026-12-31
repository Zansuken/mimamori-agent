package drive

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// How a turn's agent offers its member a note (MIM-253, decision 0132): one tool more on the turn's own server (decision
// 0113). The room checks the member's words and keeps the offer for them; the agent only hears whether one waits. The
// call is in no entry, no progress and no event of the hook.

const noteOffer = "offer"

const (
	noteOffered    = "Offered."
	noteNotOffered = "Not offered."
)

// canOffer says whether a turn's agent may offer a note: one of the list, in a thread that helps no other, on a message
// of its owner. Called with the lock held.
func canOffer(t *thread, msg message) bool {
	return msg.offers && msg.from == "" && !msg.watch && !msg.resume && msg.goesOn == "" && !msg.switching &&
		t.state.Lead == "" && !t.state.Lost && slices.Contains(offerAgents, agentOf(t))
}

// offerNamed is offer_note as an agent names it, "" for a turn that has none: before and after stand around the server's
// name.
func (s *toolServer) offerNamed(before, after string) string {
	if s == nil || !s.offers {
		return ""
	}
	return before + s.name + after + notes.Tool
}

// offerNote asks the room about an offer and waits for its answer. One is sent in a turn; one that can't be a note is
// refused here, and the agent may correct it.
func (m *Manager) offerNote(ctx context.Context, key string, call HelperCall) helperReply {
	no := helperReply{Text: noteNotOffered}
	m.mu.Lock()
	t := m.threads[m.keys[key]]
	if t == nil || key == "" || t.key != key || t.offer == "" || t.offered || t.stopping || m.closing {
		m.mu.Unlock()
		return no
	}
	note := strings.TrimSpace(t.masker.Text(strings.TrimSpace(call.Note)))
	quote := strings.TrimSpace(cut(t.masker.Text(strings.TrimSpace(notes.Seen(call.Quote))), maxNoteQuote))
	if !ValidNote(note) || Length(quote) < minNoteQuote {
		m.mu.Unlock()
		return no
	}
	a := &noteAsking{NoteAsk: NoteAsk{Thread: t.id, Ask: newUUID(), Note: note, Quote: quote}, done: make(chan bool, 1)}
	t.offering, t.offered = a, true
	m.signal()
	m.mu.Unlock()

	timer := time.NewTimer(askWait)
	defer timer.Stop()
	ok := false
	select {
	case ok = <-a.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.offering == a {
		t.offering = nil
	}
	if !ok {
		return no
	}
	return helperReply{Text: noteOffered}
}

// endOffer ends the offer that waits, if any. Called with the lock held.
func (t *thread) endOffer(ok bool) {
	if t.offering != nil {
		t.offering.done <- ok
		t.offering = nil
	}
}

// openCodeRunner is OpenCode 2.x's tool that runs JavaScript, from which its model calls every other one.
const openCodeRunner = "execute"

// offersIn says whether a call's code names offer_note of this server, the turn's own, "" for a turn that has none: its
// name is random, and lasts the turn.
func offersIn(input map[string]any, server string) bool {
	code, _ := input["code"].(string)
	return server != "" && strings.Contains(code, server) && strings.Contains(code, notes.Tool)
}
