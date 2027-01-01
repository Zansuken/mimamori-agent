package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

// The test binary stands for `claude` when MIMA_FAKE_CLAUDE names a file: it records its arguments, folder and prompt
// there, then plays the scenario its prompt's first word names.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "closed-gate" {
		os.Exit(ClosedGate(os.Args[2], os.Stdin, os.Stdout, os.Stderr))
	}
	switch os.Getenv("MIMA_FAKE_ROLE") {
	case "middle":
		// As Git Bash does: start the command, then leave it behind, so its parent is gone.
		sleeper := exec.Command(os.Args[0])
		sleeper.Env = append(os.Environ(), "MIMA_FAKE_ROLE=sleeper")
		_ = sleeper.Start()
		os.Exit(0)
	case "sleeper":
		_ = os.WriteFile(os.Getenv("MIMA_FAKE_PID"), []byte(fmt.Sprint(os.Getpid())), 0o600)
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	if dir := os.Getenv("MIMA_FAKE_GH"); dir != "" && len(os.Args) > 1 && (os.Args[1] == "pr" || os.Args[1] == "api") {
		os.Exit(fakegh.Play(dir))
	}
	if hold := os.Getenv("MIMA_FAKE_HOLD"); hold != "" && slices.ContainsFunc(os.Args[1:], func(arg string) bool {
		return oneOf(arg, []string{"app-server", "acp", "agent"})
	}) {
		holdHere(hold)
	}
	// Codex is started as its app server: the same run may play Claude Code otherwise (handover_test.go).
	if record := os.Getenv("MIMA_FAKE_CODEX"); record != "" && (os.Getenv("MIMA_FAKE_CLAUDE") == "" || slices.Contains(os.Args[1:], "app-server")) {
		os.Exit(playCodex(record))
	}
	if record := os.Getenv("MIMA_FAKE_PI"); record != "" {
		os.Exit(playPi(record))
	}
	if len(os.Args) == 3 && os.Args[1] == "agy-gate" {
		os.Exit(AntigravityGate(os.Getenv(AntigravityGateEnv), os.Args[2], os.Stdin, os.Stdout))
	}
	if len(os.Args) >= 2 && os.Args[1] == "helpers" {
		os.Exit(HelperTools("test", strings.Join(os.Args[2:], " "), os.Getenv(HelpersSocketEnv), os.Getenv(HelpersKeyEnv), os.Stdin, os.Stdout))
	}
	if len(os.Args) == 2 && os.Args[1] == "grok-gate" {
		os.Exit(GrokGate(os.Getenv(GrokGateEnv), os.Stdin, os.Stdout))
	}
	if record := os.Getenv("MIMA_FAKE_GROK"); record != "" {
		os.Exit(playGrok(record))
	}
	if record := os.Getenv("MIMA_FAKE_OPENCODE2"); record != "" {
		os.Exit(playOpenCode2(record))
	}
	if record := os.Getenv("MIMA_FAKE_OPENCODE"); record != "" {
		os.Exit(playOpenCode(record))
	}
	if record := os.Getenv("MIMA_FAKE_AGY"); record != "" {
		os.Exit(playAgy(record))
	}
	if record := os.Getenv("MIMA_FAKE_CLAUDE"); record != "" {
		os.Exit(fakeClaude(record))
	}
	temp, _ := lands(os.TempDir())
	levels = func(name string) []string {
		return slices.DeleteFunc(lineage(name), func(at string) bool { return !under(temp, at) || sameName(at, temp) })
	}
	os.Exit(m.Run())
}

const (
	id      = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	otherID = "7a1f0c2e-3b4d-4c5e-8f60-1a2b3c4d5e6f"
	ghToken = "ghp_aaaaBBBBccccDDDDeeeeFFFFgggg0000hhhh"
)

type invocation struct {
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
	// Prompt is the first line on stdin; Text, the text of its message.
	Prompt string `json:"prompt"`
	Text   string `json:"text"`
	// Driven is DrivenEnv as the run got it: its hook notes no chat then. Thread and Session are ThreadEnv and SessionEnv.
	Driven  string `json:"driven"`
	Thread  string `json:"thread"`
	Session string `json:"session"`
	// Effort is the machine's own CLAUDE_CODE_EFFORT_LEVEL as the run got it.
	Effort string `json:"effort"`
	// Memory is why the run would keep Claude Code's own notes, "" when it wouldn't (claude_memory_test.go).
	Memory string `json:"memory"`
}

func fakeClaude(record string) int {
	if slices.Contains(os.Args, "--version") {
		fmt.Println("2.1.358 (Claude Code)")
		return 0
	}
	if slices.Contains(os.Args, "--help") {
		if how := os.Getenv("MIMA_FAKE_CLAUDE_HELP"); how != "" {
			return claudeHelps(how, record)
		}
		// An older one doesn't know the last flag.
		fmt.Println("  --append-system-prompt <prompt>")
		if os.Getenv("MIMA_FAKE_CLAUDE_OLD") == "" {
			fmt.Println("  --system-prompt-snapshot <on|off>")
		}
		return 0
	}
	stdin := bufio.NewReader(os.Stdin)
	line, _ := stdin.ReadString('\n')
	var sent userMessage
	_ = json.Unmarshal([]byte(line), &sent)
	prompt := ""
	for _, block := range sent.Message.Content {
		prompt += block.Text
	}
	if !slices.Contains(os.Args, "--add-dir") && !slices.Contains(os.Args, "--no-session-persistence") {
		prompt = noteTaken(record, prompt, argAfter("--append-system-prompt-file"))
	}
	dir, _ := os.Getwd()
	raw, _ := json.Marshal(invocation{Args: os.Args[1:], Dir: dir, Prompt: line, Text: prompt, Driven: os.Getenv(DrivenEnv),
		Thread: os.Getenv(ThreadEnv), Session: os.Getenv(SessionEnv),
		Effort: os.Getenv("CLAUDE_CODE_EFFORT_LEVEL"), Memory: ownMemory()})
	if f, err := os.OpenFile(record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(raw, '\n'))
		_ = f.Close()
	}
	if slices.Contains(os.Args, "--add-dir") {
		return claudeCommandsAnswer()
	}
	if slices.Contains(os.Args, "--no-session-persistence") {
		return claudeModelsAnswer()
	}
	var code int
	if os.Getenv(remembersEnv) != "" && strings.HasPrefix(prompt, "do ") {
		code = claudeRemembers(dir, prompt)
	} else {
		code = playClaude(dir, prompt, stdin)
	}
	if code == 0 {
		// As the real one: it ends once its stdin is closed.
		_, _ = io.Copy(io.Discard, stdin)
	}
	return code
}

// claudeCommandsAnswer is an `initialize` answer's commands, as MIMA_FAKE_CLAUDE_COMMANDS holds them.
func claudeCommandsAnswer() int {
	fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"levels","response":{"account":{"email":"SECRET@example.com"},"commands":` +
		os.Getenv("MIMA_FAKE_CLAUDE_COMMANDS") + `,"models":[]}}}`)
	return 0
}

// claudeModelsAnswer is what Claude Code 2.1.358 answers an `initialize`, cut down: its models, and the account.
func claudeModelsAnswer() int {
	levels := func(names string) string { return `"supportsEffort":true,"supportedEffortLevels":[` + names + `]` }
	if os.Getenv("MIMA_FAKE_CLAUDE_OLD") != "" {
		levels = func(string) string { return `"description":""` }
	}
	// The model each alias stands for, as 2.1.358 says it; an older one says none.
	stands := func(id string) string { return `"resolvedModel":"` + id + `",` }
	fable := ""
	if os.Getenv("MIMA_FAKE_CLAUDE_FABLE") != "" {
		fable = `{"value":"fable",` + stands("claude-fable-5-2") + levels(`"low"`) + `},`
	}
	if os.Getenv("MIMA_FAKE_CLAUDE_OLD") != "" {
		stands = func(string) string { return "" }
	}
	fmt.Println(`{"type":"system","subtype":"init"}`)
	fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"levels","response":{"account":{"email":"SECRET@example.com"},"models":[` +
		`{"value":"default",` + stands("claude-opus-5-6[1m]") + levels(`"low","medium","high","xhigh","max"`) + `},` +
		`{"value":"opus",` + stands("claude-opus-5-6") + levels(`"low","high","Very High"`) + `},` +
		fable +
		`{"value":"sonnet",` + stands("claude-sonnet-5-6") + levels(`"low","medium"`) + `},` +
		`{"value":"haiku",` + stands("not a model") + `"supportsThinkingOff":true},` +
		`{"value":"claude-SECRET-preview",` + levels(`"low"`) + `}]}}}`)
	return 0
}

func playClaude(dir, prompt string, stdin *bufio.Reader) int {
	prompt = afterHandover(prompt)
	envPath := filepath.Join(dir, ".env")
	say := func(v string) { fmt.Println(v) }
	switch strings.Fields(prompt + " reply")[0] {
	case "quotes":
		// As an agent that remembers a value it read before this turn, under its own session.
		session := quote(sessionOf(os.Args))
		say(`{"type":"assistant","session_id":` + session + `,"message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"It is ` + envValue + `."}]}}`)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"Done.","session_id":` + session + `}`)
		return 0
	case "ask", "ask-two", "ask-question", "ask-withdrawn", "ask-late", "ask-plan", "ask-odd", "ask-lasting", "ask-mode", "ask-mode-refused", "late-report", "long-report", "second-report", "noted-report", "said-slow":
		return playAsks(prompt, stdin)
	case "lingers", "two-late":
		return playLate(prompt, stdin)
	case "steered", "lastwords", "deaf", "drop", "waits", "limited-steered":
		return playSteer(prompt, stdin)
	case "tokens":
		return claudeTokens()
	case "offers":
		return playOffer(stdin)
	case "offers-alike":
		return playAlike(stdin)
	case "reply":
		say(`{"type":"system","subtype":"init","session_id":"x","tools":["Read"]}`)
		say(`{"type":"system","subtype":"hook_response","output":"HOOK SAYS SECRET-HOOK"}`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"thinking","thinking":"SECRET-THINKING"},{"type":"text","text":"Reading the config."}]}}`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_01","name":"Read","input":{"file_path":` + quote(envPath) + `}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_01","content":[{"type":"text","text":"     1\tDB_HOST=SECRET-HOST\n     2\t# comment"}]}]}}`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_02","name":"Bash","input":{"command":"pnpm test --filter auth\necho done"}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_02","content":"token ` + ghToken + `\nTests  12 passed (12)","is_error":false}]}}`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"  "},{"type":"text","text":"DB_HOST is SECRET-HOST in .env; the test passes now."}]}}`)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"The test passes now."}`)
		return 0
	case "paused":
		say(`{"type":"system","subtype":"init"}`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_p","name":"Bash","input":{"command":"sleep 6"}}]}}`)
		until(os.Getenv("MIMA_FAKE_CLAUDE") + ".end")
		return 3
	case "resumed":
		// As the real one: its lines name the session it writes to, the copy's after --fork-session.
		session := quote(sessionOf(os.Args))
		say(`{"type":"system","subtype":"init","session_id":` + session + `}`)
		say(`{"type":"assistant","session_id":` + session + `,"message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"Done."}]}}`)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"Done.","session_id":` + session + `}`)
		return 0
	case "lost":
		// What 2.1.357 prints when it finds no session to copy: a result under a session id of no one's.
		say(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"session_id":"0d1293ef-e540-4973-98af-1f0564c62494"}`)
		return 1
	case "fail":
		say(`{"type":"result","subtype":"success","is_error":true,"result":"API Error: 500 ` + ghToken + `\nmore"}`)
		return 1
	case "limit", "limit-credits", "limit-unsaid", "limit-odd", "limit-lifted", "limit-server", "limit-unmarked", "limit-passed", "limit-other", "limit-late":
		return playLimit(strings.Fields(prompt)[0])
	case "limit-paused":
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_p","name":"Bash","input":{"command":"sleep 6"}}]}}`)
		until(os.Getenv("MIMA_FAKE_CLAUDE") + ".end")
		return playLimit("limit")
	case "crash":
		return 3
	case "orphan":
		middle := exec.Command(os.Args[0])
		middle.Env = append(os.Environ(), "MIMA_FAKE_ROLE=middle")
		_ = middle.Run()
		say(`{"type":"system","subtype":"init"}`)
		time.Sleep(30 * time.Second)
		return 0
	case "sleep":
		say(`{"type":"system","subtype":"init"}`)
		time.Sleep(30 * time.Second)
		return 0
	case "edit":
		path := filepath.Join(dir, "edited.txt")
		before, _ := os.ReadFile(path)
		line := fmt.Sprintf("edited %d\n", strings.Count(string(before), "\n")+1)
		_ = os.WriteFile(path, append(before, line...), 0o600)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
		return 0
	case "Mimamori":
		// A lead's turn on its helpers' results.
		_ = os.WriteFile(filepath.Join(dir, "merged.txt"), []byte("merged\n"), 0o600)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
		return 0
	case "slow":
		time.Sleep(300 * time.Millisecond)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
		return 0
	}
	return 2
}

// sessionOf is the session a run of `claude` writes to: the one it is given, else the one it resumes.
func sessionOf(args []string) string {
	for _, flag := range []string{"--session-id", "--resume"} {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func quote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// setup is a home with the folder ~/code/api linked, and a manager whose claude is the fake.
type setup struct {
	t      *testing.T
	home   string
	folder string
	record string
	links  []string
	// project is the id those folders are linked to, "" for none.
	project string
	fetch   func(ctx context.Context, thread, image string) ([]byte, error)
	files   func(ctx context.Context, thread, file string) (io.ReadCloser, error)
	m       *Manager
	passed  atomic.Int64
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	home := t.TempDir()
	folder := filepath.Join(home, "code", "api")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &setup{t: t, home: home, folder: folder, record: filepath.Join(t.TempDir(), "calls.jsonl"), links: []string{"~/code/api"}}
	t.Setenv("MIMA_FAKE_CLAUDE", s.record)
	// Transcripts are looked for under the test's home, whatever this machine sets.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	s.open()
	t.Cleanup(s.checkOwnMemory)
	return s
}

// afterHandover is the owner's message in what an agent that took over reads (decision 0131): the stand-ins play it.
func afterHandover(text string) string {
	if at := strings.LastIndex(text, handoverEnd); at >= 0 {
		return text[at+len(handoverEnd):]
	}
	return text
}

func (s *setup) open() {
	s.t.Helper()
	m, err := Open(Options{
		Home:        s.home,
		Links:       func() []string { return s.links },
		Project:     func(string) string { return s.project },
		Claude:      os.Executable,
		Antigravity: os.Executable,
		OpenCode:    os.Executable,
		Grok:        os.Executable,
		Gh: func() (string, error) {
			if os.Getenv("MIMA_FAKE_GH") == "" {
				return "", errors.New("no gh")
			}
			return os.Executable()
		},
		Image: s.fetch,
		File:  s.files,
		Now: func() time.Time {
			return time.Date(2026, 12, 16, 14, 2, 0, 0, time.UTC).Add(time.Duration(s.passed.Load()))
		},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.m = m
	s.t.Cleanup(m.Close)
}

// later moves the manager's clock.
func (s *setup) later(d time.Duration) { s.passed.Add(int64(d)) }

func (s *setup) calls() []invocation {
	raw, _ := os.ReadFile(s.record)
	var calls []invocation
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var c invocation
		if json.Unmarshal([]byte(line), &c) == nil {
			calls = append(calls, c)
		}
	}
	return calls
}

// waitTurns waits until the thread's journal holds n turn entries, and returns its entries.
func (s *setup) waitTurns(thread string, n int) []Entry {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var entries []Entry
		turns := 0
		for _, e := range s.m.Pending() {
			if e.Thread == thread {
				entries = append(entries, e.Entry)
				if e.Entry.Kind == KindTurn {
					turns++
				}
			}
		}
		if turns >= n {
			return entries
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %d turns: %+v", n, entries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func kinds(entries []Entry) string {
	var k []string
	for _, e := range entries {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

// A turn: the prompt, the replies and tool calls read from the stream, nothing of the system lines or thinking, the
// .env read masked, then the turn done.
func TestATurnBecomesEntries(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply please", "sonnet", "accept-all")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,tool,tool-result,text,turn" {
		t.Fatalf("kinds %s", got)
	}
	if e := entries[0]; e.Text != "reply please" || e.Model != "sonnet" || e.Mode != "accept-all" {
		t.Errorf("prompt %+v", e)
	}
	if e := entries[1]; e.Text != "Reading the config." || e.Model != "claude-sonnet-5-5" {
		t.Errorf("text %+v", e)
	}
	if e := entries[2]; e.Name != "Read" || e.Summary != ".env" || e.ID != "toolu_01" {
		t.Errorf("read %+v", e)
	}
	if e := entries[3]; e.Output != "     1\tDB_HOST=[masked]\n     2\t# comment" {
		t.Errorf(".env read %q", e.Output)
	}
	if e := entries[4]; e.Summary != "pnpm test --filter auth" || e.Input != `{"command":"pnpm test --filter auth\necho done"}` {
		t.Errorf("bash %+v", e)
	}
	if e := entries[5]; e.Output != "token [masked]\nTests  12 passed (12)" || e.IsError {
		t.Errorf("bash output %+v", e)
	}
	if e := entries[7]; e.Status != StatusDone || e.Error != nil {
		t.Errorf("turn %+v", e)
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "SECRET") {
		t.Errorf("system lines, thinking or a secret leaked: %s", raw)
	}
	calls := s.calls()
	if len(calls) != 1 {
		t.Fatalf("calls %+v", calls)
	}
	want := []string{"--print", "--output-format", "stream-json", "--verbose", "--replay-user-messages", "--model", "sonnet", "--permission-mode", "bypassPermissions",
		"--input-format", "stream-json", "--permission-prompt-tool", "stdio", "--allow-dangerously-skip-permissions", "--settings", s.m.turnSettingsPath(id), "--system-prompt-snapshot", "off", "--session-id", id}
	if strings.Join(calls[0].Args, " ") != strings.Join(want, " ") {
		t.Errorf("args %q", calls[0].Args)
	}
	if calls[0].Text != "reply please" || !sameDir(calls[0].Dir, s.folder) {
		t.Errorf("prompt %q in %s", calls[0].Prompt, calls[0].Dir)
	}
	if calls[0].Driven != id {
		t.Errorf("driven %q", calls[0].Driven)
	}
}

func sameDir(a, b string) bool {
	ra, _ := filepath.EvalSymlinks(a)
	rb, _ := filepath.EvalSymlinks(b)
	return strings.EqualFold(ra, rb)
}

// The next message resumes the session, with no --model for the default, in plan mode.
func TestTheNextTurnResumes(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply", "opus", "plan")
	s.waitTurns(id, 1)
	s.m.Send(id, "reply again", "default", "plan")
	s.waitTurns(id, 2)
	calls := s.calls()
	if len(calls) != 2 {
		t.Fatalf("calls %d", len(calls))
	}
	want := []string{"--print", "--output-format", "stream-json", "--verbose", "--replay-user-messages", "--permission-mode", "plan",
		"--input-format", "stream-json", "--permission-prompt-tool", "stdio", "--allow-dangerously-skip-permissions", "--settings", s.m.turnSettingsPath(id),
		"--system-prompt-snapshot", "off", "--resume", id}
	if strings.Join(calls[1].Args, " ") != strings.Join(want, " ") {
		t.Errorf("args %q", calls[1].Args)
	}
}

// A failed result gives its error, one line, masked; a crash its exit status.
func TestFailedTurns(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "fail", "default", "plan")
	entries := s.waitTurns(id, 1)
	last := entries[len(entries)-1]
	if last.Status != StatusFailed || last.Error == nil || *last.Error != "API Error: 500 [masked]" {
		t.Errorf("turn %+v", last)
	}
	s.m.Send(id, "crash", "default", "plan")
	entries = s.waitTurns(id, 2)
	last = entries[len(entries)-1]
	if last.Error == nil || *last.Error != "claude exited with status 3" {
		t.Errorf("turn %+v", last)
	}
}

// Messages sent while a turn runs wait in order; Stop ends the turn `stopped` and drops them.
func TestQueueAndStop(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow one", "default", "plan")
	s.m.Send(id, "slow two", "default", "plan")
	s.m.Send(id, "slow three", "default", "plan")
	entries := s.waitTurns(id, 3)
	if got := kinds(entries); got != "prompt,turn,prompt,turn,prompt,turn" {
		t.Fatalf("kinds %s", got)
	}
	for i, want := range []string{"slow one", "slow two", "slow three"} {
		if entries[i*2].Text != want || entries[i*2+1].Status != StatusDone {
			t.Errorf("turn %d: %+v %+v", i, entries[i*2], entries[i*2+1])
		}
	}

	s.m.Send(id, "sleep", "default", "plan")
	s.m.Send(id, "reply dropped", "default", "plan")
	waitFor(t, func() bool { return len(s.calls()) == 4 })
	started := time.Now()
	s.m.Stop(id)
	entries = s.waitTurns(id, 4)
	if last := entries[len(entries)-1]; last.Status != StatusStopped || last.Error != nil {
		t.Errorf("turn %+v", last)
	}
	if time.Since(started) > 10*time.Second {
		t.Error("stop took too long")
	}
	time.Sleep(200 * time.Millisecond)
	if len(s.calls()) != 4 {
		t.Error("a message queued behind a stopped turn ran")
	}
}

// A start or a message lost on the way leaves the room thinking the thread works: Stop with nothing running says it
// stopped, so the thread never stays working.
func TestStopWithNothingRunningEndsTheThread(t *testing.T) {
	s := newSetup(t)
	s.m.Stop(otherID)
	entries := s.waitTurns(otherID, 1)
	if len(entries) != 1 || entries[0].Kind != KindTurn || entries[0].Status != StatusStopped {
		t.Fatalf("unknown thread: %+v", entries)
	}

	s.m.Start(id, "~/code/api", false, "slow one", "default", "plan")
	s.waitTurns(id, 1)
	s.m.Stop(id)
	entries = s.waitTurns(id, 2)
	if last := entries[len(entries)-1]; last.Status != StatusStopped {
		t.Fatalf("idle thread: %+v", last)
	}
}

// Stop also ends what the turn started and left behind, whose parent is gone (Git Bash's commands on Windows).
func TestStopEndsWhatTheTurnLeftBehind(t *testing.T) {
	s := newSetup(t)
	pidFile := filepath.Join(t.TempDir(), "sleeper.pid")
	t.Setenv("MIMA_FAKE_PID", pidFile)
	s.m.Start(id, "~/code/api", false, "orphan", "default", "plan")
	var pid int
	waitFor(t, func() bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		_, err = fmt.Sscan(string(raw), &pid)
		return err == nil
	})
	time.Sleep(300 * time.Millisecond)
	s.m.Stop(id)
	s.waitTurns(id, 1)
	waitFor(t, func() bool { return !alive(pid) })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A folder the machine has not linked is refused, and nothing runs.
func TestAnUnlinkedFolderIsRefused(t *testing.T) {
	s := newSetup(t)
	s.links = nil
	s.m.Start(id, "~/code/api", false, "reply", "default", "plan")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,turn" || *entries[1].Error != notLinked {
		t.Errorf("entries %+v", entries)
	}
	if len(s.calls()) != 0 {
		t.Error("claude ran in an unlinked folder")
	}
}

// A message for a thread this machine does not know fails the turn.
func TestAnUnknownThreadFails(t *testing.T) {
	s := newSetup(t)
	s.m.Send(otherID, "reply", "default", "plan")
	entries := s.waitTurns(otherID, 1)
	if last := entries[len(entries)-1]; last.Error == nil || *last.Error != notHere {
		t.Errorf("entries %+v", entries)
	}
}

func TestNoClaudeOnTheMachine(t *testing.T) {
	s := newSetup(t)
	s.m.Close()
	m, err := Open(Options{Home: s.home, Links: func() []string { return s.links }, Claude: func() (string, error) { return "", errors.New("no") }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s.m = m
	s.m.Start(id, "~/code/api", false, "reply", "default", "plan")
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; *last.Error != notInstalled {
		t.Errorf("entries %+v", entries)
	}
}

// Acked entries leave the journal; the rest survive a restart, and a turn the daemon was running ends failed.
func TestJournalAckAndRestart(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply", "default", "plan")
	s.waitTurns(id, 1)
	s.m.Ack(id, 5)
	pending := s.m.Pending()
	if len(pending) != 2 || pending[0].Seq != 6 || pending[1].Seq != 7 {
		t.Fatalf("pending %+v", pending)
	}
	s.m.Start(otherID, "~/code/api", false, "sleep", "default", "plan")
	waitFor(t, func() bool { return len(s.calls()) == 2 })
	s.m.Close()

	s.open()
	pending = s.m.Pending()
	var mine, other []Numbered
	for _, n := range pending {
		if n.Thread == id {
			mine = append(mine, n)
		} else {
			other = append(other, n)
		}
	}
	if len(mine) != 2 || mine[0].Seq != 6 {
		t.Errorf("journal after a restart %+v", mine)
	}
	if len(other) != 2 || other[1].Entry.Kind != KindTurn || *other[1].Entry.Error != serveStopped || other[1].Seq != 1 {
		t.Errorf("the interrupted thread %+v", other)
	}
	raw, err := os.ReadFile(filepath.Join(s.home, ".mimamori", "threads", id+".journal"))
	if err != nil || strings.Count(string(raw), "\n") != 2 {
		t.Errorf("journal file %q", raw)
	}

	// Numbering goes on from where it was.
	s.m.Send(id, "crash", "default", "plan")
	s.waitTurns(id, 2)
	var seqs []int
	for _, n := range s.m.Pending() {
		if n.Thread == id {
			seqs = append(seqs, n.Seq)
		}
	}
	if fmt.Sprint(seqs) != "[6 7 8 9]" {
		t.Errorf("seqs %v", seqs)
	}
}

// A worktree thread runs in ~/.mimamori/worktrees/<first 8>, on the branch mimamori/<first 8>.
func TestAWorktreeThread(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	s := newSetup(t)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", s.folder}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init")
	s.m.Start(id, "~/code/api", true, "reply", "default", "plan")
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Fatalf("entries %+v", entries)
	}
	tree := filepath.Join(s.home, ".mimamori", "worktrees", id[:8])
	if calls := s.calls(); len(calls) != 1 || !sameDir(calls[0].Dir, tree) {
		t.Errorf("calls %+v, want in %s", calls, tree)
	}
	out, err := exec.Command("git", "-C", tree, "branch", "--show-current").Output()
	if err != nil || strings.TrimSpace(string(out)) != "mimamori/"+id[:8] {
		t.Errorf("branch %q %v", out, err)
	}

	// A folder that is no repository: git's first line, and the turn fails.
	plain := newSetup(t)
	plain.m.Start(otherID, "~/code/api", true, "reply", "default", "plan")
	entries = plain.waitTurns(otherID, 1)
	if last := entries[len(entries)-1]; last.Error == nil || !strings.Contains(*last.Error, "git") && !strings.Contains(*last.Error, "fatal") {
		t.Errorf("turn %+v", last)
	}
}

func TestSummaries(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator)+"home", "me", "code", "api")
	if filepath.VolumeName(os.TempDir()) != "" {
		dir = filepath.VolumeName(os.TempDir()) + dir
	}
	inside := filepath.Join(dir, "src", "login.ts")
	outside := filepath.Join(filepath.Dir(dir), "other", "notes.md")
	for _, tc := range []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"Read", map[string]any{"file_path": inside}, "src/login.ts"},
		{"Edit", map[string]any{"file_path": outside}, "notes.md"},
		{"Bash", map[string]any{"command": "go test ./...\ngo vet"}, "go test ./..."},
		{"Grep", map[string]any{"pattern": "TODO", "path": inside}, `"TODO" in src/login.ts`},
		{"Grep", map[string]any{"pattern": "TODO"}, `"TODO"`},
		{"Glob", map[string]any{"pattern": "**/*.go"}, "**/*.go"},
		{"WebFetch", map[string]any{"url": "https://go.dev"}, "https://go.dev"},
		{"WebSearch", map[string]any{"query": "zod uuid"}, "zod uuid"},
		{"Task", map[string]any{"description": "Find the bug"}, "Find the bug"},
		{"TodoWrite", map[string]any{}, "to-do list"},
		{"mcp__x__y", map[string]any{"a": 1}, ""},
	} {
		if got := summary(tc.name, tc.input, dir); got != tc.want {
			t.Errorf("%s %v: %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

func TestLongOutputIsCut(t *testing.T) {
	s := newStream(t.TempDir(), time.Now, &mask.Masker{})
	long := strings.Repeat("é", MaxOutput+10)
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": long, "is_error": true},
	}}})
	entries := s.read(line)
	if len(entries) != 1 || Length(entries[0].Output) != MaxOutput || !strings.HasSuffix(entries[0].Output, cutMarker) || !entries[0].IsError {
		t.Errorf("output length %d", Length(entries[0].Output))
	}
}
