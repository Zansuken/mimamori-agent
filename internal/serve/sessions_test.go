package serve

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const terminalSession = "9ba4b637-73b7-4215-a2af-da2447fe850c"

// Ironclad rule 5: what the machine answers about a session is the fixture packages/protocol checks: a project's id or
// a code, never a path.
func TestSessionFoundMatchesTheContract(t *testing.T) {
	for name, message := range map[string]any{
		"session-found":        NewSessionFound(commandID, "prj_8c1d2e3f4a5b", ""),
		"session-found-failed": NewSessionFound(commandID, "", "session-gone"),
		"thread-entry-continued": NewThreadEntry(drive.Numbered{Thread: threadID, Seq: 2,
			Entry: drive.Entry{Kind: drive.KindContinued, At: "2026-12-23T14:05:12.000Z"}}),
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, raw); err != nil || string(got) != want.String() {
			t.Errorf("%s: got %s\nwant %s", name, got, want.String())
		}
	}
}

// Decision 0099: the question about a session, and the start that copies it, as the room writes them.
func TestParseSessionCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"session-find": {Type: "session-find", ID: commandID, Session: terminalSession},
		"thread-start-resume": {Type: "thread-start", Thread: threadID, ID: commandID, Agent: "claude-code", Path: "~/code/api",
			Text: "Now add the test", Model: "sonnet", Mode: "ask", Session: terminalSession},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if cmd, err := ParseCommand(string(raw)); err != nil || !reflect.DeepEqual(cmd, want) {
			t.Errorf("%s: %+v %v", name, cmd, err)
		}
	}
}
