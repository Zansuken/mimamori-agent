package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// Ironclad rule 5: what the daemon sends of a usage limit matches the fixtures packages/protocol checks (MIM-152).
func TestResumeMessagesMatchTheContract(t *testing.T) {
	const thread, order = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "7c2b8d4e-1a63-4f5b-9e07-3d6f1c8a5b24"
	reset := time.Date(2026, 12, 25, 17, 0, 0, 0, time.UTC)
	prompt := drive.Entry{Kind: drive.KindPrompt, At: "2026-12-25T17:01:00.000Z", Text: "Continue where you stopped.",
		Model: "sonnet", Mode: "ask", Resume: true}
	for name, message := range map[string]any{
		"thread-limit":         NewThreadLimit(drive.LimitReport{Thread: thread, Rev: 1, Turn: 12, Resets: reset}),
		"thread-limit-unknown": NewThreadLimit(drive.LimitReport{Thread: thread, Rev: 2, Turn: 12}),
		"thread-limit-dropped": NewThreadLimit(drive.LimitReport{Thread: thread, Rev: 3, Turn: 12, Resets: reset.Add(5 * time.Hour),
			Order: order, Why: "limit-back"}),
		"thread-resume-claim":        NewResumeClaim(drive.ResumeClaim{Thread: thread, Order: order}),
		"thread-switch-dropped":      NewSwitchDropped(drive.SwitchDrop{Thread: thread, Command: order}),
		"thread-entry-prompt-resume": NewThreadEntry(drive.Numbered{Thread: thread, Seq: 13, Entry: prompt}),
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

func TestParseCommandReadsAResume(t *testing.T) {
	read := func(name string) Command {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	on := read("thread-resume")
	if !on.Resume.On || on.Resume.Order == "" || on.ID == "" {
		t.Errorf("on %+v", on)
	}
	if off := read("thread-resume-off"); off.Resume.On || off.Resume.Order != on.Resume.Order {
		t.Errorf("off %+v", off)
	}
	want := drive.ResumeGo{Order: on.Resume.Order, OK: true, Text: "Continue where you stopped.", Model: "sonnet", Mode: "ask"}
	if yes := read("thread-resume-go"); !reflect.DeepEqual(yes.ResumeGo, want) {
		t.Errorf("go %+v", yes.ResumeGo)
	}
	if ruled := read("thread-resume-go-rules"); ruled.ResumeGo.Rules == nil || ruled.ResumeGo.Rules.Mode != "accept-edits" {
		t.Errorf("go %+v", ruled.ResumeGo)
	}
	want.Helpers = true
	if lead := read("thread-resume-go-helpers"); !reflect.DeepEqual(lead.ResumeGo, want) || lead.Helpers {
		t.Errorf("go %+v", lead.ResumeGo)
	}
	if no := read("thread-resume-go-no"); !reflect.DeepEqual(no.ResumeGo, drive.ResumeGo{Order: on.Resume.Order}) {
		t.Errorf("go %+v", no.ResumeGo)
	}
	if ack := read("thread-limit-ack"); ack.Rev != 2 {
		t.Errorf("ack %+v", ack)
	}
}
