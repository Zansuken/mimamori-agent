package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const steered = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"

// Ironclad rule 5: a message sent into the running turn is written as packages/protocol checks it (MIM-151).
func TestSentPromptsMatchTheContract(t *testing.T) {
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	prompt := drive.Entry{Kind: drive.KindPrompt, At: "2026-12-24T09:30:00.000Z", Text: "Not that file", Model: "sonnet",
		Mode: "ask", Message: steered}
	during, unsure := prompt, prompt
	during.Sent, unsure.Sent = drive.SentDuring, drive.SentUnsure
	for name, entry := range map[string]drive.Numbered{
		"thread-entry-prompt-during": {Thread: thread, Seq: 5, Entry: during},
		"thread-entry-prompt-unsure": {Thread: thread, Seq: 6, Entry: unsure},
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

func TestParseCommandReadsASendNow(t *testing.T) {
	read := func(folder, name string) (Command, error) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(contract, folder, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return ParseCommand(string(raw))
	}
	send, err := read("runner-commands", "thread-send-now")
	if err != nil || !send.Now || send.Text != "Not that file" || send.ID != steered {
		t.Errorf("send now %+v, %v", send, err)
	}
	if plain, err := read("runner-commands", "thread-send"); err != nil || plain.Now {
		t.Errorf("send %+v, %v", plain, err)
	}
	waiting, err := read("runner-commands", "thread-now")
	if err != nil || waiting.Type != "thread-now" || waiting.Waiting != steered || waiting.ID == "" || waiting.ID == steered {
		t.Errorf("thread-now %+v, %v", waiting, err)
	}
	ruled, err := read("runner-commands", "thread-now-rules")
	if err != nil || ruled.Rules == nil || ruled.Rules.Mode != "plan" {
		t.Errorf("thread-now with rules %+v, %v", ruled, err)
	}
	for _, name := range []string{"thread-now-no-message", "thread-now-no-command", "thread-send-now-false"} {
		if cmd, err := read("runner-commands-invalid", name); err == nil {
			t.Errorf("%s: taken as %+v", name, cmd)
		}
	}
}
