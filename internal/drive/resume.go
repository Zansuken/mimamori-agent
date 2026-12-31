package drive

import (
	"cmp"
	"slices"
	"time"
)

// Resuming a thread at its plan's reset (MIM-152, decision 0115), on its owner's order. A turn that ends on the agent's
// usage limit is reported beside its entry, for the owner alone, and the messages that waited are kept in the thread's
// file. With an order, mima keeps the time and, one minute after the reset, asks the room before it starts: no answer,
// or no, and nothing starts. Nothing here is logged: a log says neither that a limit was reached nor when it resets.

const (
	// resumeAfter is how long after the reset a thread resumes, and resumeWithin how old a reset may be: a machine that
	// was off starts nothing later (apps/app shared/thread-limit).
	resumeAfter  = time.Minute
	resumeWithin = 12 * time.Hour
	// A reset outside of these, seen from the time the limit was reached, is not believed: the unit may have changed.
	resetPast  = time.Hour
	resetAhead = 35 * 24 * time.Hour
)

// Why mima drops an order by itself: packages/protocol ResumeDrop.
const (
	resumeExpired = "expired"
	resumeBack    = "limit-back"
	resumeLost    = "lost"
)

// limitState is the usage limit the thread's last turn ended on, in the thread's file until its next turn.
type limitState struct {
	// Turn is the number of the entry that ended the turn, and At when it did, in milliseconds.
	Turn int   `json:"turn"`
	At   int64 `json:"at"`
	// Resets is when the limit does, in milliseconds, 0 when the agent didn't say. Order is the owner's, "" for none.
	Resets int64  `json:"resets,omitempty"`
	Order  string `json:"order,omitempty"`
	// From is who started that turn when its owner did not (helpers.go).
	From string `json:"from,omitempty"`
}

// limitReport is what the room has not stored of it.
type limitReport struct {
	Turn   int    `json:"turn"`
	Resets int64  `json:"resets,omitempty"`
	Order  string `json:"order,omitempty"`
	Why    string `json:"why,omitempty"`
}

// parked is a message that waited when the limit was reached, kept until its own turn starts.
type parked struct {
	Text   string  `json:"text,omitempty"`
	Model  string  `json:"model"`
	Mode   string  `json:"mode"`
	Level  string  `json:"level,omitempty"`
	Images []Image `json:"images,omitempty"`
	Files  []File  `json:"files,omitempty"`
	// Command is the id it came with: its page may still ask for it to go in now (decision 0114). Now says it was sent now.
	Command string `json:"command,omitempty"`
	Now     bool   `json:"now,omitempty"`
	// From and Helpers are the message's: its lead wrote it, its agent may ask for helpers (helpers.go).
	From    string `json:"from,omitempty"`
	Helpers bool   `json:"helpers,omitempty"`
	// Agent is the agent it goes to with a change of agent that waits for its turn (decision 0131), and Switch says that
	// change is a switch at a usage limit (switch.go).
	Agent  string `json:"agent,omitempty"`
	Switch bool   `json:"switch,omitempty"`
}

// LimitReport is a thread's usage limit, not yet acked: packages/protocol RunnerThreadLimit. Resets is zero when the
// agent didn't say. Order and Why are an order mima dropped.
type LimitReport struct {
	Thread     string
	Rev, Turn  int
	Resets     time.Time
	Order, Why string
}

// ResumeClaim asks the room to start an order.
type ResumeClaim struct{ Thread, Order string }

// ResumeOrder is packages/protocol RunnerThreadResume.
type ResumeOrder struct {
	Order string
	On    bool
}

// ResumeGo is the room's answer: packages/protocol RunnerThreadResumeGo.
type ResumeGo struct {
	Order string
	OK    bool
	// Text is sent when no message waits.
	Text, Model, Mode string
	Rules             *Rules
	// Helpers says the turn's agent may ask for helpers (helpers.go).
	Helpers bool
	// Notes are the member's, nil from a server that doesn't know them (memory.go).
	Notes []string
}

// startedBy is who started the turn when its owner did not, "" when they did. A resume goes on with the turn that stopped.
func (msg message) startedBy() string { return cmp.Or(msg.from, msg.goesOn) }

// hitLimit notes that the running turn ends on the agent's usage limit, for run to take. A zero reset is unknown.
func (m *Manager) hitLimit(t *thread, resets time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.opts.Now()
	if resets.Before(now.Add(-resetPast)) || resets.After(now.Add(resetAhead)) {
		resets = time.Time{}
	}
	t.hit = &resets
}

// limited keeps the limit the turn ended on, whose last entry is number turn and which from started. The messages that
// waited are kept for the resume, or for the owner's next message, unless nobody knows when: then they are tried as
// before. Nor is an order to go back that came too late: its message is refused now, as any time (rewind.go). Called with
// the lock held.
func (m *Manager) limited(t *thread, turn int, resets time.Time, from string) {
	now := m.opts.Now()
	m.leftAt(t, resets)
	t.state.Limit = &limitState{Turn: turn, At: now.UnixMilli(), From: from}
	if !resets.IsZero() {
		t.state.Limit.Resets = resets.UnixMilli()
		var late []message
		for i := range t.queue {
			if t.queue[i].back != nil {
				late = append(late, t.queue[i])
				continue
			}
			// On disk from here on: one that comes again is taken already (decision 0086).
			t.take(t.queue[i].command)
			t.queue[i].kept = true
		}
		t.keep()
		t.queue, t.unparked = late, false
	}
	m.sayLimit(t, limitReport{Turn: turn, Resets: t.state.Limit.Resets})
	// It is back: the orders of the same agent that were due would only reach it again.
	for _, id := range m.ids() {
		o := m.threads[id]
		l := o.state.Limit
		if o == t || l == nil || l.Order == "" || !l.due(now) || cmp.Or(o.state.Agent, AgentClaude) != cmp.Or(t.state.Agent, AgentClaude) {
			continue
		}
		l.Resets = t.state.Limit.Resets
		m.dropResume(o, resumeBack)
	}
}

// due says the thread may resume: a minute has passed since the reset.
func (l *limitState) due(now time.Time) bool {
	return l.Resets != 0 && !now.Before(time.UnixMilli(l.Resets).Add(resumeAfter))
}

// limitAhead says a turn would only meet the limit again, or take the place of a planned resume. Called with the lock
// held.
func (m *Manager) limitAhead(t *thread) bool {
	l := t.state.Limit
	return l != nil && (l.Order != "" || (l.Resets != 0 && !l.due(m.opts.Now())))
}

// held says a turn mima would start by itself, the watch's or one on helpers' results, has to wait: for the limit, or
// for the owner, whose messages wait. Called with the lock held.
func (m *Manager) held(t *thread) bool { return len(t.state.Parked) > 0 || m.limitAhead(t) }

// crowded says a helper's lead has as many at work as it may: this one waits for a place, as a new one is refused
// (decision 0113). Called with the lock held.
func (m *Manager) crowded(t *thread) bool {
	lead := m.lead(t)
	if lead == nil {
		return false
	}
	working := 0
	for _, h := range m.helpers(lead.id) {
		if h.busy {
			working++
		}
	}
	return working >= maxHelpersAtOnce
}

// sayLimit keeps what the room has to learn. Called with the lock held.
func (m *Manager) sayLimit(t *thread, out limitReport) {
	t.state.LimitOut = &out
	if t.state.Lost && t.state.LimitRev == 0 {
		// As sayWatch: the room may hold a later one, the clock is above any.
		t.state.LimitRev = int(m.opts.Now().UnixMilli())
	}
	t.state.LimitRev++
	m.save(t)
	m.signal()
}

// dropResume ends an order by itself and says why. Called with the lock held.
func (m *Manager) dropResume(t *thread, why string) {
	l := t.state.Limit
	order := l.Order
	l.Order, t.resumeAsked = "", time.Time{}
	m.sayLimit(t, limitReport{Turn: l.Turn, Resets: l.Resets, Order: order, Why: why})
}

// unplan ends an order without a word: the room asked, or already knows. Called with the lock held.
func (m *Manager) unplan(t *thread) {
	if l := t.state.Limit; l != nil && l.Order != "" {
		l.Order, t.resumeAsked = "", time.Time{}
		m.save(t)
		// The resume it waited for won't come: a helper's lead hears of the limit now (switch.go).
		m.release(t)
	}
}

// keep makes the file hold the kept messages whose turn has not started, and no other: a daemon that ends now loses
// none. Called with the lock held.
func (t *thread) keep() {
	t.state.Parked = nil
	add := func(msg message) {
		if msg.kept {
			t.state.Parked = append(t.state.Parked, parked{Text: msg.text, Model: msg.model, Mode: msg.mode, Level: msg.level,
				Images: msg.images, Files: msg.files, Command: msg.command, Now: msg.now > 0, From: msg.from, Helpers: msg.helpers})
		}
	}
	// One given to the agent is in Sending.
	for _, s := range t.sending {
		if !s.given {
			add(s.msg)
		}
	}
	for _, msg := range t.queue {
		add(msg)
	}
}

// unpark takes the kept messages, each in its own mode, or in mode or under the team's rules when those are stricter.
// helpers says their turns' agent may ask for some now, whatever its owner had set when they wrote. The caller queues
// them, and the file follows as each one's turn starts. Called with the lock held.
func (t *thread) unpark(mode string, helpers bool) []message {
	agent := t.state.Agent
	var waiting []message
	for _, p := range t.state.Parked {
		if at := modeRank(agent, mode); at >= 0 && at < modeRank(agent, p.Mode) {
			p.Mode = mode
		}
		msg := message{command: p.Command, text: p.Text, model: p.Model, mode: t.state.Rules.lowered(agent, p.Mode), level: p.Level,
			images: p.Images, files: p.Files, from: p.From, helpers: helpers, kept: true}
		if p.Now {
			t.nows++
			msg.now = t.nows
		}
		waiting = append(waiting, msg)
	}
	t.unparked = len(waiting) > 0
	return waiting
}

// takenBack writes the kept messages as prompts no turn ran for: their thread goes back to before them, and they are
// taken back with the rest. Called with the lock held.
func (m *Manager) takenBack(t *thread) {
	kept := t.unpark("", false)
	t.state.Parked, t.unparked = nil, false
	for _, msg := range kept {
		m.emit(t, m.promptEntry(t, msg))
	}
}

// forgetResume ends an order and drops the kept messages, as a stop does the queue. Called with the lock held.
func (m *Manager) forgetResume(t *thread) {
	m.unplan(t)
	if t.state.Parked != nil {
		t.state.Parked, t.unparked = nil, false
		m.save(t)
	}
}

// ResumeOnce takes the owner's order, or its end. A command already taken changes nothing.
func (m *Manager) ResumeOnce(command, id string, order ResumeOrder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if !ok {
		if !order.On {
			return
		}
		t = &thread{id: id, state: state{Lost: true, At: m.opts.Now().UnixMilli()}}
		m.threads[id] = t
	}
	if t.handled(command) {
		return
	}
	t.take(command)
	l := t.state.Limit
	switch {
	case !order.On:
		if l != nil && l.Order == order.Order {
			m.unplan(t)
		}
	case t.busy || l == nil || l.Resets == 0:
		turn := max(t.state.Next-1, 0)
		m.sayLimit(t, limitReport{Turn: turn, Order: order.Order, Why: resumeLost})
	default:
		l.Order, t.resumeAsked, t.resumeNext = order.Order, time.Time{}, time.Time{}
	}
	m.save(t)
}

// Limits are the reports the room has not acked.
func (m *Manager) Limits() []LimitReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []LimitReport
	for _, id := range m.ids() {
		out := m.threads[id].state.LimitOut
		if out == nil {
			continue
		}
		r := LimitReport{Thread: id, Rev: m.threads[id].state.LimitRev, Turn: out.Turn, Order: out.Order, Why: out.Why}
		if out.Resets != 0 {
			r.Resets = time.UnixMilli(out.Resets)
		}
		all = append(all, r)
	}
	return all
}

// AckLimit says the room stored the report rev, and what it does next: "switch", "wait" or "" (MIM-246).
func (m *Manager) AckLimit(id string, rev int, next string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.threads[id]; ok && rev >= t.state.LimitRev && t.state.LimitOut != nil {
		t.state.LimitOut = nil
		m.save(t)
		// Nothing follows the limit: a helper's lead hears of it now (switch.go). Else what follows has a while to start.
		if next == "" {
			m.release(t)
		} else if t.state.Withheld != nil {
			t.state.WithheldAt = m.opts.Now().UnixMilli()
			m.save(t)
		}
	}
}

// LookResumes asks the room for the next order that is due, one at a time: the thread stopped first goes first, and the
// next one once the turn before it ended or waits for its owner. Called only while the room is reached.
func (m *Manager) LookResumes() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	now := m.opts.Now()
	taken := false
	var due []*thread
	for _, id := range m.ids() {
		t := m.threads[id]
		if t.resuming && t.busy && len(t.asks) == 0 {
			taken = true
		}
		l := t.state.Limit
		if l == nil || l.Order == "" {
			continue
		}
		if !now.Before(time.UnixMilli(l.Resets).Add(resumeWithin)) {
			m.dropResume(t, resumeExpired)
			continue
		}
		if !t.resumeAsked.IsZero() {
			if now.Sub(t.resumeAsked) <= claimLost {
				taken = true
			} else {
				t.resumeAsked = time.Time{}
			}
		}
		if l.due(now) && !now.Before(t.resumeNext) && m.idle(t) && !m.crowded(t) {
			due = append(due, t)
		}
	}
	if taken || len(due) == 0 {
		return
	}
	first := slices.MinFunc(due, func(a, b *thread) int {
		return cmp.Or(cmp.Compare(a.state.Limit.At, b.state.Limit.At), cmp.Compare(a.id, b.id))
	})
	first.resumeAsked, first.resumeSent = now, false
}

// ResumeClaims are the claims not yet sent.
func (m *Manager) ResumeClaims() []ResumeClaim {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []ResumeClaim
	for _, id := range m.ids() {
		if t := m.threads[id]; !t.resumeAsked.IsZero() && !t.resumeSent {
			t.resumeSent = true
			all = append(all, ResumeClaim{Thread: id, Order: t.state.Limit.Order})
		}
	}
	return all
}

// AllowResume is the room's answer to a claim: yes, and the turn begins, once.
func (m *Manager) AllowResume(id string, answer ResumeGo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.closing {
		return
	}
	l := t.state.Limit
	if l == nil || l.Order == "" || l.Order != answer.Order || t.resumeAsked.IsZero() {
		return
	}
	t.resumeAsked = time.Time{}
	if !answer.OK || !m.idle(t) || m.crowded(t) {
		t.resumeNext = m.opts.Now().Add(claimLost)
		return
	}
	// A helper's hold its lead's mode too. What they forbid is refused as the turn starts, and says why.
	t.state.Rules = m.ruled(t, answer.Rules)
	waiting := t.unpark(answer.Mode, answer.Helpers)
	if len(waiting) == 0 {
		waiting = []message{{text: answer.Text, model: answer.Model, mode: answer.Mode, helpers: answer.Helpers, goesOn: l.From}}
	}
	waiting[0].resume = true
	m.learnNotes(answer.Notes)
	t.queue = waiting[1:]
	// begin saves the order's end with the turn's start: a crash loses both or neither.
	m.begin(t, waiting[0])
}
