package drive

import (
	"slices"
)

// What waits for a turn (MIM-245, decision 0130, packages/protocol queue.ts): the queue is in the daemon's memory and,
// since 0.1.37, in the thread's own file, so that its owner's page can be told what waits, and a restart of the daemon
// runs none of it by itself: what waited is Unsent, until its owner has it sent or removed.

// maxUnsent bounds what a restart leaves: more than a page can show means the queue was not real.
const maxUnsent = 100

// QueueEntry is a message that waits, as its owner's page is told. Never an image or a file, only how many.
type QueueEntry struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	Attachments int    `json:"attachments,omitempty"`
	// Now says it was sent now but waits: the agent was not listening. Held, that it waits for the plan's limit to reset
	// (decision 0115) or for the owner's next message.
	Now  bool `json:"now,omitempty"`
	Held bool `json:"held,omitempty"`
}

// QueueReport is what waits, in the order it runs, and what a restart left unsent.
type QueueReport struct {
	Waiting []QueueEntry
	Unsent  []QueueEntry
}

// owners says the message is its owner's own words: a lead's, the watch's and a resume's are not.
func (msg message) owners() bool {
	return msg.command != "" && msg.from == "" && msg.goesOn == "" && !msg.watch && !msg.resume && msg.back == nil
}

func (msg message) parked() parked {
	return parked{Text: msg.text, Model: msg.model, Mode: msg.mode, Level: msg.level, Images: msg.images, Files: msg.files,
		Command: msg.command, Now: msg.now > 0, Helpers: msg.helpers, Agent: msg.agent, Switch: msg.switching}
}

func (p parked) entry(held bool) QueueEntry {
	return QueueEntry{ID: p.Command, Text: p.Text, Attachments: len(p.Images) + len(p.Files), Now: p.Now, Held: held}
}

// waitingParked is what the file holds of the queue: the owner's messages whose turn has not started, but those kept at
// a limit, which Parked holds. Called with the lock held.
func (t *thread) waitingParked() []parked {
	var out []parked
	// Taken out of the queue to go into the running turn, and not given to its agent yet: a crash now loses it too.
	for _, s := range t.sending {
		if !s.given && s.msg.owners() && !s.msg.kept {
			out = append(out, s.msg.parked())
		}
	}
	for _, msg := range t.queue {
		if msg.owners() && !msg.kept {
			out = append(out, msg.parked())
		}
	}
	return out
}

// Queue says what waits on the thread, for its owner's page. A thread this machine does not know has nothing.
func (m *Manager) Queue(id string) QueueReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var report QueueReport
	t, ok := m.threads[id]
	if !ok {
		return report
	}
	// What was kept at a limit goes first (resume.go).
	for _, p := range t.state.Parked {
		if p.From == "" && p.Command != "" {
			report.Waiting = append(report.Waiting, p.entry(true))
		}
	}
	for _, s := range t.sending {
		if !s.given && s.msg.owners() && !s.msg.kept {
			report.Waiting = append(report.Waiting, s.msg.parked().entry(false))
		}
	}
	for _, msg := range t.queue {
		if !msg.owners() || slices.ContainsFunc(report.Waiting, func(e QueueEntry) bool { return e.ID == msg.command }) {
			continue
		}
		report.Waiting = append(report.Waiting, msg.parked().entry(msg.kept))
	}
	for _, p := range t.state.Unsent {
		report.Unsent = append(report.Unsent, p.entry(false))
	}
	// The page's contract takes 100 of each at most: one more would have the room close the machine's channel.
	report.Waiting = report.Waiting[:min(len(report.Waiting), maxUnsent)]
	report.Unsent = report.Unsent[:min(len(report.Unsent), maxUnsent)]
	return report
}

// unsentOf moves what the last daemon left waiting to Unsent, but what was taken since, or is there already.
func (t *thread) unsentOf() {
	for _, p := range t.state.Waiting {
		if p.Command == "" || slices.Contains(t.state.Handled, p.Command) ||
			slices.ContainsFunc(t.state.Unsent, func(u parked) bool { return u.Command == p.Command }) ||
			slices.ContainsFunc(t.state.Parked, func(u parked) bool { return u.Command == p.Command }) {
			continue
		}
		t.state.Unsent = append(t.state.Unsent, p)
	}
	t.state.Waiting = nil
	if extra := len(t.state.Unsent) - maxUnsent; extra > 0 {
		// Dropped, but taken: one that comes again must not run.
		for _, p := range t.state.Unsent[:extra] {
			t.take(p.Command)
		}
		t.state.Unsent = slices.Delete(t.state.Unsent, 0, extra)
	}
}

// UnsentOnce takes its owner's order about a message a restart left unsent: send it, as a new message of the thread, or
// remove it. Either way its own id is taken, so that the message never comes again from anywhere: removed, at once;
// sent, as its turn starts (it is in the queue until then). An order already taken, or for a message that is no longer
// unsent, changes nothing.
func (at Turns) UnsentOnce(command, id, which string, send bool) {
	m := at.m
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if m.closing || !ok || t.handled(command) {
		return
	}
	t.take(command)
	i := slices.IndexFunc(t.state.Unsent, func(p parked) bool { return p.Command == which })
	if i < 0 {
		m.opts.Log("thread %s: that message is not unsent", id)
		m.save(t)
		return
	}
	p := t.state.Unsent[i]
	t.state.Unsent = slices.Delete(t.state.Unsent, i, i+1)
	if !send {
		t.take(p.Command)
		m.save(t)
		return
	}
	// Its own settings, which sendLocked takes from at.
	at.level, at.helpers, at.switching = p.Level, p.Helpers, p.Switch
	// The team's rules as they come with the order: the message is judged as any other as its turn starts.
	m.rule(t, at.rules)
	at.sendLocked(p.Command, id, message{text: p.Text, model: p.Model, mode: t.state.Rules.lowered(t.state.Agent, p.Mode),
		images: p.Images, files: p.Files, agent: p.Agent})
}
