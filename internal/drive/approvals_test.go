package drive

import (
	"bufio"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The fake claude's side of the approvals: it asks on stdout, waits for the answer on stdin, and says what it got.

func askLine(request, tool, input, reason string, needsPerson bool) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":%q,"request":{"subtype":"can_use_tool","tool_name":%q,"input":%s,"decision_reason":%s,"requires_user_interaction":%t}}`,
		request, tool, input, quote(reason), needsPerson)
}

// heard is the answer read on stdin: which request, allowed with what input, or refused with what words.
func heard(stdin *bufio.Reader) string {
	line, err := stdin.ReadString('\n')
	if err != nil {
		return "stdin closed"
	}
	var answer struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Response  struct {
				Behavior string          `json:"behavior"`
				Message  string          `json:"message"`
				Input    json.RawMessage `json:"updatedInput"`
				Keep     json.RawMessage `json:"updatedPermissions"`
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" || answer.Response.Subtype != "success" {
		return "not an answer: " + line
	}
	r := answer.Response
	said := strings.TrimSpace(r.RequestID + " " + r.Response.Behavior + " " + string(r.Response.Input) + r.Response.Message)
	if r.Response.Keep != nil {
		said += " kept " + string(r.Response.Keep)
	}
	return said
}

func playAsks(prompt string, stdin *bufio.Reader) int {
	say := func(v string) { fmt.Println(v) }
	text := func(v string) {
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":` + quote(v) + `}]}}`)
	}
	done := `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`
	const command = `{"command":"gh pr create --base main","description":"Open it"}`
	switch strings.Fields(prompt)[0] {
	case "ask":
		say(askLine("req-1", "Bash", command, "It needs a go-ahead, "+ghToken, false))
		text(heard(stdin))
	case "ask-two":
		say(askLine("req-1", "Bash", command, "", false))
		say(askLine("req-2", "Write", `{"file_path":"/tmp/a","content":"`+strings.Repeat("x", MaxRequest)+`"}`, "", false))
		text(heard(stdin))
		text(heard(stdin))
	case "ask-question":
		say(askLine("req-1", "AskUserQuestion", `{"questions":[{"question":"Which first? [masked]","header":"First","multiSelect":false,"options":[{"label":"Red","description":""},{"label":"Blue","description":"The sea"}]},{"question":"With what?","header":"With","multiSelect":true,"options":[{"label":"Salt","description":""},{"label":"Pepper","description":""}]}]}`, "", true))
		text(heard(stdin))
	case "ask-odd":
		say(askLine("req-1", "AskUserQuestion", `{"questions":[]}`, "", true))
		text(heard(stdin))
	case "ask-plan":
		say(askLine("req-1", "ExitPlanMode", `{"plan":"# Plan\n\n1. Do it","planFilePath":"/x/plan.md"}`, "", true))
		text(heard(stdin))
	case "ask-lasting":
		say(`{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"pnpm test --filter a"},"permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"pnpm test *"}],"behavior":"allow","destination":"localSettings"}],"decision_reason":"This command requires approval","decision_reason_type":"other"}}`)
		text(heard(stdin))
	case "ask-mode":
		say(askLine("req-1", "Bash", command, "", false))
		line, _ := stdin.ReadString('\n')
		var change struct {
			Request struct {
				Subtype string `json:"subtype"`
				Mode    string `json:"mode"`
			} `json:"request"`
		}
		if json.Unmarshal([]byte(line), &change) == nil && change.Request.Subtype == "set_permission_mode" {
			text("mode " + change.Request.Mode)
		}
		text(heard(stdin))
	case "ask-mode-refused":
		say(askLine("req-1", "Bash", command, "", false))
		line, _ := stdin.ReadString('\n')
		var change struct {
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal([]byte(line), &change)
		say(`{"type":"control_response","response":{"subtype":"error","request_id":` + quote(change.RequestID) + `,"error":"not allowed"}}`)
		text("It goes on.")
		text(heard(stdin))
	case "ask-withdrawn":
		say(askLine("req-1", "Bash", command, "", false))
		say(`{"type":"control_cancel_request","request_id":"req-1"}`)
	case "late-report":
		// A report, a background task that ends after the result, then a second text: the agent takes its turn again.
		text("Looking at the files.")
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_r","name":"Read","input":{"file_path":"a.txt"}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_r","content":"x","is_error":false}]}}`)
		text("Remark between two calls.")
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_s","name":"Read","input":{"file_path":"b.txt"}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_s","content":"x","is_error":false}]}}`)
		text("REPORT: the fix is in and the tests pass.")
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`)
		say(done)
		time.Sleep(100 * time.Millisecond)
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
		time.Sleep(50 * time.Millisecond)
		text("Remark after the notice.")
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_t","name":"Read","input":{"file_path":"c.txt"}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_t","content":"x","is_error":false}]}}`)
		text("LATER: the task ended, all green.")
	case "long-report":
		text(wordy("LONG REPORT", 25_000))
	case "second-report":
		text(wordy("SECOND REPORT", 22_000))
	case "noted-report":
		// The report, more tools, then a short note: one result.
		text("Looking at the files.")
		text(wordy("REPORT", 12_000))
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_r","name":"Read","input":{"file_path":"a.txt"}}]}}`)
		say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_r","content":"x","is_error":false}]}}`)
		text("Remark between two calls.")
		text("NOTE: all committed.")
	case "said-slow":
		text("FIRST: the first turn's report.")
		time.Sleep(600 * time.Millisecond)
	case "ask-late":
		// A background task outlives the turn's first result; the agent takes its turn again once it ends, and asks.
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`)
		say(done)
		time.Sleep(100 * time.Millisecond)
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
		time.Sleep(100 * time.Millisecond)
		text("It ended.")
		say(askLine("req-1", "Bash", command, "", false))
		text(heard(stdin))
	}
	say(done)
	return 0
}

// waitEntry waits for the thread's nth entry of a kind.
func (s *setup) waitEntry(kind string, n int) Entry {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		seen := 0
		for _, e := range s.m.Pending() {
			if e.Entry.Kind == kind {
				if seen++; seen == n {
					return e.Entry
				}
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no %s entry number %d: %+v", kind, n, s.m.Pending())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func texts(entries []Entry) string {
	var all []string
	for _, e := range entries {
		if e.Kind == KindText {
			all = append(all, e.Text)
		}
	}
	return strings.Join(all, "|")
}

func TestAnApprovalWaitsForTheMember(t *testing.T) {
	for _, c := range []struct {
		approve     bool
		answer, say string
	}{
		{true, AnswerApproved, `req-1 allow {"command":"gh pr create --base main","description":"Open it"}`},
		{false, AnswerDenied, "req-1 deny " + deniedByMember},
	} {
		t.Run(c.answer, func(t *testing.T) {
			s := newSetup(t)
			s.m.Start(id, "~/code/api", false, "ask", "default", "accept-all")
			got := s.waitEntry(KindApproval, 1)
			if got.ID != "req-1" || got.Name != "Bash" || got.Request != "gh pr create --base main" || got.Cut {
				t.Errorf("approval %+v", got)
			}
			if got.Reason == nil || *got.Reason != "It needs a go-ahead, [masked]" {
				t.Errorf("reason %v", got.Reason)
			}
			// Nothing but the member's own answer to this request lets it go ahead.
			s.m.Answer(id, "req-2", true, false)
			s.m.Answer(otherID, "req-1", true, false)
			time.Sleep(100 * time.Millisecond)
			if entries := s.m.Pending(); entries[len(entries)-1].Entry.Kind != KindApproval || s.m.Idle() {
				t.Fatalf("it no longer waits: %+v", entries)
			}
			s.m.Answer(id, "req-1", c.approve, false)
			s.m.Answer(id, "req-1", !c.approve, false)
			entries := s.waitTurns(id, 1)
			if got := kinds(entries); got != "prompt,approval,approval-answer,text,turn" {
				t.Fatalf("kinds %s", got)
			}
			if entries[2].ID != "req-1" || entries[2].Answer != c.answer {
				t.Errorf("answer %+v", entries[2])
			}
			if got := texts(entries); got != c.say {
				t.Errorf("claude heard %q", got)
			}
			if last := entries[4]; last.Status != StatusDone {
				t.Errorf("turn %+v", last)
			}
		})
	}
}

// Two requests at once show one after the other; one too long to show whole says so, and still goes ahead as it was.
func TestApprovalsShowOneAtATime(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-two", "default", "accept-all")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-2", true, false)
	s.m.Answer(id, "req-1", true, false)
	second := s.waitEntry(KindApproval, 2)
	if second.ID != "req-2" || !second.Cut || Length(second.Request) != MaxRequest || !strings.Contains(second.Request, `"file_path": "/tmp/a"`) {
		t.Errorf("second %s cut %t length %d", second.ID, second.Cut, Length(second.Request))
	}
	s.m.Answer(id, "req-2", true, false)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); !strings.HasPrefix(got, "prompt,approval,approval-answer,approval,") {
		t.Errorf("kinds %s", got)
	}
	if got := texts(entries); !strings.Contains(got, "req-1 allow") || !strings.Contains(got, "req-2 allow") {
		t.Errorf("claude heard %.200q", got)
	}
}

// The agent's questions wait for the member's answers, one per question, and Claude Code gets them by the question's text.
func TestQuestionsWaitForTheirAnswers(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-question", "default", "plan")
	got := s.waitEntry(KindQuestion, 1)
	if got.ID != "req-1" || len(got.Questions) != 2 || got.Questions[0].Question != "Which first? [masked]" || !got.Questions[1].Multiple ||
		len(got.Questions[0].Options) != 2 || got.Questions[0].Options[1] != (Option{"Blue", "The sea"}) {
		t.Fatalf("question %+v", got)
	}
	both := []Reply{{Choices: []int{1}}, {Choices: []int{0, 1}, Text: "and tea"}}
	// Nothing but an answer to each question, within what it offers, goes to the agent.
	s.m.Reply(id, "req-2", both)
	s.m.Reply(id, "req-1", both[:1])
	s.m.Reply(id, "req-1", []Reply{{Choices: []int{0, 1}}, both[1]})
	s.m.Reply(id, "req-1", []Reply{{Choices: []int{2}}, both[1]})
	s.m.Reply(id, "req-1", []Reply{{}, both[1]})
	s.m.Answer(id, "req-1", true, false)
	time.Sleep(100 * time.Millisecond)
	if entries := s.m.Pending(); entries[len(entries)-1].Entry.Kind != KindQuestion {
		t.Fatalf("it no longer waits: %+v", entries)
	}
	s.m.Reply(id, "req-1", both)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,question,question-answer,text,turn" {
		t.Fatalf("kinds %s", got)
	}
	if got := strings.Join(entries[2].Answers, "|"); got != "Blue|Salt, Pepper, and tea" {
		t.Errorf("answers %s", got)
	}
	if got := texts(entries); !strings.Contains(got, `"answers":{"Which first? [masked]":"Blue","With what?":"Salt, Pepper, and tea"}`) {
		t.Errorf("claude heard %q", got)
	}
}

// A question in a shape no card shows is declined, never left hanging.
func TestAnOddQuestionIsDeclined(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-odd", "default", "plan")
	entries := s.waitTurns(id, 1)
	if got := texts(entries); kinds(entries) != "prompt,text,turn" || got != "req-1 deny "+askInReply {
		t.Errorf("%s: claude heard %q", kinds(entries), got)
	}
}

// A plan waits as an approval. Approved, it goes ahead asking each time, unless the member picked another mode meanwhile.
func TestAPlanWaitsForTheMember(t *testing.T) {
	for _, c := range []struct {
		approve   bool
		mode, say string
	}{
		{true, "", `"mode":"default"`},
		{true, "accept-edits", `"mode":"acceptEdits"`},
		{false, "", "deny " + planDenied},
	} {
		s := newSetup(t)
		s.m.Start(id, "~/code/api", false, "ask-plan", "default", "plan")
		got := s.waitEntry(KindApproval, 1)
		if got.Name != "ExitPlanMode" || got.Request != "# Plan\n\n1. Do it" || got.Always != "" {
			t.Errorf("plan %+v", got)
		}
		s.m.Send(id, "reply", "default", "plan")
		if c.mode != "" {
			s.m.Mode(id, c.mode)
		}
		s.m.Answer(id, "req-1", c.approve, false)
		entries := s.waitTurns(id, 2)
		if got := texts(entries); !strings.Contains(got, c.say) {
			t.Errorf("%+v: claude heard %q", c, got)
		}
		want := map[bool]string{true: "ask", false: "plan"}[c.approve]
		if c.mode != "" {
			want = c.mode
		}
		if next := s.waitEntry(KindPrompt, 2); next.Mode != want {
			t.Errorf("%+v: the next turn runs in %s", c, next.Mode)
		}
	}
}

// "Don't ask again" holds for the turn, and for later turns of any thread in the same linked folder, only once ticked.
func TestALastingApproval(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-lasting", "default", "ask")
	if got := s.waitEntry(KindApproval, 1); got.Always != "pnpm test" {
		t.Fatalf("approval %+v", got)
	}
	s.m.Answer(id, "req-1", true, false)
	if got := texts(s.waitTurns(id, 1)); strings.Contains(got, "kept") {
		t.Errorf("kept without asking: %q", got)
	}
	s.m.Send(id, "ask-lasting", "default", "ask")
	s.waitEntry(KindApproval, 2)
	s.m.Answer(id, "req-1", true, true)
	if got := texts(s.waitTurns(id, 2)); !strings.Contains(got, `kept [{"behavior":"allow","destination":"session","rules":[{"ruleContent":"pnpm test *","toolName":"Bash"}],"type":"addRules"}]`) {
		t.Errorf("claude heard %q", got)
	}
	s.m.Start(otherID, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(otherID, 1)
	calls := s.calls()
	// Beside the rule that reads the thread's files, which every turn has (decision 0119).
	given := func(args []string) []string {
		at := slices.Index(args, "--settings")
		if at < 0 {
			t.Fatalf("no settings: %q", args)
		}
		settings, err := readLasting(args[at+1])
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(settings.Permissions.Allow, func(rule string) bool { return strings.HasPrefix(rule, "Read(//") })
	}
	if rules := given(calls[1].Args); len(rules) != 0 {
		t.Errorf("rules before any was kept: %q", rules)
	}
	if rules := given(calls[2].Args); len(rules) != 1 || rules[0] != "Bash(pnpm test *)" {
		t.Errorf("no rules for the next thread: %q", rules)
	}
}

func TestWhatCanLast(t *testing.T) {
	rule := func(tool, content string) suggestion {
		var s suggestion
		raw := fmt.Sprintf(`{"type":"addRules","behavior":"allow","rules":[{"toolName":%q,"ruleContent":%q}]}`, tool, content)
		_ = json.Unmarshal([]byte(raw), &s)
		return s
	}
	for content, want := range map[string]string{
		"npm pkg *": "npm pkg", "npm pkg:*": "npm pkg", "git status": "git status",
		"*": "", "": "", "a * b *": "", "echo " + ghToken + " *": "",
	} {
		if _, got := lastingRule("Bash", []suggestion{rule("Bash", content)}, &mask.Masker{}); got != want {
			t.Errorf("%q covers %q, want %q", content, got, want)
		}
	}
	if _, got := lastingRule("Bash", []suggestion{rule("Bash", "ls *"), {Type: "setMode"}}, &mask.Masker{}); got != "" {
		t.Error("more than a rule was offered")
	}
	if _, got := lastingRule("Edit", []suggestion{rule("Edit", "src/**")}, &mask.Masker{}); got != "" {
		t.Error("a rule on files was offered")
	}
}

// A change of mode reaches the running turn, and answers nothing that already waits.
func TestTheModeChangesDuringATurn(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-mode", "default", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Mode(id, "accept-all")
	heard := s.waitEntry(KindText, 1)
	if heard.Text != "mode bypassPermissions" {
		t.Errorf("claude heard %q", heard.Text)
	}
	if entries := s.m.Pending(); kindsOf(entries) != "prompt,approval,text" || s.m.Idle() {
		t.Fatalf("it no longer waits: %+v", entries)
	}
	s.m.Answer(id, "req-1", false, false)
	s.waitTurns(id, 1)
	// Nothing runs: the next message brings its own mode.
	s.m.Mode(id, "plan")
}

// Claude Code refuses a stricter mode: the turn stops rather than go on with fewer questions than the thread shows.
func TestARefusedStricterModeStopsTheTurn(t *testing.T) {
	for _, change := range [][2]string{{"accept-all", "ask"}, {"accept-all", "accept-edits"}, {"accept-edits", "plan"}} {
		s := newSetup(t)
		s.m.Start(id, "~/code/api", false, "ask-mode-refused", "default", change[0])
		s.waitEntry(KindApproval, 1)
		s.m.Mode(id, change[1])
		entries := s.waitTurns(id, 1)
		last := entries[len(entries)-1]
		if last.Status != StatusFailed || last.Error == nil || *last.Error != modeRefused {
			t.Errorf("%s to %s: the turn ended %+v", change[0], change[1], last)
		}
	}
}

// Refusing a looser mode leaves more questions, not fewer: the turn goes on.
func TestARefusedLooserModeChangesNothing(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-mode-refused", "default", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Mode(id, "accept-all")
	s.waitEntry(KindText, 1)
	s.m.Answer(id, "req-1", true, false)
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("the turn ended %+v", last)
	}
}

// A change that comes before the turn's goroutine has done anything is the mode it starts in.
func TestTheModeChangesBeforeTheTurnIsSetUp(t *testing.T) {
	s := newSetup(t)
	// One processor: the turn's goroutine runs only once this one waits.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	s.m.Start(id, "~/code/api", false, "hello", "default", "accept-all")
	s.m.Mode(id, "ask")
	entries := s.waitTurns(id, 1)
	if entries[0].Mode != "ask" {
		t.Errorf("the prompt says %q", entries[0].Mode)
	}
	if args := strings.Join(s.calls()[0].Args, " "); !strings.Contains(args, "--permission-mode "+claudeMode("ask")+" ") {
		t.Errorf("claude started with %s", args)
	}
}

func kindsOf(all []Numbered) string {
	var entries []Entry
	for _, n := range all {
		entries = append(entries, n.Entry)
	}
	return kinds(entries)
}

func TestAWithdrawnApproval(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-withdrawn", "default", "plan")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,approval,approval-answer,turn" || entries[2].Answer != AnswerWithdrawn {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
}

// Stop ends a waiting turn; an answer that comes after changes nothing.
func TestStopWhileAnApprovalWaits(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask", "default", "plan")
	s.waitEntry(KindApproval, 1)
	s.m.Stop(id)
	s.m.Answer(id, "req-1", true, false)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,approval,turn" || entries[2].Status != StatusStopped {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	s.m.Answer(id, "req-1", true, false)
	if got := len(s.m.Pending()); got != 3 {
		t.Errorf("%d entries after a late answer", got)
	}
}

// Stdin stays open past a result while a background task runs: what the agent asks afterwards reaches the member.
func TestAnApprovalAfterABackgroundTask(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-late", "default", "accept-all")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-1", true, false)
	entries := s.waitTurns(id, 1)
	if got := texts(entries); !strings.Contains(got, "req-1 allow") {
		t.Errorf("claude heard %q", got)
	}
}

// Tasks that end with no turn after them don't hold the process: stdin closes after the linger.
func TestStdinClosesOnceTheTasksEnded(t *testing.T) {
	f := &feeder{wake: make(chan struct{}, 1)}
	l := &listener{stdin: f, linger: 20 * time.Millisecond}
	closed := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.closed
	}
	l.line([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{}]}`))
	l.line([]byte(`{"type":"result"}`))
	time.Sleep(60 * time.Millisecond)
	if closed() {
		t.Fatal("closed while a task runs")
	}
	l.line([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`))
	time.Sleep(200 * time.Millisecond)
	if !closed() {
		t.Error("still open after the last task")
	}
}

func TestStdinStaysOpenWhileTheAgentThinksAfterATask(t *testing.T) {
	f := &feeder{wake: make(chan struct{}, 1)}
	l := &listener{stdin: f, linger: 100 * time.Millisecond}
	closed := func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.closed
	}
	l.line([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[{}]}`))
	l.line([]byte(`{"type":"result"}`))
	l.line([]byte(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`))
	l.line([]byte(`{"type":"system","subtype":"thinking_tokens"}`))
	time.Sleep(300 * time.Millisecond)
	if closed() {
		t.Fatal("closed while the agent thinks")
	}
	l.line([]byte(`{"type":"result"}`))
	if !closed() {
		t.Error("still open after the result")
	}
}

func TestRequestText(t *testing.T) {
	for input, want := range map[string]string{
		`{"command":"ls -la","description":"List","timeout":5}`: "ls -la",
		`{"command":"ls","run_in_background":false}`:            "ls",
		`{"command":"ls","run_in_background":true}`:             "{\n  \"command\": \"ls\",\n  \"run_in_background\": true\n}",
		`{"command":"ls","dangerouslyDisableSandbox":true}`:     "{\n  \"command\": \"ls\",\n  \"dangerouslyDisableSandbox\": true\n}",
		`{"command":["ls"]}`:                                    "{\n  \"command\": [\n    \"ls\"\n  ]\n}",
	} {
		if got := requestText("Bash", json.RawMessage(input)); got != want {
			t.Errorf("%s: %q", input, got)
		}
	}
}
