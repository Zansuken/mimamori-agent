package serve

import (
	"encoding/json"
	"errors"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The channel's messages for a member's notes (MIM-253, decision 0132, packages/protocol notes.ts): rule 5, tested
// against testdata/contract. No error here says a word of a note: what refuses a command is logged.

// sentNotes are a command's notes, nil when it has none: a server that knows them sends an empty list.
type sentNotes []string

// UnmarshalJSON refuses a list with a note out of bounds, without its words.
func (n *sentNotes) UnmarshalJSON(raw []byte) error {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil || list == nil {
		return errors.New("not a list of notes")
	}
	if len(list) > drive.MaxNotes {
		return errors.New("too many notes")
	}
	for _, note := range list {
		if !drive.ValidNote(note) {
			return errors.New("a note out of bounds")
		}
	}
	*n = list
	return nil
}

// NotesRead says a turn's agent was just given this many notes: never which.
type NotesRead struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Entry  int    `json:"entry"`
	Count  int    `json:"count"`
}

// NewNotesRead wraps it for the channel.
func NewNotesRead(r drive.NotesRead) NotesRead {
	return NotesRead{Type: "thread-notes-read", Thread: r.Thread, Entry: r.Entry, Count: r.Count}
}

// NoteAsk is a note a turn's agent offers, with the member's words it comes from, both masked.
type NoteAsk struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Ask    string `json:"ask"`
	Note   string `json:"note"`
	Quote  string `json:"quote"`
}

// NewNoteAsk wraps an offer for the channel.
func NewNoteAsk(a drive.NoteAsk) NoteAsk {
	return NoteAsk{Type: "thread-note-ask", Thread: a.Thread, Ask: a.Ask, Note: a.Note, Quote: a.Quote}
}

func parseNoteAnswer(text string) (Command, error) {
	var v struct {
		Type   string `json:"type"`
		Thread string `json:"thread"`
		Ask    string `json:"ask"`
		OK     *bool  `json:"ok"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || !drive.ValidID(v.Ask) || v.OK == nil {
		return Command{}, errors.New("not a thread id, an ask id or an answer")
	}
	return Command{Type: v.Type, Thread: v.Thread, Ask: v.Ask, NoteOK: *v.OK}, nil
}
