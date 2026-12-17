package drive

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"
)

// Approvals (MIM-93, decision 0075): with `--permission-prompt-tool stdio`, Claude Code writes a `can_use_tool` request
// on stdout when a tool call needs its person, and waits for the answer on stdin. Each becomes an `approval` entry, one
// at a time per thread, and only the member's answer lets the call go ahead: nothing here approves by itself.

// lingerAfterTasks is how long stdin stays open once the last background task ended past a result, for the agent to
// take its turn on it: it may ask then.
const lingerAfterTasks = 30 * time.Second

const (
	deniedByMember = "The member denied this request in Mimamori."
	askInReply     = "Mimamori can't show this yet. Write the question, or the whole plan, in your reply and end your turn: " +
		"the member answers with their next message."
)

// control is a line of Claude Code's control channel.
type control struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string          `json:"subtype"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"input"`
		Reason  string          `json:"decision_reason"`
		// NeedsPerson is a tool that is itself a question to the person, not a call to allow.
		NeedsPerson bool `json:"requires_user_interaction"`
	} `json:"request"`
}

// ask is a request waiting for the member.
type ask struct {
	id, tool, reason string
	input            json.RawMessage
}

// control takes a line of the control channel, and says whether the line was one.
func (m *Manager) control(t *thread, raw []byte) bool {
	var line control
	if json.Unmarshal(raw, &line) != nil {
		return false
	}
	switch line.Type {
	case "control_request":
		m.mu.Lock()
		defer m.mu.Unlock()
		r := line.Request
		switch {
		case r.Subtype != "can_use_tool":
			t.stdin.send(controlError(line.RequestID, "not supported"))
		case r.NeedsPerson || r.Tool == "AskUserQuestion" || r.Tool == "ExitPlanMode":
			t.stdin.send(controlAnswer(line.RequestID, nil, askInReply))
		case !ValidApproval(line.RequestID) || r.Tool == "" || len(r.Tool) > maxToolName:
			t.stdin.send(controlAnswer(line.RequestID, nil, "Mimamori could not show this request."))
		default:
			t.asks = append(t.asks, ask{line.RequestID, r.Tool, r.Reason, r.Input})
			if len(t.asks) == 1 {
				m.showAsk(t)
			}
		}
		return true
	case "control_cancel_request":
		m.mu.Lock()
		defer m.mu.Unlock()
		for i, a := range t.asks {
			if a.id == line.RequestID {
				if i == 0 {
					m.endAsk(t, AnswerWithdrawn)
				} else {
					t.asks = append(t.asks[:i:i], t.asks[i+1:]...)
				}
				break
			}
		}
		return true
	case "control_response":
		return true
	}
	return false
}

// Answer is the member's answer to the approval the thread waits on. One to any other approval changes nothing.
func (m *Manager) Answer(id, approval string, approve bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.closing || t.stopping || t.stdin == nil || len(t.asks) == 0 || t.asks[0].id != approval {
		m.opts.Log("thread %s: an answer to no waiting approval", id)
		return
	}
	if approve {
		t.stdin.send(controlAnswer(approval, t.asks[0].input, ""))
		m.endAsk(t, AnswerApproved)
		return
	}
	t.stdin.send(controlAnswer(approval, nil, deniedByMember))
	m.endAsk(t, AnswerDenied)
}

// endAsk journals what became of the first request, then shows the next. Called with the lock held.
func (m *Manager) endAsk(t *thread, answer string) {
	m.emit(t, Entry{Kind: KindAnswer, At: stamp(m.opts.Now()), ID: t.asks[0].id, Answer: answer})
	t.asks = t.asks[1:]
	if len(t.asks) > 0 {
		m.showAsk(t)
	}
}

// showAsk journals the first waiting request. Called with the lock held.
func (m *Manager) showAsk(t *thread) {
	a := t.asks[0]
	request := t.masker.Text(requestText(a.tool, a.input))
	entry := Entry{Kind: KindApproval, At: stamp(m.opts.Now()), ID: a.id, Name: a.tool, Request: cut(request, MaxRequest), Cut: Length(request) > MaxRequest}
	if reason := cut(strings.TrimSpace(t.masker.Text(a.reason)), MaxReason); reason != "" {
		entry.Reason = &reason
	}
	m.emit(t, entry)
}

// requestText is what a call asks for, whole: a command as it is when nothing else changes what it does, else the
// tool's input.
func requestText(tool string, input json.RawMessage) string {
	if tool == "Bash" || tool == "PowerShell" {
		var fields map[string]any
		if json.Unmarshal(input, &fields) == nil {
			command, plain := fields["command"].(string)
			for name, value := range fields {
				switch {
				// How long it may take changes nothing of what it does; the description is the agent's own words.
				case name == "command" || name == "description" || name == "timeout":
				case name == "run_in_background" && value == false:
				default:
					plain = false
				}
			}
			if plain {
				return command
			}
		}
	}
	var out bytes.Buffer
	if json.Indent(&out, input, "", "  ") != nil {
		return string(input)
	}
	return out.String()
}

// controlAnswer lets the call go ahead with its own input, or refuses it with the message when input is nil.
func controlAnswer(id string, input json.RawMessage, message string) []byte {
	var answer any = struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message"`
	}{"deny", message}
	if input != nil {
		answer = struct {
			Behavior string          `json:"behavior"`
			Input    json.RawMessage `json:"updatedInput"`
		}{"allow", input}
	}
	return controlLine(map[string]any{"subtype": "success", "request_id": id, "response": answer})
}

func controlError(id, message string) []byte {
	return controlLine(map[string]any{"subtype": "error", "request_id": id, "error": message})
}

func controlLine(response map[string]any) []byte {
	raw, _ := json.Marshal(map[string]any{"type": "control_response", "response": response})
	return append(raw, '\n')
}

// feeder writes to a process's stdin off the caller's path: a full pipe never holds the manager's lock, which the
// reader of that process's output needs.
type feeder struct {
	mu     sync.Mutex
	lines  [][]byte
	closed bool
	wake   chan struct{}
}

func feed(w io.WriteCloser) *feeder {
	f := &feeder{wake: make(chan struct{}, 1)}
	go func() {
		defer func() { _ = w.Close() }()
		for range f.wake {
			for {
				f.mu.Lock()
				if len(f.lines) == 0 {
					closed := f.closed
					f.mu.Unlock()
					if closed {
						return
					}
					break
				}
				line := f.lines[0]
				f.lines = f.lines[1:]
				f.mu.Unlock()
				if _, err := w.Write(line); err != nil {
					return
				}
			}
		}
	}()
	return f
}

func (f *feeder) send(line []byte) {
	f.mu.Lock()
	if !f.closed {
		f.lines = append(f.lines, line)
	}
	f.mu.Unlock()
	f.signal()
}

// close closes stdin once what was sent is written: Claude Code then ends after its turn.
func (f *feeder) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.signal()
}

func (f *feeder) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// listener decides when a turn's stdin closes. Claude Code ends once stdin is closed, and can't ask anything after:
// stdin stays open past a result while background tasks run, as the agent takes its turn again when they end.
type listener struct {
	stdin  *feeder
	linger time.Duration
	tasks  int
	ended  bool
	timer  *time.Timer
}

func (l *listener) line(raw []byte) {
	var line struct {
		Type    string            `json:"type"`
		Subtype string            `json:"subtype"`
		Tasks   []json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(raw, &line) != nil {
		return
	}
	switch {
	case line.Type == "result":
		l.ended = true
		if l.tasks == 0 {
			l.stdin.close()
		}
	case line.Type == "system" && line.Subtype == "background_tasks_changed":
		l.tasks = len(line.Tasks)
		l.stop()
		if l.tasks == 0 && l.ended {
			l.timer = time.AfterFunc(l.linger, l.stdin.close)
		}
	case line.Type == "assistant" || line.Type == "control_request" || line.Subtype == "thinking_tokens":
		// The agent took its turn again, perhaps with a long thought first: its next result closes stdin.
		l.ended = false
		l.stop()
	}
}

// end is the process gone: nothing more to write.
func (l *listener) end() {
	l.stop()
	l.stdin.close()
}

func (l *listener) stop() {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
}
