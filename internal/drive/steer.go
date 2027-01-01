package drive

import (
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// A message sent into the running turn (decision 0114). The manager decides where it goes, and a driver only carries
// it: it says when its agent listens, sends each message it was given through dispatch, then says what became of it:
// taken, refused, or nothing, which leaves it unsure when the turn ends.

// How a prompt sent into a running turn went (packages/protocol PromptEntry).
const (
	SentDuring = "during"
	SentUnsure = "unsure"
)

// isCommand tells a message an agent would read as one of its own commands: it waits for a turn of its own. OpenCode
// runs any text that starts with a slash as one, whose template may run a shell without asking, so all of them wait.
func isCommand(text string) bool {
	return strings.HasPrefix(strings.TrimLeftFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }), "/")
}

// steering is a message on its way into the running turn.
type steering struct {
	msg message
	// given says its agent's port has it, and entry is its prompt entry, made then. sent says it was written to the
	// agent, which the port does off the lock, later: until then the agent is known not to have it.
	given, sent bool
	entry       Entry
}

// SteerOnce is SendOnce for a message that goes into the running turn, when its agent takes it. With nothing running
// it is an ordinary message.
func (m *Manager) SteerOnce(command, id, text, model, mode string, images ...Image) {
	m.At("").SteerOnce(command, id, text, model, mode, images...)
}

// SteerOnce is Manager.SteerOnce with the level the message was written with.
func (at Turns) SteerOnce(command, id, text, model, mode string, images ...Image) {
	at.send(command, id, message{text: text, model: model, mode: mode, images: images, files: at.files, inherit: true})
}

// NowOnce sends the waiting message `waiting` into the running turn. command is the order's own id.
func (m *Manager) NowOnce(command, id, waiting string) {
	m.At("").NowOnce(command, id, waiting)
}

// NowOnce is Manager.NowOnce with the team's rules the order came with.
func (at Turns) NowOnce(command, id, waiting string) {
	m := at.m
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if m.closing || !ok || t.handled(command) {
		return
	}
	t.take(command)
	m.rule(t, at.rules)
	i := slices.IndexFunc(t.queue, func(msg message) bool { return msg.command == waiting })
	if i < 0 {
		m.opts.Log("thread %s: that message waits no more", id)
		m.save(t)
		return
	}
	msg := t.queue[i]
	if msg.from != "" {
		// Not its owner's words: they wait for a turn of their own (decision 0113).
		m.opts.Log("thread %s: a lead's message waits for the turn's end", id)
		m.save(t)
		return
	}
	t.queue = slices.Delete(t.queue, i, i+1)
	m.steer(t, msg)
	m.save(t)
}

// mayGo says whether msg may go into t's running turn now: the turn is not being stopped, the agent waits for no
// answer (decision 0076), and the team's rules refuse neither the turn's mode nor the message's own (decision 0112).
// Called with the lock held.
func (m *Manager) mayGo(t *thread, msg message) bool {
	return !t.stopping && !m.closing && len(t.asks) == 0 && !t.outruled(t.mode) && !t.outruled(msg.mode)
}

// steer sends msg into t's running turn, or puts it first in the queue when it can't go in now, or would be read as a
// command. Called with the lock held, t busy.
func (m *Manager) steer(t *thread, msg message) {
	t.nows++
	msg.now = t.nows
	if isCommand(msg.text) || msg.back != nil || !m.mayGo(t, msg) {
		t.first(msg)
		return
	}
	s := &steering{msg: msg}
	t.sending = append(t.sending, s)
	if t.port != nil {
		m.give(t, s)
	}
}

// first puts a message that was sent now before the ones only waiting, after those sent now before it.
func (t *thread) first(msg message) {
	i := 0
	for i < len(t.queue) && t.queue[i].now > 0 && t.queue[i].now < msg.now {
		i++
	}
	t.queue = slices.Insert(t.queue, i, msg)
}

// listens says the running turn's agent takes messages through port from now on, and gives it those held. port is
// called with the lock held, and returns at once. Called with the lock held.
func (m *Manager) listens(t *thread, port func(*steering)) {
	if t.stopping || m.closing {
		return
	}
	t.port = port
	for _, s := range slices.Clone(t.sending) {
		if !s.given {
			m.give(t, s)
		}
	}
}

// give hands s to the agent. From here it is never sent again unless the agent is known not to have taken it, so what
// is needed to say it is unsure is on disk first. Called with the lock held.
func (m *Manager) give(t *thread, s *steering) {
	// Asked again here: a message held for its agent may meet a question, or stricter rules.
	if !m.mayGo(t, s.msg) {
		t.drop(s)
		t.first(s.msg)
		return
	}
	s.given = true
	t.take(s.msg.command)
	s.entry = Entry{Kind: KindPrompt, At: stamp(m.opts.Now()), Text: cut(t.masker.Text(s.msg.text), MaxText),
		Model: t.turnModel, Mode: t.mode, Images: s.msg.images, Attached: s.msg.files, Sent: SentDuring, Message: s.msg.command}
	t.state.Sending = append(t.state.Sending, s.entry)
	m.save(t)
	t.port(s)
}

// dispatch sends s with send, once its port has what it needed from off the lock (err if it could not). Every port
// goes through it: a question, a stop, stricter rules or the turn's end may have come while an image downloaded. One
// that is not sent goes first, and dispatch says false. send must not block. Called with the lock held.
func (m *Manager) dispatch(t *thread, s *steering, err error, send func() bool) bool {
	if !slices.Contains(t.sending, s) {
		return false
	}
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
	}
	if err != nil || t.port == nil || !m.mayGo(t, s.msg) || !send() {
		m.refused(t, s)
		return false
	}
	s.sent = true
	return true
}

// waiting are the messages not run yet: those in the queue, and those on their way into the turn, which may wait
// again. A change of mode reaches them all.
func (t *thread) waiting() []*message {
	all := make([]*message, 0, len(t.queue)+len(t.sending))
	for i := range t.queue {
		all = append(all, &t.queue[i])
	}
	for _, s := range t.sending {
		all = append(all, &s.msg)
	}
	return all
}

// drop takes s out of what is being sent, and says whether it was there: what became of it is said once.
func (t *thread) drop(s *steering) bool {
	i := slices.Index(t.sending, s)
	if i < 0 {
		return false
	}
	t.sending = slices.Delete(t.sending, i, i+1)
	t.state.Sending = slices.DeleteFunc(t.state.Sending, func(e Entry) bool { return e.Message == s.msg.command })
	return true
}

// sent is the message the agent was sent under this id and said nothing of yet, nil if none.
func (t *thread) sent(id string) *steering {
	for _, s := range t.sending {
		if s.sent && s.msg.command == id {
			return s
		}
	}
	return nil
}

// awaits tells whether the agent was given a message it has not said anything of.
func (t *thread) awaits() bool {
	return slices.ContainsFunc(t.sending, func(s *steering) bool { return s.given })
}

// taken writes s's entry: the agent has it. Called with the lock held.
func (m *Manager) taken(t *thread, s *steering) {
	if !t.drop(s) {
		return
	}
	entry := s.entry
	entry.At = stamp(m.opts.Now())
	m.emit(t, entry)
	// The agent has not answered it: where the conversation is has no name yet.
	t.said("")
}

// refused is a message the agent is known not to have: it goes first, or with a stop it goes with the queue. Called
// with the lock held.
func (m *Manager) refused(t *thread, s *steering) {
	if !t.drop(s) {
		return
	}
	if t.stopping {
		t.take(s.msg.command)
	} else {
		t.first(s.msg)
	}
	m.save(t)
}

// over writes that the turn ended while its process goes on, a message given to it still to be taken. Called with the
// lock held.
func (m *Manager) over(t *thread, status, failure string) {
	if status == StatusFailed {
		m.turnFailed(t)
	}
	t.over = true
	m.emit(t, turnEntry(m.opts.Now(), status, failure))
	m.opts.Log("thread %s: turn %s", t.id, status)
}

// began writes s's prompt: after over, the agent took it as a turn of its own. Called with the lock held.
func (m *Manager) began(t *thread, s *steering) {
	if !t.drop(s) {
		return
	}
	t.over = false
	if w := t.state.Watch; w != nil {
		w.Turn = false
	}
	entry := s.entry
	entry.At, entry.Sent = stamp(m.opts.Now()), ""
	m.emit(t, entry)
}

// settleSent ends what was being sent when the turn's process did: what was never sent goes first in the queue, and what
// was sent without a word is unsure, never sent again. Called with the lock held.
func (m *Manager) settleSent(t *thread) {
	t.port = nil
	for _, s := range slices.Clone(t.sending) {
		if !s.sent {
			t.drop(s)
			if t.stopping {
				t.take(s.msg.command)
			} else {
				t.first(s.msg)
			}
			continue
		}
		t.drop(s)
		entry := s.entry
		entry.At, entry.Sent = stamp(m.opts.Now()), SentUnsure
		m.emit(t, entry)
	}
}

// lane runs the calls that give an agent its messages, one at a time and in order, off the manager's lock.
type lane struct {
	mu    sync.Mutex
	calls []func()
	busy  bool
	left  sync.WaitGroup
}

func (l *lane) run(call func()) {
	l.left.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
	if !l.busy {
		l.busy = true
		go l.work()
	}
}

func (l *lane) work() {
	for {
		l.mu.Lock()
		if len(l.calls) == 0 {
			l.busy = false
			l.mu.Unlock()
			return
		}
		call := l.calls[0]
		l.calls = l.calls[1:]
		l.mu.Unlock()
		call()
		l.left.Done()
	}
}

// wait returns once every call run so far has ended.
func (l *lane) wait() { l.left.Wait() }
