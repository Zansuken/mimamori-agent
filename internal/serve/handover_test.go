package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// Ironclad rule 5: a change of agent (MIM-148, decision 0131) is written and read as packages/protocol checks it.
func TestAgentChangesMatchTheContract(t *testing.T) {
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	for name, entry := range map[string]drive.Numbered{
		"thread-entry-agent": {Thread: thread, Seq: 12, Entry: drive.Entry{Kind: drive.KindAgent, At: "2026-12-29T14:05:00.000Z",
			Was: drive.AgentClaude, Agent: drive.AgentCodex, Mode: "ask", Stricter: true,
			Text: "You are taking over this work from Claude Code.\n\n## The request\nMove the checkout to the new payment form.",
			Hand: &drive.HandParts{Request: "Move the checkout to the new payment form.", Plan: "1. The form\n2. Declined cards",
				Reply:  "The form is in place. Next are the declined cards.",
				Branch: "8 files changed on the branch mimamori/0b9d6c1e, against dev (+120 -14).",
				Latest: "Then the receipt page.", Images: 2, Files: 1, Passed: 3, Helpers: 2}}},
		"thread-entry-agent-helper": {Thread: thread, Seq: 4, Entry: drive.Entry{Kind: drive.KindAgent, At: "2026-12-29T14:05:00.000Z",
			Was: drive.AgentClaude, Agent: drive.AgentCodex, Mode: "ask", Text: "You are taking over this work from Claude Code.",
			Hand: &drive.HandParts{Request: "Fix the login form", Latest: "Add a test too", ByLead: true, LatestByLead: true}}},
		"thread-entry-agent-bare": {Thread: thread, Seq: 3, Entry: drive.Entry{Kind: drive.KindAgent, At: "2026-12-29T14:05:00.000Z",
			Was: drive.AgentCodex, Agent: drive.AgentClaude, Mode: "accept-edits", Text: "You are taking over this work from Codex.",
			Hand: &drive.HandParts{}}},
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
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: message %s\nwant %s", name, got, want)
		}
		var back drive.Entry
		raw, _ := json.Marshal(entry.Entry)
		if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, entry.Entry) {
			t.Errorf("%s: read back %+v, %v", name, back, err)
		}
	}
	read := func(folder, name string) (Command, error) {
		raw, err := os.ReadFile(filepath.Join(contract, folder, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return ParseCommand(string(raw))
	}
	if send, err := read("runner-commands", "thread-send-agent"); err != nil || send.Agent != drive.AgentCodex || send.Mode != "ask" {
		t.Errorf("thread-send with an agent %+v, %v", send, err)
	}
	if plain, err := read("runner-commands", "thread-send"); err != nil || plain.Agent != "" {
		t.Errorf("a plain send names an agent: %+v, %v", plain, err)
	}
	for _, name := range []string{"thread-send-agent-now", "thread-send-agent-unknown"} {
		if cmd, err := read("runner-commands-invalid", name); err == nil {
			t.Errorf("%s: taken as %+v", name, cmd)
		}
	}
}

// The modes a change of agent takes over in: the same table as packages/protocol's agentGrants and the page's.
func TestTakeoverModesMatchTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "agent-change.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			From, Mode, To string
			Takeover       *string
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		want := ""
		if c.Takeover != nil {
			want = *c.Takeover
		}
		if got := drive.TakeoverMode(c.From, c.Mode, c.To); got != want {
			t.Errorf("%s in %s to %s: %q, want %q", c.From, c.Mode, c.To, got, want)
		}
	}
}
