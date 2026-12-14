package hook

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/usage"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

const claudeStop = `{"session_id":"sess-1","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop"}`
const cursorStop = `{"conversation_id":"conv-9","session_id":"conv-9","hook_event_name":"stop","cursor_version":"3.33.23","workspace_roots":["/Users/ada/code/acme-web"]}`

type starter struct{ calls int }

func (s *starter) start() error { s.calls++; return nil }

// An API address that never answers: the hook must not notice, since it never touches the network.
func linkedHome(t *testing.T) string {
	home := t.TempDir()
	err := credentials.Save(home, credentials.Credentials{API: "http://10.255.255.1:9", Token: "mima_test", MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func run(home, via, input string, s *starter) string {
	var out bytes.Buffer
	Run(Options{
		Via:         via,
		Stdin:       strings.NewReader(input),
		Stdout:      &out,
		Home:        home,
		Now:         func() time.Time { return t0 },
		NewID:       func() string { return "evt_test" },
		StartSender: s.start,
	})
	return out.String()
}

func queued(t *testing.T, home string) []event.Event {
	t.Helper()
	files, err := spool.Take(spool.Dir(home))
	if err != nil {
		t.Fatal(err)
	}
	var events []event.Event
	for _, path := range files {
		lines, _, _ := spool.ReadFrom(path, 0)
		for _, line := range lines {
			var ev event.Event
			if err := json.Unmarshal(line, &ev); err != nil {
				t.Fatal(err)
			}
			events = append(events, ev)
		}
	}
	return events
}

func TestTheHookQueuesAndStartsASenderWithoutWaitingForTheNetwork(t *testing.T) {
	home := linkedHome(t)
	s := &starter{}
	started := time.Now()
	out := run(home, event.ViaClaude, claudeStop, s)
	if took := time.Since(started); took > 50*time.Millisecond {
		t.Errorf("the hook took %v", took)
	}
	if out != "" {
		t.Errorf("a Claude Code hook printed %q", out)
	}
	if s.calls != 1 {
		t.Errorf("sender started %d times, want once", s.calls)
	}
	events := queued(t, home)
	if len(events) != 1 || events[0].Kind != "stop" || events[0].Tool != "claude-code" || events[0].At != "2026-12-07T12:00:00Z" {
		t.Errorf("queued %+v", events)
	}
}

func TestTheHookLeavesTheSpoolToARunningSender(t *testing.T) {
	home := linkedHome(t)
	if _, ok, _ := spool.TryLock(spool.Dir(home), t0.Add(-10*time.Second)); !ok {
		t.Fatal("could not take the lock")
	}
	s := &starter{}
	run(home, event.ViaClaude, claudeStop, s)
	if s.calls != 0 {
		t.Errorf("started a second sender while one holds the lock")
	}
	if len(queued(t, home)) != 1 {
		t.Error("the event was not queued")
	}
}

func TestTheCursorHookAnswersAnEmptyObject(t *testing.T) {
	home := linkedHome(t)
	s := &starter{}
	if out := run(home, event.ViaCursor, cursorStop, s); out != "{}" {
		t.Errorf("printed %q, want {}", out)
	}
	if events := queued(t, home); len(events) != 1 || events[0].Tool != "cursor" {
		t.Errorf("queued %+v", events)
	}
}

// Cursor also runs the Claude Code plugin's hooks: that copy is dropped, so each event is queued once.
func TestAClaudeCodeHookInsideCursorQueuesNothing(t *testing.T) {
	home := linkedHome(t)
	s := &starter{}
	run(home, event.ViaClaude, cursorStop, s)
	run(home, event.ViaCursor, cursorStop, s)
	if events := queued(t, home); len(events) != 1 || events[0].Tool != "cursor" {
		t.Errorf("queued %+v, want the Cursor plugin's event only", events)
	}
}

func TestTheHookQueuesNothingOnAnUnlinkedMachine(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"never linked": func(t *testing.T) string { return t.TempDir() },
		"refused by the server": func(t *testing.T) string {
			home := linkedHome(t)
			id := "m1"
			_ = state.Save(home, state.State{UnlinkedMachine: &id})
			return home
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			home := setup(t)
			s := &starter{}
			if out := run(home, event.ViaCursor, cursorStop, s); out != "{}" {
				t.Errorf("printed %q", out)
			}
			if s.calls != 0 || spool.Count(spool.Dir(home)) != 0 {
				t.Errorf("queued %d events, started %d senders", spool.Count(spool.Dir(home)), s.calls)
			}
		})
	}
}

func TestTheHookNeverFailsTheAgent(t *testing.T) {
	home := linkedHome(t)
	for _, input := range []string{"", "not json", `{"hook_event_name":"afterFileEdit"}`} {
		s := &starter{}
		if out := run(home, event.ViaClaude, input, s); out != "" {
			t.Errorf("%q: Claude Code hook printed %q", input, out)
		}
		if out := run(home, event.ViaCursor, input, s); out != "{}" {
			t.Errorf("%q: Cursor hook printed %q", input, out)
		}
	}

	var out bytes.Buffer
	Run(Options{
		Via:         event.ViaCursor,
		Stdin:       strings.NewReader(cursorStop),
		Stdout:      &out,
		Home:        home,
		Now:         func() time.Time { return t0 },
		NewID:       func() string { panic("boom") },
		StartSender: func() error { return nil },
	})
	if out.String() != "{}" {
		t.Errorf("after a panic, printed %q", out.String())
	}
}

func TestTheHookNotesTheTranscriptOnlyWhileTheChatIsShared(t *testing.T) {
	const withTranscript = `{"session_id":"sess-1","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop","transcript_path":"/Users/ada/.claude/projects/x/sess-1.jsonl"}`
	home := linkedHome(t)
	run(home, event.ViaClaude, withTranscript, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json")); len(notes) != 0 {
		t.Fatalf("noted while not shared: %v", notes)
	}
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaClaude, withTranscript, &starter{})
	notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json"))
	if len(notes) != 1 {
		t.Fatalf("notes: %v", notes)
	}
	// The event itself still carries no path.
	for _, ev := range queued(t, home) {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "jsonl") || strings.Contains(string(raw), "/Users") {
			t.Errorf("an event carries a path: %s", raw)
		}
	}
	// Cursor's transcript is noted too (MIM-23).
	run(home, event.ViaCursor, `{"conversation_id":"c1","hook_event_name":"stop","cursor_version":"3","transcript_path":"/Users/ada/.cursor/c1.jsonl"}`, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json")); len(notes) != 2 {
		t.Errorf("Cursor's transcript was not noted: %v", notes)
	}
}

func TestTheHookNotesTheTranscriptForUsageOnlyWhileTheTeamAllowsIt(t *testing.T) {
	const withTranscript = `{"session_id":"sess-1","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop","transcript_path":"/Users/ada/.claude/projects/x/sess-1.jsonl"}`
	home := linkedHome(t)
	run(home, event.ViaClaude, withTranscript, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json")); len(notes) != 0 {
		t.Fatalf("noted before the server said Usage is on: %v", notes)
	}
	if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: false}}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaClaude, withTranscript, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json")); len(notes) != 0 {
		t.Fatalf("noted while Usage is off: %v", notes)
	}
	if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaClaude, withTranscript, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json")); len(notes) != 1 {
		t.Fatalf("notes: %v", notes)
	}
	if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json")); len(notes) != 0 {
		t.Errorf("Usage noted the chat too: %v", notes)
	}
}

func TestACloudSessionIsKnownByItsRemoteID(t *testing.T) {
	for _, tc := range []struct{ remote, want string }{
		{"cse_01AbCdEfGh23456789", "cse_01AbCdEfGh23456789"},
		{"", "sess-1"},
		{"not an id", "sess-1"},
	} {
		home := linkedHome(t)
		var out bytes.Buffer
		Run(Options{
			Via:           event.ViaClaude,
			Stdin:         strings.NewReader(claudeStop),
			Stdout:        &out,
			Home:          home,
			Now:           func() time.Time { return t0 },
			NewID:         func() string { return "evt_test" },
			StartSender:   (&starter{}).start,
			RemoteSession: tc.remote,
		})
		events := queued(t, home)
		if len(events) != 1 || events[0].Session != tc.want {
			t.Errorf("remote %q: queued %+v, want session %q", tc.remote, events, tc.want)
		}
	}
}

// MIM-49: the editor's stop with token counts is held for flush only while Usage is on; the event is queued as before
// and the hook still answers {}.
func TestTheHookHoldsTheEditorsTurnUsageOnlyWhileTheTeamAllowsIt(t *testing.T) {
	const withUsage = `{"conversation_id":"conv-9","generation_id":"gen-2","session_id":"conv-9","hook_event_name":"stop","cursor_version":"3.34.14","workspace_roots":["/Users/ada/code/acme-web"],"status":"completed","loop_count":3,"model":"grok-4.7-medium","input_tokens":1200,"output_tokens":80,"cache_read_tokens":900,"cache_write_tokens":0}`
	home := linkedHome(t)
	held := func() []string {
		files, _ := filepath.Glob(filepath.Join(usage.Dir(home), "pending", "*.json"))
		return files
	}
	run(home, event.ViaCursor, withUsage, &starter{})
	if files := held(); len(files) != 0 {
		t.Fatalf("held before the server said Usage is on: %v", files)
	}
	if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}}); err != nil {
		t.Fatal(err)
	}
	if out := run(home, event.ViaCursor, withUsage, &starter{}); out != "{}" {
		t.Errorf("answered %q", out)
	}
	if files := held(); len(files) != 1 {
		t.Fatalf("held: %v", files)
	}
	if events := queued(t, home); len(events) != 2 || events[1].Kind != "stop" {
		t.Errorf("events: %+v", events)
	}
}
