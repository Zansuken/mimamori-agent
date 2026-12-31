package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

func fixture(t *testing.T, folder, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(contract, folder, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseCommandReadsNotes(t *testing.T) {
	notesOf := func(c Command) ([]string, bool) {
		switch c.Type {
		case "thread-watch-go":
			return c.Go.Notes, false
		case "thread-resume-go":
			return c.ResumeGo.Notes, false
		case "thread-helper-go":
			return c.Wake.Notes, false
		}
		return c.Noted.Notes, c.Noted.Offers
	}
	for name, offers := range map[string]bool{"thread-start": true, "thread-send": true, "thread-rewind": true, "thread-unsent-send": true,
		"thread-start-helper": false, "thread-send-from-lead": false, "thread-helper-go": false, "thread-watch-go-turn": false,
		"thread-resume-go": false} {
		command, err := ParseCommand(fixture(t, "runner-commands", name+"-notes.json"))
		if notes, may := notesOf(command); err != nil || len(notes) != 2 || may != offers {
			t.Errorf("%s: %d notes, offers %t, %v", name, len(notes), may, err)
		}
		command, err = ParseCommand(fixture(t, "runner-commands", name+".json"))
		if notes, may := notesOf(command); err != nil || notes != nil || may {
			t.Errorf("%s from a server that knows no notes: %d, offers %t, %v", name, len(notes), may, err)
		}
	}
	none, err := ParseCommand(fixture(t, "runner-commands", "thread-send-notes-none.json"))
	if err != nil || none.Noted.Notes == nil || len(none.Noted.Notes) != 0 {
		t.Errorf("a member with no note: %d, %v", len(none.Noted.Notes), err)
	}
	for name, ok := range map[string]bool{"thread-note-answer": true, "thread-note-answer-no": false} {
		answer, err := ParseCommand(fixture(t, "runner-commands", name+".json"))
		if err != nil || answer.NoteOK != ok || answer.Ask == "" || answer.Thread == "" {
			t.Errorf("%s: %+v, %v", name, answer, err)
		}
	}
}

// What refuses a command is logged: it never says a word of a note.
func TestARefusedNoteIsNotInTheError(t *testing.T) {
	for _, notes := range []string{`["MARKED` + strings.Repeat("n", 200) + `"]`, `["MARKED\nnote"]`, `["MARKED", 3]`, `"MARKED"`, `{"MARKED":1}`} {
		_, err := ParseCommand(`{"type":"thread-send","thread":"0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90","text":"Go on","model":"haiku","mode":"plan","notes":` + notes + `}`)
		if err == nil || strings.Contains(err.Error(), "MARKED") {
			t.Errorf("the error is missing or has the note's words: %t", err == nil)
		}
	}
}

func TestNoteMessagesMatchTheContract(t *testing.T) {
	const thread, ask = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "3d8f2a61-5b7c-4e9d-a1f0-6c4b2e8d7a53"
	for name, message := range map[string]any{
		"thread-notes-read": NewNotesRead(drive.NotesRead{Thread: thread, Entry: 4, Count: 2}),
		"thread-note-ask": NewNoteAsk(drive.NoteAsk{Thread: thread, Ask: ask, Note: "Run the tests of one package at a time.",
			Quote: "please run the tests of one package at a time"}),
	} {
		got, _ := json.Marshal(message)
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(fixture(t, "runner", name+".expected.json")), &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: %s", name, got)
		}
	}
}
