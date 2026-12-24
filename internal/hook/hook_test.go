package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/folders"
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

// rooted finds a transcript's absolute path in a hook's input.
var rooted = regexp.MustCompile(`"(transcript_path|transcriptPath)":"/`)

func run(home, via, input string, s *starter) string {
	if runtime.GOOS == "windows" {
		// Absolute there too, where a path needs its drive.
		input = rooted.ReplaceAllString(input, `"$1":"C:/`)
	}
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

// MIM-38: with folders declared, an agent outside them queues nothing and notes no transcript; one in a sub-folder
// does. The Claude Code hook, the editor's and the grok terminal's go through the same check.
func TestTheHookDropsAgentsOutsideTheDeclaredFolders(t *testing.T) {
	home := linkedHome(t)
	acme := filepath.Join(t.TempDir(), "acme")
	if err := os.MkdirAll(filepath.Join(acme, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := folders.Add(home, acme); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(home, state.State{Chat: true, Scope: &state.Scope{Activity: true, Usage: true, Chat: true}}); err != nil {
		t.Fatal(err)
	}
	side := filepath.Join(t.TempDir(), "side-project")
	inputs := func(dir string) []struct{ via, raw string } {
		d, _ := json.Marshal(dir)
		return []struct{ via, raw string }{
			{event.ViaClaude, `{"session_id":"s1","cwd":` + string(d) + `,"hook_event_name":"Stop","transcript_path":"/tmp/x/s1.jsonl"}`},
			{event.ViaCursor, `{"conversation_id":"c1","hook_event_name":"stop","cursor_version":"3","workspace_roots":[` + string(d) + `],"transcript_path":"/tmp/x/c1.jsonl","model":"m","input_tokens":1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0,"generation_id":"g"}`},
			{event.ViaClaude, `{"session_id":"g1","cwd":` + string(d) + `,"hook_event_name":"UserPromptSubmit","hookEventName":"UserPromptSubmit"}`},
		}
	}
	s := &starter{}
	for _, in := range inputs(side) {
		run(home, in.via, in.raw, s)
	}
	if events := queued(t, home); len(events) != 0 {
		t.Fatalf("queued outside the folders: %+v", events)
	}
	for _, dir := range []string{chat.Dir(home), usage.Dir(home)} {
		if notes, _ := filepath.Glob(filepath.Join(dir, "*", "*.json")); len(notes) != 0 {
			t.Errorf("held outside the folders: %v", notes)
		}
		if notes, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(notes) != 0 {
			t.Errorf("noted outside the folders: %v", notes)
		}
	}
	if s.calls != 0 {
		t.Errorf("a sender was started %d times for nothing", s.calls)
	}
	for _, in := range inputs(filepath.Join(acme, "api")) {
		run(home, in.via, in.raw, s)
	}
	if events := queued(t, home); len(events) != 3 {
		t.Fatalf("queued in a sub-folder: %+v", events)
	}
	if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json")); len(notes) != 2 {
		t.Errorf("chat notes in a sub-folder: %v", notes)
	}
}

// A session noted while it was inside the folders stops being read once its agent works outside them.
func TestTheHookForgetsASessionThatLeavesTheFolders(t *testing.T) {
	home := linkedHome(t)
	acme := t.TempDir()
	_, _, _ = folders.Add(home, acme)
	_ = state.Save(home, state.State{Chat: true, Scope: &state.Scope{Activity: true, Usage: true, Chat: true}})
	in := func(dir string) string {
		d, _ := json.Marshal(dir)
		return `{"session_id":"s1","cwd":` + string(d) + `,"hook_event_name":"Stop","transcript_path":"/tmp/x/s1.jsonl"}`
	}
	run(home, event.ViaClaude, in(acme), &starter{})
	if notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json")); len(notes) != 1 {
		t.Fatalf("usage notes: %v", notes)
	}
	run(home, event.ViaClaude, in(t.TempDir()), &starter{})
	for _, dir := range []string{chat.Dir(home), usage.Dir(home)} {
		if notes, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(notes) != 0 {
			t.Errorf("still noted after leaving the folders: %v", notes)
		}
	}
}

// Under "only declared folders", a machine with none queues nothing, but starts a sender now and then so that it learns
// when the owner changes the team's choice. With no folder and "everything sends", it queues as before.
func TestAMachineWithNoFolderSendsNothingWhenTheTeamWantsDeclaredFolders(t *testing.T) {
	home := linkedHome(t)
	_ = state.Save(home, state.State{Scope: &state.Scope{Activity: true, Folders: "all"}})
	run(home, event.ViaClaude, claudeStop, &starter{})
	if events := queued(t, home); len(events) != 1 {
		t.Fatalf("everything sends: queued %+v", events)
	}
	home = linkedHome(t)
	recent := &state.Send{At: t0.Add(-time.Minute), Result: "accepted"}
	_ = state.Save(home, state.State{LastSend: recent, Scope: &state.Scope{Activity: true, Folders: "declared"}})
	s := &starter{}
	run(home, event.ViaClaude, claudeStop, s)
	if events := queued(t, home); len(events) != 0 {
		t.Fatalf("declared only, no folder: queued %+v", events)
	}
	if s.calls != 0 {
		t.Errorf("asked the server again a minute after the last answer")
	}
	stale := &state.Send{At: t0.Add(-RefreshAfter), Result: "accepted"}
	_ = state.Save(home, state.State{LastSend: stale, Scope: &state.Scope{Activity: true, Folders: "declared"}})
	run(home, event.ViaClaude, claudeStop, s)
	if s.calls != 1 {
		t.Errorf("did not ask the server for the team's choices after %v", RefreshAfter)
	}
}

// A Claude Code cloud environment works for the team: the folder rule does not apply to it (decision 0050).
func TestACloudEnvironmentIsExemptFromTheFolders(t *testing.T) {
	home := linkedHome(t)
	_ = state.Save(home, state.State{Scope: &state.Scope{Activity: true, Folders: "declared"}})
	var out bytes.Buffer
	Run(Options{
		Via: event.ViaClaude, Stdin: strings.NewReader(claudeStop), Stdout: &out, Home: home,
		Now: func() time.Time { return t0 }, NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start,
		RemoteSession: "cse_01AbCdEfGh23456789",
	})
	if events := queued(t, home); len(events) != 1 {
		t.Fatalf("cloud: queued %+v", events)
	}
}

// MIM-32: Codex reads plain stdout as context for the model, so its hook prints nothing at all.
const codexPrompt = `{"session_id":"019b-codex","transcript_path":"/Users/ada/.codex/sessions/rollout.jsonl","cwd":"/Users/ada/code/acme-api","hook_event_name":"UserPromptSubmit","model":"gpt-5.3-codex","turn_id":"turn-1","prompt":"Fix the login bug"}`
const codexTool = `{"session_id":"019b-codex","cwd":"/Users/ada/code/acme-api","hook_event_name":"PreToolUse","model":"gpt-5.3-codex","turn_id":"turn-1","tool_name":"Bash","tool_use_id":"call_7","tool_input":{"command":"echo SECRET"}}`
const codexStop = `{"session_id":"019b-codex","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop","model":"gpt-5.3-codex","turn_id":"turn-1","stop_hook_active":false,"last_assistant_message":"Fixed: the token was compared before trimming."}`
const codexRequest = `{"session_id":"019b-codex","cwd":"/Users/ada/code/acme-api","hook_event_name":"PostModelRequest","model":"gpt-5.3-codex","turn_id":"turn-1","thread_id":"th","request_id":"req-1","attempt_number":1,"kind":"sampling","status":"completed","error":null,"response_id":"resp_1","transcript_path":null,"token_usage":{"input_tokens":1200,"cached_input_tokens":800,"output_tokens":300,"reasoning_output_tokens":100,"total_tokens":1500}}`

func TestTheCodexHookPrintsNothing(t *testing.T) {
	home := linkedHome(t)
	for _, in := range []string{codexPrompt, codexTool, codexStop, codexRequest, `not json`} {
		if out := run(home, event.ViaCodex, in, &starter{}); out != "" {
			t.Errorf("printed %q", out)
		}
	}
	events := queued(t, home)
	if len(events) != 3 || events[0].Tool != "codex" || events[0].Kind != "prompt-submit" || events[2].Kind != "stop" {
		t.Errorf("queued %+v", events)
	}
}

// Codex's PostModelRequest queues no event: it only holds the request's counts, and only while Usage is on.
func TestTheCodexHookHoldsEachRequestsUsageOnlyWhileTheTeamAllowsIt(t *testing.T) {
	home := linkedHome(t)
	held := func() []string {
		files, _ := filepath.Glob(filepath.Join(usage.Dir(home), "pending", "*.json"))
		return files
	}
	run(home, event.ViaCodex, codexRequest, &starter{})
	if files := held(); len(files) != 0 {
		t.Fatalf("held before the server said Usage is on: %v", files)
	}
	if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaCodex, codexRequest, &starter{})
	files := held()
	if len(files) != 1 {
		t.Fatalf("held: %v", files)
	}
	raw, _ := os.ReadFile(files[0])
	var batch usage.Batch
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	if batch.Tool != "codex" || batch.Session != "019b-codex" || len(batch.Replies) != 1 {
		t.Fatalf("batch %+v", batch)
	}
	r := batch.Replies[0]
	if r.ID != "resp_1" || r.Model != "gpt-5.3-codex" || r.Input != 400 || r.CacheRead != 800 || r.Output != 300 {
		t.Errorf("reply %+v", r)
	}
	if events := queued(t, home); len(events) != 0 {
		t.Errorf("a model request queued events: %+v", events)
	}
}

// The chat comes from Codex's hooks (decision 0054): prompt, tool names, last reply. A tool's input never.
func TestTheCodexHookRecordsTheChatOnlyWhileItIsShared(t *testing.T) {
	home := linkedHome(t)
	run(home, event.ViaCodex, codexPrompt, &starter{})
	if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*")); len(notes) != 0 {
		t.Fatalf("recorded before the chat was shared: %v", notes)
	}
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{codexPrompt, codexTool, codexStop} {
		run(home, event.ViaCodex, in, &starter{})
	}
	logs, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.codex.jsonl"))
	notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json"))
	if len(logs) != 1 || len(notes) != 1 {
		t.Fatalf("logs %v, notes %v", logs, notes)
	}
	raw, _ := os.ReadFile(logs[0])
	if strings.Contains(string(raw), "SECRET") {
		t.Errorf("a tool's input reached the log: %s", raw)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{`"role":"prompt","text":"Fix the login bug"`, `"role":"tool","text":"Bash"`, `"role":"reply","text":"Fixed: the token`}
	if len(lines) != 3 {
		t.Fatalf("lines: %v", lines)
	}
	for i, w := range want {
		if !strings.Contains(lines[i], w) {
			t.Errorf("line %d = %s, want %s", i, lines[i], w)
		}
	}
	if info, _ := os.Stat(logs[0]); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v", info.Mode().Perm())
	}
}

// A Claude Code cloud session keeps no transcript on disk (MIM-58): while the chat is shared, its hooks give the chat.
func TestAClaudeCloudHookRecordsTheChatFromItsHooks(t *testing.T) {
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	inputs := []string{
		`{"session_id":"c1","hook_event_name":"UserPromptSubmit","cwd":"/home/user/app","transcript_path":"/root/.claude/projects/x/c1.jsonl","prompt":"Ship it"}`,
		`{"session_id":"c1","hook_event_name":"PreToolUse","cwd":"/home/user/app","tool_name":"Bash","tool_use_id":"toolu_1","tool_input":{"command":"SECRET"}}`,
		`{"session_id":"c1","hook_event_name":"Stop","cwd":"/home/user/app","last_assistant_message":"Done."}`,
	}
	for _, in := range inputs {
		var out bytes.Buffer
		Run(Options{
			Via: event.ViaClaude, Stdin: strings.NewReader(in), Stdout: &out, Home: home,
			Now: func() time.Time { return t0 }, NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start,
			Remote: true,
		})
		if out.Len() != 0 {
			t.Fatalf("printed %q", out.String())
		}
	}
	logs, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.claude-code.jsonl"))
	notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json"))
	if len(logs) != 1 || len(notes) != 1 {
		t.Fatalf("logs %v, notes %v", logs, notes)
	}
	raw, _ := os.ReadFile(logs[0])
	if strings.Contains(string(raw), "SECRET") {
		t.Errorf("a tool's input reached the log: %s", raw)
	}
	for _, w := range []string{`"role":"prompt","text":"Ship it"`, `"role":"tool","text":"Bash"`, `"role":"reply","text":"Done."`} {
		if !strings.Contains(string(raw), w) {
			t.Errorf("log %s lacks %s", raw, w)
		}
	}
	note, _ := os.ReadFile(notes[0])
	if !strings.Contains(string(note), `"tool":"claude-code"`) || !strings.Contains(string(note), `"hooks":true`) {
		t.Errorf("note %s", note)
	}
}

// On a computer, the transcript is noted as before.
func TestALocalClaudeHookStillNotesTheTranscript(t *testing.T) {
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaClaude, `{"session_id":"l1","hook_event_name":"UserPromptSubmit","cwd":"/tmp","transcript_path":"/Users/x/.claude/projects/p/l1.jsonl","prompt":"Hi"}`, &starter{})
	if logs, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.jsonl")); len(logs) != 0 {
		t.Fatalf("a log was written: %v", logs)
	}
	notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.json"))
	if len(notes) != 1 {
		t.Fatalf("notes %v", notes)
	}
	note, _ := os.ReadFile(notes[0])
	if !strings.Contains(string(note), "/Users/x/.claude/projects/p/l1.jsonl") || strings.Contains(string(note), "hooks") {
		t.Errorf("note %s", note)
	}
}

// MIM-65: Gemini CLI reads a hook's stdout as JSON, and its stderr when stdout is empty: its hook prints {}.
const geminiPrompt = `{"session_id":"g-sess","transcript_path":"/Users/ada/.gemini/tmp/h/chats/session-1.jsonl","cwd":"/Users/ada/code/acme-api","hook_event_name":"BeforeAgent","timestamp":"2026-12-15T10:00:00Z","prompt":"Fix the login bug"}`
const geminiTool = `{"session_id":"g-sess","transcript_path":"/Users/ada/.gemini/tmp/h/chats/session-1.jsonl","cwd":"/Users/ada/code/acme-api","hook_event_name":"BeforeTool","timestamp":"2026-12-15T10:00:01Z","tool_name":"run_shell_command","tool_input":{"command":"echo SECRET"}}`
const geminiStop = `{"session_id":"g-sess","transcript_path":"/Users/ada/.gemini/tmp/h/chats/session-1.jsonl","cwd":"/Users/ada/code/acme-api","hook_event_name":"AfterAgent","timestamp":"2026-12-15T10:00:02Z","prompt":"Fix the login bug","prompt_response":"Fixed: the token was compared before trimming.","stop_hook_active":false}`

func TestTheGeminiHookPrintsAnEmptyObject(t *testing.T) {
	home := linkedHome(t)
	for _, in := range []string{geminiPrompt, geminiTool, geminiStop, `not json`} {
		if out := run(home, event.ViaGemini, in, &starter{}); out != "{}" {
			t.Errorf("printed %q", out)
		}
	}
	events := queued(t, home)
	if len(events) != 3 || events[0].Tool != "gemini" || events[0].Kind != "prompt-submit" || events[2].Kind != "stop" {
		t.Errorf("queued %+v", events)
	}
}

// The chat comes from Gemini CLI's hooks (decision 0061): prompt, tool names, final reply. A tool's input never.
func TestTheGeminiHookRecordsTheChatFromItsHooks(t *testing.T) {
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{geminiPrompt, geminiTool, geminiStop} {
		run(home, event.ViaGemini, in, &starter{})
	}
	logs, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.gemini.jsonl"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	raw, _ := os.ReadFile(logs[0])
	text := string(raw)
	if strings.Contains(text, "SECRET") || !strings.Contains(text, "Fix the login bug") ||
		!strings.Contains(text, "run_shell_command") || !strings.Contains(text, "compared before trimming") {
		t.Errorf("log: %s", raw)
	}
}

// Gemini's usage comes from its session file, noted while Usage is on (decision 0061); nothing is held from a hook.
func TestTheGeminiHookNotesItsSessionFileForUsage(t *testing.T) {
	home := linkedHome(t)
	if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}}); err != nil {
		t.Fatal(err)
	}
	run(home, event.ViaGemini, geminiPrompt, &starter{})
	notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json"))
	if len(notes) != 1 {
		t.Fatalf("notes %v", notes)
	}
	raw, _ := os.ReadFile(notes[0])
	if !strings.Contains(string(raw), `"tool":"gemini"`) || !strings.Contains(string(raw), "session-1.jsonl") {
		t.Errorf("note %s", raw)
	}
}

// MIM-67: Antigravity's hooks carry the person's prompt (lastUserInput) on every event; it never reaches an event, and
// the hook prints {}.
const agyBase = `"conversationId":"3b6f1d2e-9a4c-4f7e-8b1d-5c2e7a9f0d41","cwd":"/Users/ada/code/acme-api","transcriptPath":"/Users/ada/.gemini/antigravity-cli/brain/3b6f1d2e-9a4c-4f7e-8b1d-5c2e7a9f0d41/.system_generated/logs/transcript.jsonl","modelName":"gemini-4-hydrogen-high","lastUserInput":"SECRET prompt"`
const agyPrompt = `{` + agyBase + `,"hookEventName":"PreInvocation","invocationNum":0,"initialNumSteps":1}`
const agyTool = `{` + agyBase + `,"hookEventName":"PreToolUse","toolCall":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2","name":"run_command","args":{"CommandLine":"SECRET"}}}`
const agyStop = `{` + agyBase + `,"hookEventName":"Stop","fullyIdle":true,"continuationActive":false}`

func TestTheAntigravityHookPrintsAnEmptyObjectAndQueuesNoPrompt(t *testing.T) {
	home := linkedHome(t)
	for _, in := range []string{agyPrompt, agyTool, agyStop, `not json`} {
		if out := run(home, event.ViaAntigravity, in, &starter{}); out != "{}" {
			t.Errorf("printed %q", out)
		}
	}
	events := queued(t, home)
	if len(events) != 3 || events[0].Tool != "antigravity" || events[0].Kind != "prompt-submit" ||
		events[1].Kind != "tool-start" || events[2].Kind != "stop" {
		t.Errorf("queued %+v", events)
	}
	if raw, _ := json.Marshal(events); strings.Contains(string(raw), "SECRET") {
		t.Errorf("queued content: %s", raw)
	}
}

// While shared, the prompt and tool names go to the session's log and the transcript is noted for its replies; while
// Usage is on, the transcript is noted for usage.
func TestTheAntigravityHookNotesItsChatAndUsage(t *testing.T) {
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true, Scope: &state.Scope{Activity: true, Usage: true, Chat: true}}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{agyPrompt, agyTool} {
		run(home, event.ViaAntigravity, in, &starter{})
	}
	logs, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*.antigravity.jsonl"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	raw, _ := os.ReadFile(logs[0])
	if !strings.Contains(string(raw), "SECRET prompt") || !strings.Contains(string(raw), "run_command") || strings.Contains(string(raw), "CommandLine") {
		t.Errorf("log: %s", raw)
	}
	notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*.json"))
	if len(notes) != 1 {
		t.Fatalf("usage notes %v", notes)
	}
	if raw, _ := os.ReadFile(notes[0]); !strings.Contains(string(raw), `"tool":"antigravity"`) {
		t.Errorf("usage note %s", raw)
	}
}

// A thread driven from Mimamori is known by its own id, for its activity and usage (MIM-77, decisions 0078 and
// 0083); its chat is never noted (0065). only Antigravity's and Codex's, and only by an id as the server makes them.
func TestADrivenAntigravityThreadIsKnownByItsID(t *testing.T) {
	const thread, own = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "3b6f1d2e-9a4c-4f7e-8b1d-5c2e7a9f0d41"
	for _, tc := range []struct{ via, input, thread, want string }{
		{event.ViaAntigravity, agyPrompt, thread, thread},
		{event.ViaAntigravity, agyPrompt, "", own},
		{event.ViaAntigravity, agyPrompt, "../" + thread, own},
		{event.ViaAntigravity, agyPrompt, "not an id", own},
		{event.ViaCodex, codexPrompt, thread, thread},
		{event.ViaCodex, codexPrompt, "", "019b-codex"},
		{event.ViaClaude, claudeStop, thread, "sess-1"},
	} {
		home := linkedHome(t)
		if err := state.Save(home, state.State{Chat: true, Scope: &state.Scope{Activity: true, Usage: true, Chat: true}}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		// A path that is absolute on this system too.
		input := strings.Replace(tc.input, "/Users/ada/.gemini", filepath.ToSlash(t.TempDir()), 1)
		Run(Options{Via: tc.via, Stdin: strings.NewReader(input), Stdout: &out, Home: home, Now: func() time.Time { return t0 },
			NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start, Thread: tc.thread})
		events := queued(t, home)
		if len(events) != 1 || events[0].Session != tc.want {
			t.Errorf("%s with %q: queued %+v, want session %q", tc.via, tc.thread, events, tc.want)
		}
		if tc.via != event.ViaAntigravity {
			continue
		}
		driven := tc.want == thread
		for _, dir := range []string{chat.Dir(home), usage.Dir(home)} {
			notes, _ := filepath.Glob(filepath.Join(dir, "*.json"))
			if driven && dir == chat.Dir(home) {
				if len(notes) != 0 {
					t.Errorf("%q: chat noted %v", tc.thread, notes)
				}
				continue
			}
			if len(notes) != 1 {
				t.Fatalf("notes %v", notes)
			}
			if raw, _ := os.ReadFile(notes[0]); !strings.Contains(string(raw), `"session":"`+tc.want+`"`) {
				t.Errorf("%q: note %s", tc.thread, raw)
			}
		}
	}
}

// MIM-189: `mima serve` checks its gate with a line of its own before each prompt, which agy's hooks hear as a turn. It
// is no prompt of the member's: it counts for none, and shows no turn that ended.
func TestTheAntigravityHookIgnoresTheCheckOfADrivenTurn(t *testing.T) {
	const check = "mimamori-check w0rd"
	start := strings.Replace(agyPrompt, "PreInvocation", "SessionStart", 1)
	for _, said := range []string{check + ": nothing to answer.", "/plan " + check + ": nothing to answer."} {
		home := linkedHome(t)
		with := func(in string) string { return strings.Replace(in, "SECRET prompt", said, 1) }
		for _, c := range []struct{ input, check string }{
			{with(start), check}, {with(agyPrompt), check}, {with(agyStop), check},
			{agyPrompt, check}, {agyStop, check},
		} {
			var out bytes.Buffer
			Run(Options{Via: event.ViaAntigravity, Stdin: strings.NewReader(c.input), Stdout: &out, Home: home,
				Now: func() time.Time { return t0 }, NewID: func() string { return "evt_test" },
				StartSender: (&starter{}).start, Check: c.check})
			if out.String() != "{}" {
				t.Errorf("printed %q", out.String())
			}
		}
		var got []string
		for _, ev := range queued(t, home) {
			got = append(got, ev.Kind)
		}
		if strings.Join(got, ",") != "session-start,prompt-submit,stop" {
			t.Errorf("%q: queued %v", said, got)
		}
	}
	// Without a turn's check, nothing is left out.
	home := linkedHome(t)
	run(home, event.ViaAntigravity, strings.Replace(agyPrompt, "SECRET prompt", check, 1), &starter{})
	if events := queued(t, home); len(events) != 1 {
		t.Errorf("queued %+v", events)
	}
}
