package drive

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// Approvals (MIM-93, decision 0075), questions and plans (MIM-75, decision 0076): with `--permission-prompt-tool stdio`,
// Claude Code writes a `can_use_tool` request on stdout when a tool call needs its person, and waits for the answer on
// stdin. Each becomes an entry, one at a time per thread, and only the member's answer lets the call go ahead: nothing
// here approves by itself.

// lingerAfterTasks is how long stdin stays open once the last background task ended past a result, for the agent to
// take its turn on it: it may ask then.
const lingerAfterTasks = 30 * time.Second

const (
	deniedByMember = "The member denied this request in Mimamori."
	planDenied     = "The member did not approve this plan. Ask what to change in your reply and end your turn: they answer with " +
		"their next message."
	askInReply = "Mimamori can't show this. Write the question, or the whole plan, in your reply and end your turn: " +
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
		// ReasonType is what asked: `hook` or `rule` for the machine's own, which no lasting approval silences.
		ReasonType  string       `json:"decision_reason_type"`
		Suggestions []suggestion `json:"permission_suggestions"`
		// NeedsPerson is a tool that is itself a question to the person, not a call to allow.
		NeedsPerson bool `json:"requires_user_interaction"`
	} `json:"request"`
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`
}

// suggestion is a permission Claude Code proposes to keep with an approval.
type suggestion struct {
	Type     string `json:"type"`
	Behavior string `json:"behavior"`
	Rules    []struct {
		Tool    string `json:"toolName"`
		Content string `json:"ruleContent"`
	} `json:"rules"`
}

// Claude Code's own tools that are a question to the person: handing over a plan, and asking.
const (
	planTool     = "ExitPlanMode"
	questionTool = "AskUserQuestion"
)

// ask is a request waiting for the member.
type ask struct {
	id, tool, reason string
	input            json.RawMessage
	// plan is a plan's text.
	plan string
	// questions are the agent's, as it wrote them: their answers are named by their text.
	questions []Question
	// rule is what "Don't ask again" keeps, as a permission rule's content, and always the start of commands it covers.
	rule, always string

	// Antigravity's (antigravity.go): the request to answer, the call it is about, what to answer to allow or deny it,
	// agy's title for it, how to show it, and where its questions' answers go.
	rpc               json.RawMessage
	call, allow, deny string
	title             string
	request           func(masker *mask.Masker) string
	fields            []field

	// Pi's (pi.go): the dialog its extension opened, whose id is rpc.
	dialog string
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
		case !ValidApproval(line.RequestID) || r.Tool == "" || len(r.Tool) > maxToolName:
			t.stdin.send(controlAnswer(line.RequestID, nil, "Mimamori could not show this request."))
		case t.offer != "" && r.Tool == "mcp__"+t.offer+"__"+notes.Tool && r.Input != nil && !t.stopping:
			// In Plan, Claude Code asks though `--allowedTools` names it. By its whole name, on this turn's server: it offers a
			// note to the member, who decides (decision 0132).
			t.stdin.send(controlAnswer(line.RequestID, r.Input, ""))
		default:
			a := ask{id: line.RequestID, tool: r.Tool, reason: r.Reason, input: r.Input}
			switch {
			case r.Tool == planTool:
				a.plan = planText(r.Input)
			case r.Tool == questionTool:
				a.questions = questionsOf(r.Input)
			case !r.NeedsPerson:
				if r.ReasonType != "hook" && r.ReasonType != "rule" {
					a.rule, a.always = lastingRule(r.Tool, r.Suggestions, &t.masker)
				}
			}
			if (r.NeedsPerson || r.Tool == planTool || r.Tool == questionTool) && a.plan == "" && a.questions == nil {
				// A question in a shape Mimamori has no card for.
				t.stdin.send(controlAnswer(line.RequestID, nil, askInReply))
				return true
			}
			t.asks = append(t.asks, a)
			if len(t.asks) == 1 {
				m.showAsk(t)
			}
		}
		return true
	case "control_cancel_request":
		m.mu.Lock()
		defer m.mu.Unlock()
		m.withdraw(t, func(a ask) bool { return a.id == line.RequestID })
		return true
	case "control_response":
		// Its answer to a change of mode (Mode). A refusal, as a policy of the machine's may give, leaves the mode as it was.
		mode, ok := strings.CutPrefix(line.Response.RequestID, modeRequest)
		if !ok {
			return true
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if line.Response.Subtype != "error" {
			t.live = mode
			return true
		}
		m.opts.Log("thread %s: Claude Code refused the mode %s", t.id, mode)
		// The thread shows a stricter mode than the agent runs in: it must not go on unasked. A looser one refused only
		// means more questions.
		if mode == t.mode && looser(t.live, mode) && !t.stopping && !m.closing && t.cmd != nil {
			t.refused = true
			go killTree(t.cmd, t.done)
		}
		return true
	}
	return false
}

// asked is the thread whose shown request is this one, or nil: an answer to any other changes nothing. Called with the
// lock held.
func (m *Manager) asked(id, request string) *thread {
	t, ok := m.threads[id]
	if !ok || m.closing || t.stopping || t.stdin == nil || len(t.asks) == 0 || t.asks[0].id != request {
		m.opts.Log("thread %s: an answer to nothing waiting", id)
		return nil
	}
	return t
}

// Answer is the member's answer to the approval the thread waits on. `always` approves the commands it covers too, for
// the turn and for every later one in the project's folder.
func (m *Manager) Answer(id, approval string, approve, always bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.asked(id, approval)
	if t == nil || t.asks[0].questions != nil {
		return
	}
	a := t.asks[0]
	m.endAsk(t, Entry{Kind: KindAnswer, ID: a.id, Answer: m.driver(t).answer(t, a, approve, always)})
}

// Reply is the member's answers to the questions the thread waits on, one per question.
func (m *Manager) Reply(id, question string, replies []Reply) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.asked(id, question)
	if t == nil {
		return
	}
	a := t.asks[0]
	if len(a.questions) == 0 || len(replies) != len(a.questions) {
		m.opts.Log("thread %s: answers that do not match its questions", id)
		return
	}
	var answers, shown []string
	for i, reply := range replies {
		q := a.questions[i]
		offered := ValidReply(reply) && (q.Multiple || len(reply.Choices) <= 1)
		for _, choice := range reply.Choices {
			offered = offered && choice < len(q.Options)
		}
		if !offered {
			m.opts.Log("thread %s: an answer its question does not offer", id)
			return
		}
		answer := joinAnswer(q, reply)
		answers = append(answers, answer)
		shown = append(shown, cut(t.masker.Text(answer), MaxAnswer))
	}
	if m.driver(t).reply(t, a, replies, answers) {
		m.endAsk(t, Entry{Kind: KindQuestionAnswer, ID: a.id, Answers: shown})
	}
}

// Mode changes the thread's permission mode while it works: each agent says from when (driver.mode). What already waits
// for the member still does. With no turn running there is nothing to change: each message brings its mode.
func (m *Manager) Mode(id, mode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.closing {
		return
	}
	if mode == "plan" {
		// A watch can't be on in Plan (MIM-137).
		m.unwatch(t)
	}
	if !t.busy {
		if ValidMode(mode) && t.state.Mode != mode {
			t.state.Mode = mode
			m.save(t)
		}
		return
	}
	if t.state.Rules.refusal(t.state.Agent, mode) != "" {
		m.opts.Log("thread %s: a mode the team doesn't allow", id)
		return
	}
	m.driver(t).mode(t, mode)
	t.picked = ""
	if t.mode != mode {
		t.picked = mode
	}
	// What its owner set is the measure of a change of agent (decision 0131), whatever the running turn keeps.
	if ValidMode(mode) && t.state.Mode != mode {
		t.state.Mode = mode
		m.save(t)
	} else if t.unparked {
		m.save(t)
	}
	m.tighten(t)
}

// withdraw ends the first waiting request that matches: its agent no longer needs an answer. Called with the lock held.
func (m *Manager) withdraw(t *thread, matches func(a ask) bool) {
	for i, a := range t.asks {
		if !matches(a) {
			continue
		}
		if i == 0 {
			m.endAsk(t, withdrawn(a))
		} else {
			t.asks = append(t.asks[:i:i], t.asks[i+1:]...)
		}
		return
	}
}

// modeRequest starts the id of a change of mode, which ends with the mode, so that its answer says which.
const modeRequest = "mimamori-mode-"

const modeRefused = "Claude Code refused the stricter permission mode, so the turn was stopped. Your next message runs in that mode."

// looser says whether mode a lets the agent do more unasked than mode b. Plan and Ask each time both ask.
func looser(a, b string) bool {
	rank := map[string]int{"accept-edits": 1, "accept-all": 2}
	return rank[a] > rank[b]
}

func modeLine(mode string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": modeRequest + mode,
		"request": map[string]string{"subtype": "set_permission_mode", "mode": claudeMode(mode)}})
	return append(raw, '\n')
}

// claudeMode is Claude Code's name for a thread's mode.
func claudeMode(mode string) string {
	switch mode {
	case "ask":
		return "default"
	case "accept-edits":
		return "acceptEdits"
	case "accept-all":
		return "bypassPermissions"
	}
	return "plan"
}

func withdrawn(a ask) Entry {
	if a.questions != nil {
		return Entry{Kind: KindQuestionAnswer, ID: a.id}
	}
	return Entry{Kind: KindAnswer, ID: a.id, Answer: AnswerWithdrawn}
}

// endAsk journals what became of the first request, then shows the next. Called with the lock held.
func (m *Manager) endAsk(t *thread, answer Entry) {
	answer.At = stamp(m.opts.Now())
	m.emit(t, answer)
	t.asks = t.asks[1:]
	if len(t.asks) > 0 {
		m.showAsk(t)
	}
}

// showAsk journals the first waiting request. Called with the lock held.
func (m *Manager) showAsk(t *thread) {
	a := t.asks[0]
	if a.questions != nil {
		entry := Entry{Kind: KindQuestion, At: stamp(m.opts.Now()), ID: a.id}
		for _, q := range a.questions {
			entry.Questions = append(entry.Questions, shownQuestion(q, &t.masker))
		}
		m.emit(t, entry)
		return
	}
	text := a.plan
	switch {
	case a.request != nil:
		text = a.request(&t.masker)
	case text == "":
		text = requestText(a.tool, a.input)
	}
	request := t.masker.Text(text)
	entry := Entry{Kind: KindApproval, At: stamp(m.opts.Now()), ID: a.id, Name: a.tool, Request: cut(request, MaxRequest), Cut: Length(request) > MaxRequest, Always: a.always}
	if reason := cut(strings.TrimSpace(t.masker.Text(a.reason)), MaxReason); reason != "" {
		entry.Reason = &reason
	}
	m.emit(t, entry)
}

func planText(input json.RawMessage) string {
	var fields struct {
		Plan string `json:"plan"`
	}
	_ = json.Unmarshal(input, &fields)
	return strings.TrimSpace(fields.Plan)
}

// questionsOf reads the agent's questions, nil when they are not in a shape the card shows.
func questionsOf(input json.RawMessage) []Question {
	var fields struct {
		Questions []struct {
			Question string   `json:"question"`
			Multiple bool     `json:"multiSelect"`
			Options  []Option `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(input, &fields) != nil || len(fields.Questions) == 0 || len(fields.Questions) > MaxQuestions {
		return nil
	}
	var questions []Question
	for _, q := range fields.Questions {
		if strings.TrimSpace(q.Question) == "" || len(q.Options) > MaxOptions {
			return nil
		}
		for _, option := range q.Options {
			if strings.TrimSpace(option.Label) == "" {
				return nil
			}
		}
		questions = append(questions, Question{q.Question, q.Multiple, q.Options})
	}
	return questions
}

// shownQuestion is a question as the thread keeps it: masked, and within the contract's bounds.
func shownQuestion(q Question, masker *mask.Masker) Question {
	shown := Question{Question: cutMarked(masker.Text(q.Question), MaxQuestion), Multiple: q.Multiple, Options: []Option{}}
	for _, option := range q.Options {
		shown.Options = append(shown.Options, Option{
			cutMarked(masker.Text(option.Label), MaxLabel), cutMarked(masker.Text(option.Description), MaxDescribed),
		})
	}
	return shown
}

// lastingRule is the one permission rule Claude Code proposes to keep for a command, and the start of the commands it
// covers, in words. Both empty when it proposes none, or one the card could not say in full.
func lastingRule(tool string, suggestions []suggestion, masker *mask.Masker) (rule, always string) {
	if (tool != "Bash" && tool != "PowerShell") || len(suggestions) != 1 {
		return "", ""
	}
	s := suggestions[0]
	if s.Type != "addRules" || s.Behavior != "allow" || len(s.Rules) != 1 || s.Rules[0].Tool != tool {
		return "", ""
	}
	rule = s.Rules[0].Content
	always = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(rule, ":*"), " *"))
	if always == "" || Length(always) > MaxAlways || strings.ContainsAny(always, "*()\\\n\r") || masker.Text(always) != always {
		return "", ""
	}
	return rule, always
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

// controlAnswer lets the call go ahead with its own input, and with it the permissions to keep, or refuses it with the
// message when input is nil.
func controlAnswer(id string, input json.RawMessage, message string, keep ...any) []byte {
	var answer any = struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message"`
	}{"deny", message}
	if input != nil {
		answer = struct {
			Behavior string          `json:"behavior"`
			Input    json.RawMessage `json:"updatedInput"`
			Keep     []any           `json:"updatedPermissions,omitempty"`
		}{"allow", input, keep}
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

func (f *feeder) send(line []byte) { f.try(line) }

// try is send, and says whether the line will be written: stdin was not closed.
func (f *feeder) try(line []byte) bool {
	f.mu.Lock()
	open := !f.closed
	if open {
		f.lines = append(f.lines, line)
	}
	f.mu.Unlock()
	f.signal()
	return open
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
	// held keeps stdin open while the agent has a message to take (decision 0114). mu is the lock held around every
	// call, taken by the timer too. Both may be nil.
	held func() bool
	mu   sync.Locker
}

func (l *listener) shut() {
	if l.held == nil || !l.held() {
		l.stdin.close()
	}
}

// shutIfDone closes stdin when nothing is left to wait for, once a message is known not to go in.
func (l *listener) shutIfDone() {
	if l.ended && l.tasks == 0 && l.timer == nil {
		l.shut()
	}
}

func (l *listener) later() {
	if l.mu != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
	}
	// Fired: what holds stdin open now closes it once it is known not to go in.
	l.timer = nil
	l.shutIfDone()
}

// again is the agent taking its turn again: its next result closes stdin.
func (l *listener) again() {
	l.ended = false
	l.stop()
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
			l.shut()
		}
	case line.Type == "system" && line.Subtype == "background_tasks_changed":
		l.tasks = len(line.Tasks)
		l.stop()
		if l.tasks == 0 && l.ended {
			l.timer = time.AfterFunc(l.linger, l.later)
		}
	case line.Type == "assistant" || line.Type == "control_request" || line.Subtype == "thinking_tokens":
		// Perhaps with a long thought first.
		l.again()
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
