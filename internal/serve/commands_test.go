package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const (
	commandThread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	commandOrder  = "5e8f1a2b-3c4d-4e5f-8a6b-7c8d9e0f1a2b"
	commandClaim  = "9a1b3c5d-7e2f-4b6a-8d0c-1f3e5a7b9c2d"
	commandKey    = "c5f60718-293a-4b4c-8d5e-6f7081929304"
	commandFor    = "a3d4e5f6-0718-4293-8a4b-5c6d7e8f9012"
	commandRun    = "d6071829-3a4b-4c5d-9e6f-708192930415"
)

// Ironclad rule 5: what the daemon sends of a project's commands matches the fixtures packages/protocol checks (MIM-166).
func TestCommandMessagesMatchTheContract(t *testing.T) {
	to := func(s string) *string { return &s }
	one := 1
	setup := func(change func(r *drive.CommandRun)) drive.CommandRun {
		r := drive.CommandRun{ID: commandRun, Key: drive.KeySetup, Text: to("pnpm install"), Place: "worktree",
			State: drive.RunRunning, StartedAt: to("2026-12-27T09:30:00.000Z")}
		change(&r)
		return r
	}
	server := func(change func(r *drive.CommandRun)) drive.CommandRun {
		return setup(func(r *drive.CommandRun) {
			r.ID, r.Key, r.Name, r.Text = commandOrder, commandKey, to("Dev server"), to("pnpm dev")
			change(r)
		})
	}
	runs := func(all ...drive.CommandRun) ThreadRuns {
		return NewThreadRuns(drive.RunsReport{Thread: commandThread, Rev: 4, Runs: append([]drive.CommandRun{}, all...)})
	}
	for name, message := range map[string]any{
		"thread-setup-claim": NewSetupClaim(drive.SetupClaim{Thread: commandThread, Claim: commandClaim}),
		"thread-runs": runs(setup(func(r *drive.CommandRun) {
			r.State, r.Code, r.EndedAt, r.Cut = drive.RunFailed, &one, to("2026-12-27T09:30:12.000Z"), true
			r.Output = "Lockfile is out of date\nERR_PNPM_OUTDATED_LOCKFILE"
		}), server(func(r *drive.CommandRun) { r.Output = "ready on http://localhost:3000" })),
		"thread-runs-asking": runs(setup(func(r *drive.CommandRun) { r.State, r.StartedAt = drive.RunAsking, nil })),
		"thread-runs-lead-changed": runs(setup(func(r *drive.CommandRun) {
			r.State, r.Why, r.StartedAt = drive.RunSkipped, to("lead-changed"), nil
		})),
		"thread-runs-no-answer": runs(setup(func(r *drive.CommandRun) {
			r.State, r.Why, r.Text, r.StartedAt = drive.RunSkipped, to("no-answer"), nil, nil
		})),
		"thread-runs-ended": runs(server(func(r *drive.CommandRun) {
			r.Place, r.State, r.Why, r.EndedAt = "folder", drive.RunStopped, to("hours"), to("2026-12-27T17:30:00.000Z")
		})),
		"thread-runs-none": runs(),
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
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: message %s\nwant %s", name, got, want)
		}
	}
}

func TestParseCommandReadsAProjectsCommands(t *testing.T) {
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
	const unix = "pnpm install && cp -n ../api/.env.example .env"
	texts := drive.CommandTexts{Windows: "pnpm install", Unix: unix}
	if cmd := read("thread-setup"); cmd.Thread != commandThread || cmd.Claim != commandClaim || cmd.Project != commandFor || cmd.Setup != texts || cmd.ID != "" {
		t.Errorf("setup %+v", cmd)
	}
	if cmd := read("thread-setup-none"); cmd.Claim != commandClaim || cmd.Setup != (drive.CommandTexts{}) {
		t.Errorf("no setup %+v", cmd)
	}
	if cmd := read("thread-setup-changed"); cmd.Claim != "" || cmd.Project != commandFor || cmd.Setup != texts {
		t.Errorf("changed %+v", cmd)
	}
	dev := drive.RunOrder{Key: commandKey, Name: "Dev server", Project: commandFor, Texts: drive.CommandTexts{Windows: "pnpm dev", Unix: "pnpm dev"}}
	if cmd := read("thread-run"); cmd.ID != commandOrder || cmd.Run != dev {
		t.Errorf("run %+v", cmd)
	}
	again := drive.RunOrder{Key: drive.KeySetup, Project: commandFor, Texts: drive.CommandTexts{Windows: "pnpm dev"}}
	if cmd := read("thread-run-setup"); cmd.Run != again {
		t.Errorf("setup again %+v", cmd)
	}
	if cmd := read("thread-run-answer"); cmd.ID != commandOrder || cmd.RunAnswer != (drive.RunAnswer{Run: commandRun, Do: "agree", Text: "pnpm install"}) {
		t.Errorf("answer %+v", cmd)
	}
	if cmd := read("thread-run-answer-stop"); cmd.RunAnswer != (drive.RunAnswer{Run: commandRun, Do: "stop"}) {
		t.Errorf("stop %+v", cmd)
	}
	if cmd := read("thread-runs-ack"); cmd.Rev != 4 {
		t.Errorf("ack %+v", cmd)
	}
}

// No text or name of a command is in a log, whoever sent it.
func TestACommandsTextIsNeverLogged(t *testing.T) {
	var said strings.Builder
	log := func(format string, args ...any) { fmt.Fprintf(&said, format+"\n", args...) }
	threads, err := drive.Open(drive.Options{Home: t.TempDir(), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	defer threads.Close()
	for _, name := range []string{"thread-setup", "thread-run", "thread-run-answer"} {
		raw, _ := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		cmd, err := ParseCommand(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		runThreadCommand(Options{Log: log}, threads, cmd)
	}
	if text := said.String(); !strings.Contains(text, commandThread) || strings.Contains(text, "pnpm") || strings.Contains(text, "Dev server") {
		t.Errorf("logged %q", text)
	}
}
