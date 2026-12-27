package drive

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The team's rules may get stricter while a turn is made ready. It is judged again where its agent is launched and where
// its prompt is sent (decision 0112): it runs in the mode they leave, or not at all.

// holdHere stops a fake agent before it reads a thing, until the test lets it go.
func holdHere(hold string) {
	_ = os.WriteFile(hold+".here", nil, 0o600)
	for range 1000 {
		if _, err := os.Stat(hold + ".go"); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type ruledAgent struct {
	name  string
	setup func(*testing.T) *setup
	find  func(*Options) *func() (string, error)
	start func(s *setup, prompt, mode string)
	// server is an agent launched first and prompted later: rules may come between the two.
	server bool
	// limit is the rule's loosest mode, from the mode the turn was asked in, and heard says the agent was told what is
	// left of it.
	// An agent the limit leaves no mode has no heard: it runs nothing.
	limit, from string
	heard       func(s *setup) bool
}

// recorded is what a fake agent wrote down: what it was told, or with ".env" what it was started with.
func (s *setup) recorded(suffix string) string {
	raw, _ := os.ReadFile(s.record + suffix)
	return string(raw)
}

func ruledAgents() []ruledAgent {
	return []ruledAgent{
		{AgentClaude, newSetup, func(o *Options) *func() (string, error) { return &o.Claude },
			func(s *setup, prompt, mode string) {
				s.m.StartAgent("", id, "~/code/api", false, prompt, "default", mode)
			},
			false, "accept-edits", "accept-all",
			func(s *setup) bool {
				args := strings.Join(s.calls()[0].Args, " ")
				return strings.Contains(args, "--permission-mode acceptEdits") && !strings.Contains(args, "skip-permissions")
			}},
		{AgentCodex, newCodexSetup, func(o *Options) *func() (string, error) { return &o.Codex },
			(*setup).startCodex, true, "ask", "accept-all",
			// The last thread it opened is the one its turn runs in.
			func(s *setup) bool {
				var opened string
				for _, line := range s.told() {
					if line.Method == "thread/start" {
						opened = string(line.Params)
					}
				}
				// Permissions of its own, with nothing in them it may write (decision 0121).
				return strings.Contains(opened, `"approvalPolicy":"on-request"`) && strings.Contains(opened, `"permissions":"mima-`) &&
					!strings.Contains(opened, `"write"`)
			}},
		{AgentAntigravity, newAgySetup, func(o *Options) *func() (string, error) { return &o.Antigravity },
			(*setup).start, true, "ask", "accept-edits", nil},
		// Pi asks `mima` for each call: the request the test answers is what shows the mode.
		{AgentPi, newPiSetup, func(o *Options) *func() (string, error) { return &o.Pi },
			(*setup).startPi, false, "ask", "accept-all",
			func(*setup) bool { return true }},
		{AgentOpenCode, newOpenCodeSetup, func(o *Options) *func() (string, error) { return &o.OpenCode },
			(*setup).startOpenCode, true, "plan", "accept-all",
			func(s *setup) bool {
				_, _, _, content, _ := s.sentEnv()
				for _, agent := range content.Agent {
					if strings.Contains(string(agent.Permission), `"*":"deny"`) {
						return true
					}
				}
				return false
			}},
		{AgentGrok, newGrokSetup, func(o *Options) *func() (string, error) { return &o.Grok },
			(*setup).startGrok, true, "ask", "accept-all",
			func(s *setup) bool { return strings.Contains(s.recorded(".env"), `\"mode\":\"ask\"`) }},
	}
}

// tighten arranges for the rules to come when the agent is looked for: after the turn was judged, before it is launched.
func tighten(s *setup, agent ruledAgent, rules *Rules) {
	find := agent.find(&s.m.opts)
	inner := *find
	var once sync.Once
	*find = func() (string, error) {
		once.Do(func() { s.m.Rule(id, rules) })
		return inner()
	}
}

// endsAsking approves what the fake asks until its turn ends.
func (s *setup) endsAsking() []Entry {
	s.t.Helper()
	answered := map[string]bool{}
	deadline := time.Now().Add(15 * time.Second)
	for {
		entries := s.m.Pending()
		for _, e := range entries {
			if e.Entry.Kind == KindTurn {
				return s.waitTurns(id, 1)
			}
			if e.Entry.Kind == KindApproval && !answered[e.Entry.ID] {
				answered[e.Entry.ID] = true
				s.m.Answer(id, e.Entry.ID, true, false)
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the turn did not end: %+v", entries)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ranAsRuled says the turn ran once, in the mode the rules left.
func ranAsRuled(s *setup, agent ruledAgent, entries []Entry) {
	s.t.Helper()
	if last := lastOf(entries); last.Status != StatusDone {
		reason := ""
		if last.Error != nil {
			reason = *last.Error
		}
		s.t.Fatalf("turn %s %q: %s", last.Status, reason, kinds(entries))
	}
	if !agent.heard(s) {
		s.t.Errorf("it was not told the lowered mode: %s %s", s.recorded(""), s.recorded(".env"))
	}
	if agent.name != AgentClaude {
		if n := strings.Count(s.recorded(""), "reply please"); n != 1 {
			s.t.Errorf("the prompt was sent %d times", n)
		}
	}
}

// ranNothing says nothing was asked of the agent.
func ranNothing(s *setup, entries []Entry) {
	s.t.Helper()
	failedWith(s.t, entries, agentBarred)
	if got := kinds(entries); got != "prompt,turn" {
		s.t.Errorf("kinds %s", got)
	}
	if told := s.recorded(""); strings.Contains(told, "reply please") {
		s.t.Errorf("the agent was prompted: %s", told)
	}
}

func TestRulesThatTightenBeforeTheLaunch(t *testing.T) {
	for _, agent := range ruledAgents() {
		t.Run(agent.name+" lowered", func(t *testing.T) {
			s := agent.setup(t)
			tighten(s, agent, &Rules{Mode: agent.limit})
			agent.start(s, "reply please", agent.from)
			if agent.heard == nil {
				ranNothing(s, s.waitTurns(id, 1))
				return
			}
			ranAsRuled(s, agent, s.endsAsking())
		})
		t.Run(agent.name+" barred", func(t *testing.T) {
			s := agent.setup(t)
			tighten(s, agent, &Rules{Agents: []string{"another"}})
			agent.start(s, "reply please", agent.from)
			ranNothing(s, s.waitTurns(id, 1))
		})
	}
}

// An agent that is a server is launched before it is prompted: rules that come between the two hold as well.
func TestRulesThatTightenBeforeThePrompt(t *testing.T) {
	for _, agent := range ruledAgents() {
		if !agent.server {
			continue
		}
		for _, c := range []struct {
			name    string
			rules   Rules
			refused bool
		}{
			{"lowered", Rules{Mode: agent.limit}, agent.heard == nil},
			{"barred", Rules{Agents: []string{"another"}}, true},
		} {
			t.Run(agent.name+" "+c.name, func(t *testing.T) {
				s := agent.setup(t)
				hold := s.home + "/hold"
				t.Setenv("MIMA_FAKE_HOLD", hold)
				agent.start(s, "reply please", agent.from)
				waitFor(t, func() bool { _, err := os.Stat(hold + ".here"); return err == nil })
				s.m.Rule(id, &c.rules)
				if err := os.WriteFile(hold+".go", nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if c.refused {
					ranNothing(s, s.waitTurns(id, 1))
					return
				}
				ranAsRuled(s, agent, s.endsAsking())
			})
		}
	}
}
