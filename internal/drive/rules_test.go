package drive

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The team's rules for driven agents (MIM-140, decision 0112): `mima` refuses what they forbid on its own, whatever the
// server let through.

func TestJudge(t *testing.T) {
	var none *Rules
	for _, c := range []struct {
		name        string
		rules       *Rules
		agent, mode string
		runs        string
		allowed     bool
	}{
		{"no rules", none, AgentClaude, "accept-all", "accept-all", true},
		{"empty rules", &Rules{}, AgentGrok, "accept-all", "accept-all", true},
		{"at the limit", &Rules{Mode: "ask"}, AgentClaude, "ask", "ask", true},
		{"under it", &Rules{Mode: "accept-edits"}, AgentClaude, "plan", "plan", true},
		{"above it", &Rules{Mode: "accept-edits"}, AgentClaude, "accept-all", "accept-edits", true},
		{"thread of Claude Code unnamed", &Rules{Mode: "plan"}, "", "ask", "plan", true},
		{"Codex has no Plan", &Rules{Mode: "plan"}, AgentCodex, "ask", "", false},
		{"Pi has no Plan", &Rules{Mode: "plan"}, AgentPi, "ask", "", false},
		{"nor even in it", &Rules{Mode: "plan"}, AgentCodex, "plan", "", false},
		// agy carries its plan out by itself: no mode of its own holds it to less than Accept edits.
		{"Antigravity has no Ask", &Rules{Mode: "ask"}, AgentAntigravity, "accept-edits", "", false},
		{"nor a Plan that writes nothing", &Rules{Mode: "plan"}, AgentAntigravity, "plan", "", false},
		{"its Plan under Accept edits", &Rules{Mode: "accept-edits"}, AgentAntigravity, "plan", "plan", true},
		{"agent listed", &Rules{Agents: []string{AgentCodex}}, AgentCodex, "ask", "ask", true},
		{"agent not listed", &Rules{Agents: []string{AgentCodex}}, AgentClaude, "plan", "", false},
		{"unnamed Claude Code listed", &Rules{Agents: []string{AgentClaude}}, "", "ask", "ask", true},
		{"a newer server's agent", &Rules{Agents: []string{"newer", AgentPi}}, AgentPi, "ask", "ask", true},
		{"a mode this mima doesn't know", &Rules{Mode: "newer"}, AgentClaude, "accept-all", "", false},
	} {
		runs, allowed := c.rules.Judge(c.agent, c.mode)
		if runs != c.runs || allowed != c.allowed {
			t.Errorf("%s: %q %v, want %q %v", c.name, runs, allowed, c.runs, c.allowed)
		}
	}
}

func failedWith(t *testing.T, entries []Entry, reason string) {
	t.Helper()
	last := entries[len(entries)-1]
	if last.Status != StatusFailed || last.Error == nil || *last.Error != reason {
		got := ""
		if last.Error != nil {
			got = *last.Error
		}
		t.Errorf("the turn ended %s %q, want failed %q", last.Status, got, reason)
	}
}

// A start or a message the rules forbid runs nothing, whatever the server let through.
func TestAForbiddenTurnRunsNothing(t *testing.T) {
	for _, c := range []struct {
		rules  Rules
		reason string
	}{
		{Rules{Agents: []string{AgentCodex}}, agentForbidden},
		{Rules{Mode: "ask"}, modeForbidden},
	} {
		s := newSetup(t)
		s.m.At("").Under(&c.rules).StartAgent("", id, "~/code/api", false, "reply", "default", "accept-edits")
		failedWith(t, s.waitTurns(id, 1), c.reason)
		s.m.At("").Under(&c.rules).SendOnce("", id, "reply", "default", "accept-edits")
		failedWith(t, s.waitTurns(id, 2), c.reason)
		if calls := s.calls(); len(calls) != 0 {
			t.Errorf("claude ran: %+v", calls)
		}
	}
}

// Without "Accept everything" allowed, Claude Code is not even given the means to change to it.
func TestTheRulesKeepClaudeFromAcceptingEverything(t *testing.T) {
	s := newSetup(t)
	s.m.At("").Under(&Rules{Mode: "accept-edits"}).StartAgent("", id, "~/code/api", false, "reply", "default", "accept-edits")
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Fatalf("turn %+v", last)
	}
	if args := s.calls()[0].Args; slices.Contains(args, "--allow-dangerously-skip-permissions") {
		t.Errorf("args %q", args)
	}
	// Lifted: it is given them again.
	s.m.At("").SendOnce("", id, "reply", "default", "accept-all")
	s.waitTurns(id, 2)
	args := s.calls()[1].Args
	if os.Geteuid() != 0 && !slices.Contains(args, "--allow-dangerously-skip-permissions") {
		t.Errorf("args %q", args)
	}
}

// The mode is not loosened past the rule during a turn: nothing reaches Claude Code.
func TestAModeTheRulesForbidIsNotTaken(t *testing.T) {
	s := newSetup(t)
	s.m.At("").Under(&Rules{Mode: "ask"}).StartAgent("", id, "~/code/api", false, "ask", "default", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Mode(id, "accept-all")
	s.m.Answer(id, "req-1", false, false)
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != "req-1 deny "+deniedByMember {
		t.Errorf("claude heard %q", got)
	}
}

// Stricter rules lower the running turn at once where the agent can, and the waiting messages follow.
func TestStricterRulesLowerTheRunningTurnAndWhatWaits(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-mode", "default", "accept-all")
	s.waitEntry(KindApproval, 1)
	s.m.Send(id, "reply one", "default", "accept-all")
	s.m.Send(id, "reply two", "default", "plan")
	s.m.Rule(id, &Rules{Mode: "accept-edits"})
	if heard := s.waitEntry(KindText, 1); heard.Text != "mode acceptEdits" {
		t.Errorf("claude heard %q", heard.Text)
	}
	s.m.Answer(id, "req-1", false, false)
	s.waitTurns(id, 3)
	if next := s.waitEntry(KindPrompt, 2); next.Mode != "accept-edits" {
		t.Errorf("the first waiting message runs in %s", next.Mode)
	}
	// One already stricter than the rule keeps its own.
	if next := s.waitEntry(KindPrompt, 3); next.Mode != "plan" {
		t.Errorf("the second waiting message runs in %s", next.Mode)
	}
}

// Rules that come with a message apply to the running turn too.
func TestTheRulesOfAMessageApplyToTheRunningTurn(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "ask-mode", "default", "accept-all")
	s.waitEntry(KindApproval, 1)
	s.m.At("").Under(&Rules{Mode: "ask"}).SendOnce("", id, "reply", "default", "ask")
	if heard := s.waitEntry(KindText, 1); heard.Text != "mode default" {
		t.Errorf("claude heard %q", heard.Text)
	}
	s.m.Answer(id, "req-1", false, false)
	s.waitTurns(id, 2)
}

// An agent no longer allowed: its running turn ends, the waiting messages are dropped, and the thread says why.
func TestAnAgentNoLongerAllowedIsStopped(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	waitFor(t, func() bool { return len(s.calls()) == 1 })
	s.m.SendOnce("2f6a0c1b-9d3e-4f57-8a2b-6c7d8e9f0a1b", id, "reply dropped", "default", "ask")
	s.m.Rule(id, &Rules{Agents: []string{AgentCodex}})
	entries := s.waitTurns(id, 1)
	failedWith(t, entries, agentBarred)
	waitFor(t, s.m.Idle)
	if len(s.calls()) != 1 || strings.Contains(kinds(entries), "text") {
		t.Errorf("a dropped message ran: %d calls, %s", len(s.calls()), kinds(entries))
	}
	// The same message again does not run either.
	s.m.SendOnce("2f6a0c1b-9d3e-4f57-8a2b-6c7d8e9f0a1b", id, "reply dropped", "default", "ask")
	if !s.m.Idle() || len(s.calls()) != 1 {
		t.Error("a dropped message ran when it came again")
	}
}

// Rules for a thread this machine doesn't hold, and for one at rest, change nothing and say nothing.
func TestRulesForNothingRunning(t *testing.T) {
	s := newSetup(t)
	s.m.Rule(otherID, &Rules{Agents: []string{AgentCodex}})
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	entries := s.waitTurns(id, 1)
	s.m.Rule(id, &Rules{Agents: []string{AgentCodex}})
	if got := len(s.m.Pending()); got != len(entries) {
		t.Errorf("%d entries, want %d", got, len(entries))
	}
}

// Where the team allows Plan only, a plan is not approved.
func TestAPlanIsNotApprovedWhereOnlyPlanIsAllowed(t *testing.T) {
	s := newSetup(t)
	s.m.At("").Under(&Rules{Mode: "plan"}).StartAgent("", id, "~/code/api", false, "ask-plan", "default", "plan")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-1", true, false)
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != "req-1 deny "+planOnly {
		t.Errorf("claude heard %q", got)
	}
	if answer := s.waitEntry(KindAnswer, 1); answer.Answer != AnswerDenied {
		t.Errorf("answer %+v", answer)
	}
}

// Approved where the team allows Ask each time, the plan goes ahead in it.
func TestAPlanGoesAheadUnderTheRules(t *testing.T) {
	s := newSetup(t)
	s.m.At("").Under(&Rules{Mode: "ask"}).StartAgent("", id, "~/code/api", false, "ask-plan", "default", "plan")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-1", true, false)
	if got := texts(s.waitTurns(id, 1)); !strings.Contains(got, `"mode":"default"`) {
		t.Errorf("claude heard %q", got)
	}
}

// A turn the watch starts is judged as a message is.
func TestAWatchTurnIsJudged(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.m.mu.Lock()
	th := s.m.threads[id]
	th.state.Watch = &watchState{ID: otherID}
	th.claim = &claimed{step: stepTurnClaim, key: "checks"}
	s.m.mu.Unlock()
	s.m.Allow(id, WatchGo{Watch: otherID, Step: stepTurnClaim, OK: true, Text: "reply", Model: "default", Mode: "ask",
		Rules: &Rules{Agents: []string{AgentCodex}}})
	failedWith(t, s.waitTurns(id, 2), agentForbidden)
	if len(s.calls()) != 1 {
		t.Errorf("claude ran: %d calls", len(s.calls()))
	}
}

// The rules are kept beside the thread, so a daemon that starts again holds them.
func TestTheRulesAreKept(t *testing.T) {
	s := newSetup(t)
	s.m.At("").Under(&Rules{Mode: "ask", Agents: []string{AgentClaude}}).StartAgent("", id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.m.Close()
	s.open()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	rules := s.m.threads[id].state.Rules
	if rules == nil || rules.Mode != "ask" || !slices.Equal(rules.Agents, []string{AgentClaude}) {
		t.Errorf("rules %+v", rules)
	}
}
