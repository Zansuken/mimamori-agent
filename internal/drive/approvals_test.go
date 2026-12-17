package drive

import (
	"bufio"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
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
			} `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" || answer.Response.Subtype != "success" {
		return "not an answer: " + line
	}
	r := answer.Response
	return strings.TrimSpace(r.RequestID + " " + r.Response.Behavior + " " + string(r.Response.Input) + r.Response.Message)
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
		say(askLine("req-1", "AskUserQuestion", `{"questions":[]}`, "", true))
		text(heard(stdin))
	case "ask-withdrawn":
		say(askLine("req-1", "Bash", command, "", false))
		say(`{"type":"control_cancel_request","request_id":"req-1"}`)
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
			s.m.Answer(id, "req-2", true)
			s.m.Answer(otherID, "req-1", true)
			time.Sleep(100 * time.Millisecond)
			if entries := s.m.Pending(); entries[len(entries)-1].Entry.Kind != KindApproval || s.m.Idle() {
				t.Fatalf("it no longer waits: %+v", entries)
			}
			s.m.Answer(id, "req-1", c.approve)
			s.m.Answer(id, "req-1", !c.approve)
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
	s.m.Answer(id, "req-2", true)
	s.m.Answer(id, "req-1", true)
	second := s.waitEntry(KindApproval, 2)
	if second.ID != "req-2" || !second.Cut || Length(second.Request) != MaxRequest || !strings.Contains(second.Request, `"file_path": "/tmp/a"`) {
		t.Errorf("second %s cut %t length %d", second.ID, second.Cut, Length(second.Request))
	}
	s.m.Answer(id, "req-2", true)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); !strings.HasPrefix(got, "prompt,approval,approval-answer,approval,") {
		t.Errorf("kinds %s", got)
	}
	if got := texts(entries); !strings.Contains(got, "req-1 allow") || !strings.Contains(got, "req-2 allow") {
		t.Errorf("claude heard %.200q", got)
	}
}

// The agent's own questions have no card yet: they are declined, never left hanging, and never shown as an approval.
func TestAQuestionIsDeclined(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-question", "default", "plan")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,turn" {
		t.Fatalf("kinds %s", got)
	}
	if got := texts(entries); got != "req-1 deny "+askInReply {
		t.Errorf("claude heard %q", got)
	}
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
	s.m.Answer(id, "req-1", true)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,approval,turn" || entries[2].Status != StatusStopped {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	s.m.Answer(id, "req-1", true)
	if got := len(s.m.Pending()); got != 3 {
		t.Errorf("%d entries after a late answer", got)
	}
}

// Stdin stays open past a result while a background task runs: what the agent asks afterwards reaches the member.
func TestAnApprovalAfterABackgroundTask(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-late", "default", "accept-all")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-1", true)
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
