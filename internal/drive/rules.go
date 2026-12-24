package drive

import "slices"

// The team's rules for driven agents (MIM-140, decision 0112): the loosest mode allowed and the agents allowed. The
// server refuses what they forbid and gives them with each start, message and turn of a watch; `mima` refuses it too.
// Judge is the one place that says what they make of a turn: every caller goes through it.

// MaxRuleAgents is the most agents a team's list names (packages/protocol TeamRules).
const MaxRuleAgents = 20

// Rules are a team's, as they are sent. A rule left out is no limit.
type Rules struct {
	Mode   string   `json:"mode,omitempty"`
	Agents []string `json:"agents,omitempty"`
}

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
	for i := 0; i <= limit; i++ {
		if slices.Contains(agentModes[agent], modeOrder[i]) {
			loosest = modeOrder[i]
		}
	}
	if loosest == "" {
		return "", false
	}
	if at := slices.Index(modeOrder, mode); at >= 0 && at <= limit {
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
	t.state.Rules = rules
	agent := t.state.Agent
	if _, allowed := rules.Judge(agent, t.mode); t.busy && !allowed {
		m.unwatch(t)
		t.barred = true
		m.stop(t)
		return
	}
	// Each waiting message keeps its own mode, or the one under the limit: driver.mode would give them all the same.
	waiting := make([]string, len(t.queue))
	plan := false
	for i, msg := range t.queue {
		waiting[i] = rules.lowered(agent, msg.mode)
		plan = plan || (waiting[i] == "plan" && msg.mode != "plan")
	}
	if t.busy {
		if lowered := rules.lowered(agent, t.mode); lowered != t.mode {
			plan = plan || lowered == "plan"
			if t.cmd == nil {
				// Not started yet: it starts lowered.
				t.mode = lowered
			} else {
				m.driver(t).mode(t, lowered)
			}
		}
	}
	for i := range t.queue {
		t.queue[i].mode = waiting[i]
	}
	if plan {
		// A watch can't be on in Plan (MIM-137).
		m.unwatch(t)
	}
}
