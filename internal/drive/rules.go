package drive

import (
	"errors"
	"slices"
)

// The team's rules for driven agents (MIM-140, decision 0112): the loosest mode allowed and the agents allowed. The
// server refuses what they forbid and gives them with each start, message and turn of a watch; `mima` refuses it too.
// Judge is the one place that says what they make of a turn: every caller goes through it.

// MaxRuleAgents is the most agents a team's list names (packages/protocol TeamRules).
const MaxRuleAgents = 20

// Rules are a team's, as they are sent. A rule left out is no limit.
type Rules struct {
	Mode   string   `json:"mode,omitempty"`
	Agents []string `json:"agents,omitempty"`
	// NoHelpers says that no agent may start helpers (MIM-238), sent as `helpers: false`.
	NoHelpers bool `json:"noHelpers,omitempty"`
}

// helpersOff says the team allows no helper: a lead's requests are refused, those at work go on (decision 0112).
func (r *Rules) helpersOff() bool { return r != nil && r.NoHelpers }

// modeOrder is the modes from the strictest to the loosest.
var modeOrder = []string{"plan", "ask", "accept-edits", "accept-all"}

// agentModes are the modes each agent is driven in (apps/app shared/thread-agents MODES).
var agentModes = map[string][]string{
	AgentClaude:      modeOrder,
	AgentCodex:       {"ask", "accept-edits", "accept-all"},
	AgentAntigravity: {"plan", "accept-edits"},
	AgentPi:          piModes,
	AgentOpenCode:    modeOrder,
	AgentGrok:        modeOrder,
}

// modeRank is where a mode of an agent stands in that order. agy carries its plan out by itself, in the same turn: its
// Plan mode holds a thread to no less than Accept edits does. -1: a mode this mima doesn't know.
func modeRank(agent, mode string) int {
	if agent == AgentAntigravity && mode == "plan" {
		mode = "accept-edits"
	}
	return slices.Index(modeOrder, mode)
}

// Judge says what the rules make of a turn of agent ("" is Claude Code) in mode: the mode it may run in, which is mode
// unless that one is looser than the team allows, then the loosest one the agent has under the limit. Not allowed when
// the team doesn't allow the agent, or allows none of its modes.
func (r *Rules) Judge(agent, mode string) (runs string, allowed bool) {
	if r == nil {
		return mode, true
	}
	if agent == "" {
		agent = AgentClaude
	}
	if len(r.Agents) > 0 && !slices.Contains(r.Agents, agent) {
		return "", false
	}
	if r.Mode == "" {
		return mode, true
	}
	// The loosest mode the agent has under the limit: none, and it runs nothing. A limit this mima doesn't know allows
	// nothing.
	limit := slices.Index(modeOrder, r.Mode)
	loosest := ""
	for _, one := range modeOrder {
		if at := modeRank(agent, one); at <= limit && slices.Contains(agentModes[agent], one) {
			loosest = one
		}
	}
	if loosest == "" {
		return "", false
	}
	if at := modeRank(agent, mode); at >= 0 && at <= limit {
		return mode, true
	}
	return loosest, true
}

// refusal is why a turn may not run under the rules, "" when it may.
func (r *Rules) refusal(agent, mode string) string {
	switch runs, allowed := r.Judge(agent, mode); {
	case !allowed:
		return agentForbidden
	case runs != mode:
		return modeForbidden
	}
	return ""
}

// lowered is mode under the rules: itself when nothing lower exists for the agent, which then runs no turn anyway.
// allows says the team lets agent run at all (decision 0112).
func (r *Rules) allows(agent string) bool {
	return r == nil || len(r.Agents) == 0 || slices.Contains(r.Agents, agent)
}

func (r *Rules) lowered(agent, mode string) string {
	if runs, allowed := r.Judge(agent, mode); allowed {
		return runs
	}
	return mode
}

const (
	agentForbidden = "Your team doesn't allow this agent, so your message didn't run."
	modeForbidden  = "Your team doesn't allow this mode, so your message didn't run."
	agentBarred    = "Your team no longer allows this agent in its projects. The turn was ended and waiting messages were dropped."
	planOnly       = "The member's team only allows Plan mode, so this plan can't be carried out. End your turn."
)

// statusOutruled is a driver's own end for a turn the rules outran while it was made ready: nothing was asked of the
// agent, and the manager makes it ready again (turn). errOutruled says the same from a driver's conversation.
const statusOutruled = "outruled"

var errOutruled = errors.New("the team's rules changed")

// outruled says the rules no longer allow the mode a turn was made ready in. It is asked as the agent's process is
// launched, and again as its prompt is sent where that comes later. Called with the lock held.
func (t *thread) outruled(mode string) bool { return t.state.Rules.refusal(t.state.Agent, mode) != "" }

// Under is the starts and messages that come with a team's rules, nil for none.
func (t Turns) Under(rules *Rules) Turns {
	t.rules = rules
	return t
}

// Rule takes the team's rules for a thread, as they are now: nil or empty ones lift those it had. A thread this machine
// doesn't hold has nothing to rule.
func (m *Manager) Rule(id string, rules *Rules) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.closing {
		return
	}
	m.rule(t, rules)
	m.save(t)
}

// rule keeps the thread's rules and applies them to what runs and waits. An agent they no longer allow: the running turn
// ends and the waiting messages are dropped. A looser mode than they allow is lowered, at once for the running turn
// where the agent can (driver.mode), else it ends as it started. Called with the lock held.
func (m *Manager) rule(t *thread, rules *Rules) {
	rules = m.ruled(t, rules)
	t.state.Rules = rules
	agent := t.state.Agent
	_, allowed := rules.Judge(agent, t.mode)
	if !allowed {
		m.forgetResume(t)
	}
	if t.busy && !allowed {
		m.unwatch(t)
		t.barred = true
		m.stop(t)
		return
	}
	// Each waiting message keeps its own mode, or the one under the limit: driver.mode would give them all the same.
	waiting := t.waiting()
	modes := make([]string, len(waiting))
	plan := false
	for i, msg := range waiting {
		modes[i] = rules.lowered(agent, msg.mode)
		plan = plan || (modes[i] == "plan" && msg.mode != "plan")
	}
	if t.busy {
		if lowered := rules.lowered(agent, t.mode); lowered != t.mode {
			plan = plan || lowered == "plan"
			if t.cmd != nil {
				m.driver(t).mode(t, lowered)
			}
			if !t.prompting {
				// Nothing was asked of the agent yet: it is prompted lowered.
				t.mode = lowered
			}
		}
	}
	for i, msg := range waiting {
		msg.mode = modes[i]
	}
	if plan {
		// A watch can't be on in Plan (MIM-137).
		m.unwatch(t)
	}
	if t.busy {
		m.tighten(t)
	}
}
