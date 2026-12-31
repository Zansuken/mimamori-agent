package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// Ironclad rule 5: what the daemon sends of a watch matches the fixtures packages/protocol checks (MIM-137).
func TestWatchMessagesMatchTheContract(t *testing.T) {
	const thread, watch = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "5e1a9c3b-7d42-4c8e-b0f1-2a6d8e4c9b17"
	prompt := drive.Entry{Kind: drive.KindPrompt, At: "2026-12-24T09:30:00.000Z", Text: "The checks of pull request #12 fail.",
		Model: "sonnet", Mode: "ask", Watch: true}
	for name, message := range map[string]any{
		"thread-watch-claim-turn":    NewWatchClaim(drive.WatchClaim{Thread: thread, Watch: watch, Step: "turn", Event: "checks"}),
		"thread-watch-claim-push":    NewWatchClaim(drive.WatchClaim{Thread: thread, Watch: watch, Step: "push"}),
		"thread-watch-state":         NewWatchState(drive.WatchReport{Thread: thread, Watch: watch, Rev: 1}),
		"thread-watch-state-stopped": NewWatchState(drive.WatchReport{Thread: thread, Watch: watch, Rev: 3, Stopped: "limit", Comments: 2}),
		"thread-entry-prompt-watch":  NewThreadEntry(drive.Numbered{Thread: thread, Seq: 4, Entry: prompt}),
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

func TestParseCommandReadsAWatch(t *testing.T) {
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
	on := read("thread-watch")
	if !on.Watch.On || on.Watch.Branch != "mimamori/1c2d3e4f" || on.Watch.Message == "" || on.Watch.Until.IsZero() || on.ID == "" {
		t.Errorf("on %+v", on)
	}
	if off := read("thread-watch-off"); off.Watch.On || off.Watch.Watch == "" {
		t.Errorf("off %+v", off)
	}
	turn := read("thread-watch-go-turn")
	if want := (drive.WatchGo{Watch: on.Watch.Watch, Step: "turn", OK: true, Text: "The checks of pull request #12 fail.", Model: "sonnet", Mode: "ask"}); !reflect.DeepEqual(turn.Go, want) {
		t.Errorf("go %+v", turn.Go)
	}
	if push := read("thread-watch-go-push"); !push.Go.OK || push.Go.Step != "push" || push.Go.Text != "" {
		t.Errorf("go %+v", push.Go)
	}
	if ack := read("thread-watch-ack"); ack.Rev != 2 {
		t.Errorf("ack %+v", ack)
	}
}
