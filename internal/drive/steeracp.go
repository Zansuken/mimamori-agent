package drive

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/Zansuken/mimamori-agent/internal/acp"
)

// ACP has no call to steer a turn: a second `session/prompt` sent while one runs is how a message goes in, seen with
// Antigravity 1.6.4 and OpenCode 1.19.6 (decision 0114). The turn then ends as its last prompt does.

// acpPrompt is one `session/prompt` of a turn: the first, or a message sent into it.
type acpPrompt struct {
	s *steering
	// answered, with why the agent stopped or its error.
	answered bool
	reason   string
	err      error
}

// acpPrompts are a turn's prompts. Guarded by the manager's lock.
type acpPrompts struct {
	m      *Manager
	t      *thread
	client *acp.Client
	// handover: the earlier prompt answering while a later one waits means the later one was taken (Antigravity).
	handover bool
	// flush writes what the agent said so far, before a message's entry. Called with the lock held.
	flush func()
	// params makes a `session/prompt` for a message, off the lock: it downloads its images.
	params func(msg message) (any, error)
	list   []*acpPrompt
	// changed is signalled when a prompt is sent or answered.
	changed chan struct{}
	gives   lane
}

// send writes the first prompt, listens for messages and waits for the turn to end: why the agent stopped, or the
// error of its last prompt.
func (p *acpPrompts) send(first any) (string, error) {
	p.changed = make(chan struct{}, 1)
	p.m.mu.Lock()
	err := p.start(nil, first)
	if err == nil {
		p.m.listens(p.t, p.port)
	}
	p.m.mu.Unlock()
	if err != nil {
		return "", err
	}
	for {
		if last, over := p.over(); over {
			return last.reason, last.err
		}
		<-p.changed
	}
}

// over says whether every prompt is answered, and the last one. No more goes in from then: what was on its way is
// waited for first.
func (p *acpPrompts) over() (*acpPrompt, bool) {
	waiting := func(q *acpPrompt) bool { return !q.answered }
	p.m.mu.Lock()
	done := !slices.ContainsFunc(p.list, waiting)
	if done {
		p.t.port = nil
	}
	p.m.mu.Unlock()
	if !done {
		return nil, false
	}
	p.gives.wait()
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if slices.ContainsFunc(p.list, waiting) {
		return nil, false
	}
	return p.list[len(p.list)-1], true
}

// start sends a prompt. Its answer is taken as the agent's lines are read, so an entry it writes is in its place.
// Called with the lock held.
func (p *acpPrompts) start(s *steering, params any) error {
	q := &acpPrompt{s: s}
	err := p.client.Start("session/prompt", params, func(result json.RawMessage, err error) {
		var end struct {
			Reason string `json:"stopReason"`
		}
		if err == nil {
			err = json.Unmarshal(result, &end)
		}
		p.m.mu.Lock()
		p.answered(q, end.Reason, err)
		p.m.mu.Unlock()
		p.signal()
	})
	if err == nil {
		p.list = append(p.list, q)
	}
	return err
}

func (p *acpPrompts) signal() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// answered takes a prompt's answer. Called with the lock held.
func (p *acpPrompts) answered(q *acpPrompt, reason string, err error) {
	q.answered, q.reason, q.err = true, reason, err
	i := slices.Index(p.list, q)
	var refusal *acp.Error
	if q.s != nil && errors.As(err, &refusal) {
		// It never joined: the turn ends as the others do.
		p.list = slices.Delete(p.list, i, i+1)
		p.m.refused(p.t, q.s)
		return
	}
	if err != nil || reason == "cancelled" || p.t.stopping {
		return
	}
	if q.s != nil {
		p.shown(q.s)
	}
	if p.handover && i+1 < len(p.list) && !p.list[i+1].answered {
		p.shown(p.list[i+1].s)
	}
}

// shown writes a message's entry, if it is not out yet. Called with the lock held.
func (p *acpPrompts) shown(s *steering) {
	if !slices.Contains(p.t.sending, s) {
		return
	}
	p.flush()
	p.m.taken(p.t, s)
}

// showSent writes the entry of each message given. Called with the lock held.
func (p *acpPrompts) showSent() {
	for _, s := range slices.Clone(p.t.sending) {
		if s.given {
			p.shown(s)
		}
	}
}

// port sends a message as a second prompt. Called with the lock held.
func (p *acpPrompts) port(s *steering) {
	p.gives.run(func() {
		params, err := p.params(s.msg)
		p.m.mu.Lock()
		defer p.m.mu.Unlock()
		if err != nil {
			p.m.opts.Log("thread %s: an image was not downloaded: %v", p.t.id, err)
		}
		if err != nil || p.t.stopping || p.m.closing || p.start(s, params) != nil {
			p.m.refused(p.t, s)
		}
		p.signal()
	})
}
