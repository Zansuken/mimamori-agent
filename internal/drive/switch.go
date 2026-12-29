package drive

import (
	"context"
	"fmt"

	"github.com/Zansuken/mimamori-agent/internal/changes"
)

// The switch at a usage limit (MIM-246, decision 0115 as amended): the room decides, from its owner's order, that a
// thread stopped by its agent's limit goes on with another agent, and sends a message that changes agent, marked
// `switch`. It is MIM-148's change of agent (handover.go), judged again here, and an agent at its own known limit on this
// machine is refused too. Before the new agent's first turn, what the stopped agent left in the thread's own worktree is
// committed on the thread's own branch, never pushed. A helper's lead hears of the turn that met the limit only once the
// room said what follows: then the next turn's report says that the helper changed agent, never why. Without `switch`,
// nothing here happens. Nothing here is logged: a log says neither that a limit was reached nor that a switch was one.

// switchCant is what a switch refused here says, under the message: read by whoever the thread is shared with, so it
// never says that a limit was reached.
const switchCant = "That agent can't take this thread over now, so the agent didn't change."

// atItsLimit says another thread of this machine stopped on agent's own limit, and its reset is still ahead. Called with
// the lock held.
func (m *Manager) atItsLimit(agent string, t *thread) bool {
	now := m.opts.Now().UnixMilli()
	for _, o := range m.threads {
		if l := o.state.Limit; o != t && l != nil && agentOf(o) == agent && l.Resets > now {
			return true
		}
	}
	return false
}

// switchRefusal is changeRefusal, with what a switch refuses besides. Called with the lock held.
func (m *Manager) switchRefusal(t *thread, to, mode, text string, between, switching bool) string {
	if why := m.changeRefusal(t, to, mode, text, between, switching); why != "" {
		return why
	}
	if switching && m.atItsLimit(to, t) {
		return switchCant
	}
	return ""
}

// switched notes that the change of agent just made, from agent was, is a switch: the work is committed before the new
// agent's first turn, and a helper's lead is told in its next report. Called with the lock held.
func (m *Manager) switched(t *thread, was string) {
	t.state.SaveWork, t.state.Withheld = was, nil
	t.state.Switched = t.state.Lead != ""
	m.save(t)
}

// saveWork commits what the stopped agent left in the thread's own worktree, on the thread's own branch, once, before the
// new agent's first turn: as a helper's work (helpers.go), with no Git hook run, never pushed. A thread with no worktree
// of its own, or whose worktree is on another branch (a continued one, 0098), keeps its files as they are: the new agent
// works in the same folder. Called without the lock, with the thread busy.
func (m *Manager) saveWork(t *thread) {
	m.mu.Lock()
	was := t.state.SaveWork
	if was == "" || m.closing {
		m.mu.Unlock()
		return
	}
	t.state.SaveWork = ""
	m.save(t)
	dir, id := t.state.Dir, t.id
	message := fmt.Sprintf("%s's work so far, before %s goes on", agentName(was), agentName(agentOf(t)))
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	m.mu.Unlock()
	if dir == "" || !isDir(dir) || changes.Branch(ctx, dir) != treeBranch(id) {
		return
	}
	m.commitWork(ctx, id, dir, message, true)
}

// release gives a helper's lead the result the room had it wait for: nothing follows the limit after all. Called with
// the lock held.
func (m *Manager) release(t *thread) {
	last := t.state.Withheld
	if last == nil {
		return
	}
	t.state.Withheld = nil
	m.save(t)
	lead := m.lead(t)
	if lead == nil || lead.state.Rest == restGone {
		return
	}
	m.drop(lead, last.Number)
	lead.state.Results = append(lead.state.Results, *last)
	m.save(lead)
	m.wake(lead)
}

// Orders keeps what the room says of the member's order of agents: on or not (MIM-246).
func (m *Manager) Orders(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ordered = on
}
