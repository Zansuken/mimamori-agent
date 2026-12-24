package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const (
	helperLead  = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	helperAsk   = "3d8f2a61-5b7c-4e9d-a1f0-6c4b2e8d7a53"
	helperClaim = "9a1b3c5d-7e2f-4b6a-8d0c-1f3e5a7b9c2d"
)

// Ironclad rule 5: what the daemon sends for helper threads matches the fixtures packages/protocol checks (MIM-135).
func TestHelperMessagesMatchTheContract(t *testing.T) {
	ask := func(action string, number int, more drive.HelperAsk) HelperAsk {
		more.Thread, more.Ask, more.Action, more.Helper = helperLead, helperAsk, action, number
		return NewHelperAsk(more)
	}
	prompt := func(thread string, seq int, text, from string) ThreadEntry {
		return NewThreadEntry(drive.Numbered{Thread: thread, Seq: seq, Entry: drive.Entry{Kind: drive.KindPrompt,
			At: "2026-12-25T09:30:00.000Z", Text: text, Model: "sonnet", Mode: "ask", From: from}})
	}
	const task = "Write the tests of the parser."
	for name, message := range map[string]any{
		"thread-helper-ask-start-plain": ask("start", 0, drive.HelperAsk{Text: task}),
		"thread-helper-ask-start": ask("start", 0, drive.HelperAsk{Text: task, Agent: "codex", Model: "default",
			Mode: "accept-edits"}),
		"thread-helper-ask-message":       ask("message", 2, drive.HelperAsk{Text: "Cover empty input too."}),
		"thread-helper-ask-list":          ask("list", 0, drive.HelperAsk{}),
		"thread-helper-ask-read":          ask("read", 2, drive.HelperAsk{}),
		"thread-helper-ask-stop":          ask("stop", 10, drive.HelperAsk{}),
		"thread-helper-claim":             NewHelperClaim(drive.HelperClaim{Thread: helperLead, Claim: helperClaim}),
		"thread-entry-prompt-from-helper": prompt(helperLead, 7, "Helper 2 finished.", drive.FromHelper),
		"thread-entry-prompt-from-lead":   prompt("7c2e4b90-1d3f-4a6b-8c5d-9e0f1a2b3c4d", 0, task, drive.FromLead),
	} {
		got, err := json.Marshal(message)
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
	}
}

func TestParseCommandReadsHelpers(t *testing.T) {
	read := func(name string) Command {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return cmd
	}
	start := read("thread-start-helper")
	if start.Helper == nil || start.Helper.Lead != helperLead || start.Helper.Number < 1 || start.Ask != helperAsk || !start.Worktree {
		t.Errorf("start %+v helper %+v", start, start.Helper)
	}
	if send := read("thread-send-from-lead"); send.Ask != helperAsk || send.Helpers {
		t.Errorf("send from the lead %+v", send)
	}
	if send := read("thread-send-helpers"); !send.Helpers || send.Ask != "" {
		t.Errorf("send with helpers %+v", send)
	}
	if turn := read("thread-watch-go-turn-helpers"); !turn.Go.Helpers {
		t.Errorf("watch turn %+v", turn.Go)
	}
	if yes := read("thread-helper-answer"); !yes.Answer.OK || yes.Answer.Ask != helperAsk || yes.Answer.Why != "" {
		t.Errorf("answer %+v", yes.Answer)
	}
	if no := read("thread-helper-answer-no"); no.Answer.OK || no.Answer.Why == "" {
		t.Errorf("refusal %+v", no.Answer)
	}
	if yes := read("thread-helper-go"); !yes.Wake.OK || yes.Wake.Claim != helperClaim || yes.Wake.Model == "" || yes.Wake.Mode == "" || yes.Wake.Rules != nil {
		t.Errorf("go %+v", yes.Wake)
	}
	if yes := read("thread-helper-go-rules"); yes.Wake.Rules == nil {
		t.Errorf("go with rules %+v", yes.Wake)
	}
	if no := read("thread-helper-go-no"); no.Wake.OK || no.Wake.Why == "" {
		t.Errorf("no go %+v", no.Wake)
	}
}
