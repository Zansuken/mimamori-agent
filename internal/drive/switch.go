package drive

import (
	"context"
	"fmt"
	"time"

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

// withholdMost is how long a helper's report waits, once the room said a switch or a wait follows, for a turn to start or
// a resume to be planned: a switch never sent, or a wait never ordered, never keeps its lead waiting for good.
const withholdMost = 5 * time.Minute

// atItsLimit says agent is at its own limit on this machine, its reset still ahead: this thread left it there, or another
// thread stopped on it. Called with the lock held.
func (m *Manager) atItsLimit(agent string, t *thread) bool {
	now := m.opts.Now().UnixMilli()
	if t.state.Left[agent] > now {
		return true
	}
	for _, o := range m.threads {
		if l := o.state.Limit; o != t && l != nil && agentOf(o) == agent && l.Resets > now {
			return true
		}
	}
	return false
}

// changeTooNew is a change to a version of OpenCode that `mima` doesn't drive (decision 0107).
const changeTooNew = "mima can't drive the version of that agent on this machine yet, so the agent didn't change."

// switchRefusal is changeRefusal, with a version `mima` doesn't drive and what a switch refuses besides. Called with the lock held.
func (m *Manager) switchRefusal(t *thread, to, mode, text string, between, switching bool) string {
	if why := m.changeRefusal(t, to, mode, text, between, switching); why != "" {
		return why
	}
	if to == AgentOpenCode && !openCodeDriven(m.seen[to].Version, openCodeOS) {
		return changeTooNew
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

// leftAt notes when the agent of t resets, that the thread's turn just stopped on: a switch never goes back to it before.
// Called with the lock held.
func (m *Manager) leftAt(t *thread, resets time.Time) {
	now := m.opts.Now().UnixMilli()
	for agent, at := range t.state.Left {
		if at <= now {
			delete(t.state.Left, agent)
		}
	}
	if resets.IsZero() {
		return
	}
	if t.state.Left == nil {
		t.state.Left = map[string]int64{}
	}
	t.state.Left[agentOf(t)] = resets.UnixMilli()
}

// withhold keeps a helper's result from its lead until the room says what follows the limit, while the member keeps an
// order of agents on; otherwise it is the lead's at once, as before. It says whether it kept it. Called with the lock held.
func (m *Manager) withhold(t *thread, last helperResult) bool {
	if !m.ordered {
		return false
	}
	t.state.Withheld, t.state.WithheldAt = &last, m.opts.Now().UnixMilli()
	m.save(t)
	return true
}

// lookWithheld lets go of a report that waited too long for the turn or the resume the room said would follow. Called
// with the lock held.
func (m *Manager) lookWithheld(t *thread) {
	if t.state.Withheld == nil || t.busy || t.state.Limit != nil && t.state.Limit.Order != "" {
		return
	}
	if m.opts.Now().Sub(time.UnixMilli(t.state.WithheldAt)) >= withholdMost {
		m.release(t)
	}
}

// dropSwitches drops the switches that came while a turn ran which ended well: nothing to go on from. Called with the
// lock held.
func (m *Manager) dropSwitches(t *thread) {
	kept := t.queue[:0:0]
	for _, msg := range t.queue {
		if msg.switching {
			m.opts.Log("thread %s: a change of agent was dropped", t.id)
			// The room is told, so that its owner's page no longer says the switch happened.
			if msg.command != "" {
				t.state.Dropped = append(t.state.Dropped, msg.command)
			}
			continue
		}
		kept = append(kept, msg)
	}
	if len(kept) != len(t.queue) {
		m.save(t)
		m.signal()
	}
	t.queue = kept
}

// SwitchDrop is a switch the room sent that mima dropped: packages/protocol RunnerThreadSwitchDropped.
type SwitchDrop struct{ Thread, Command string }

// DroppedSwitches are the dropped switches the room has not been told of, each given once.
func (m *Manager) DroppedSwitches() []SwitchDrop {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []SwitchDrop
	for _, id := range m.ids() {
		t := m.threads[id]
		if len(t.state.Dropped) == 0 {
			continue
		}
		for _, command := range t.state.Dropped {
			all = append(all, SwitchDrop{Thread: id, Command: command})
		}
		t.state.Dropped = nil
		m.save(t)
	}
	return all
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
