package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// Ironclad rule 5: what a thread that goes back sends is written as packages/protocol checks it (MIM-138).
func TestRewindEntriesMatchTheContract(t *testing.T) {
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	running := "A turn was running"
	for name, entry := range map[string]drive.Numbered{
		"thread-entry-turn-back": {Thread: thread, Seq: 4, Entry: drive.Entry{Kind: drive.KindTurn, At: "2026-12-25T14:02:13.000Z",
			Status: drive.StatusDone, Back: drive.BackFiles}},
		"thread-entry-rewind": {Thread: thread, Seq: 9, Entry: drive.Entry{Kind: drive.KindRewind, At: "2026-12-25T14:05:00.000Z",
			To: 5, Files: drive.FilesRestored}},
		"thread-entry-rewind-undo": {Thread: thread, Seq: 14, Entry: drive.Entry{Kind: drive.KindRewind, At: "2026-12-25T14:09:00.000Z",
			To: 9, Files: drive.FilesKept, Undo: true}},
		"thread-entry-rewind-failed": {Thread: thread, Seq: 9, Entry: drive.Entry{Kind: drive.KindRewind, At: "2026-12-25T14:05:00.000Z",
			To: 5, Files: drive.FilesKept, Error: &running}},
	} {
		got, err := json.Marshal(NewThreadEntry(entry))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err := json.Unmarshal(got, &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(want, &b); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: message %s\nwant %s", name, got, want)
		}
		// The journal reads back what it wrote.
		var back drive.Entry
		raw, err := json.Marshal(entry.Entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, entry.Entry) {
			t.Errorf("%s: read back %+v, %v", name, back, err)
		}
	}
}

func TestParseCommandReadsARewind(t *testing.T) {
	read := func(folder, name string) (Command, error) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(contract, folder, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return ParseCommand(string(raw))
	}
	full, err := read("runner-commands", "thread-rewind")
	if err != nil || full.Type != "thread-rewind" || full.To != 5 || !full.Restore || full.Text != "Use the other file" ||
		full.Model != "haiku" || full.Mode != "accept-edits" || full.Level != "low" || len(full.Images) != 1 ||
		full.Rules == nil || full.ID == "" {
		t.Errorf("thread-rewind %+v, %v", full, err)
	}
	keep, err := read("runner-commands", "thread-rewind-keep")
	if err != nil || keep.To != 0 || keep.Restore || keep.Text != "Again" {
		t.Errorf("thread-rewind keeping the files %+v, %v", keep, err)
	}
	if lead, err := read("runner-commands", "thread-rewind-helpers"); err != nil || !lead.Helpers || keep.Helpers {
		t.Errorf("thread-rewind with helpers %+v, %v", lead, err)
	}
	undo, err := read("runner-commands", "thread-rewind-undo")
	if err != nil || undo.Type != "thread-rewind-undo" || undo.To != 9 || undo.ID == "" {
		t.Errorf("thread-rewind-undo %+v, %v", undo, err)
	}
	for _, name := range []string{"thread-rewind-no-command", "thread-rewind-no-to", "thread-rewind-no-files",
		"thread-rewind-files-unknown", "thread-rewind-to-negative", "thread-rewind-nothing-said", "thread-rewind-now", "thread-rewind-helpers-false",
		"thread-rewind-undo-no-command", "thread-rewind-undo-text", "thread-send-to"} {
		if cmd, err := read("runner-commands-invalid", name); err == nil {
			t.Errorf("%s: taken as %+v", name, cmd)
		}
	}
}
