package drive

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The trials of MIM-246: each of the six agents meets a simulated limit with its stand-in (never a real plan), the
// limit is confirmed as decision 0115 says for that agent, and the room's switch hands the thread over to another agent
// with MIM-148's handover. Pi's limit needs a rule, and its list is empty today: its trial gives it one, as a later
// provider would; without it nothing is confirmed and nothing switches (TestNoRuleNoPiLimit).
func TestSwitchTrials(t *testing.T) {
	for _, c := range []struct {
		from, to string
		setup    func(t *testing.T) *setup
		start    func(s *setup)
		resets   time.Time
		mode     string
	}{
		{AgentClaude, AgentCodex, newSetup, func(s *setup) { s.m.Start(id, "~/code/api", false, "limit", "default", "ask") }, resetsAt, "ask"},
		{AgentCodex, AgentClaude, newCodexSetup, func(s *setup) { s.startCodex("limit-91-premium", "ask") }, time.Time{}, "ask"},
		{AgentAntigravity, AgentCodex, func(t *testing.T) *setup { return newAgyLimitSetup(t, "exhausted") },
			func(s *setup) { s.start("failing", "accept-edits") }, resetsAt, "ask"},
		{AgentOpenCode, AgentCodex, newOpenCodeSetup, func(s *setup) { s.startOpenCode("limit-go", "ask") }, resetsAt, "ask"},
		{AgentGrok, AgentCodex, newGrokSetup, func(s *setup) { s.startGrok("limit", "ask") }, time.Time{}, "ask"},
		{AgentPi, AgentCodex, func(t *testing.T) *setup { withPiRule(t); return newPiSetup(t) },
			func(s *setup) { s.startPi("limit", "ask") }, resetsAt, "ask"},
	} {
		t.Run(c.from, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_CODEX_READ", "")
			s := c.setup(t)
			c.start(s)
			s.stoppedByLimit(s.waitTurns(id, 1), c.resets)
			s.m.AckLimit(id, s.m.Limits()[0].Rev, "switch")
			var told func() []string
			if c.to == AgentCodex {
				read := withCodex(t, s)
				told = func() []string { return codexInputs(read()) }
			} else {
				record := filepath.Join(t.TempDir(), "claude.jsonl")
				t.Setenv("MIMA_FAKE_CLAUDE", record)
				s.record = record
				told = func() []string {
					var all []string
					for _, line := range s.told() {
						all = append(all, string(line.Params))
					}
					return all
				}
			}
			// The stand-in Claude Code plays what its prompt says: "reply" stands for the room's words there.
			text := switchText
			if c.to == AgentClaude {
				text = "reply"
			}
			s.m.At("").To(c.to).Switching(true).SendOnce(cmdN, id, text, "default", c.mode)
			entries := s.waitTurns(id, 2)
			s.quiet(id)
			changes := agentEntries(entries)
			if len(changes) != 1 || changes[0].Was != c.from || changes[0].Agent != c.to || changes[0].Mode != c.mode {
				t.Fatalf("changes %+v", changes)
			}
			if last := lastTurn(entries); last.Status != StatusDone {
				t.Errorf("the new agent's turn %+v", last)
			}
			if c.to == AgentCodex {
				if inputs := strings.Join(told(), "\n"); !strings.Contains(inputs, "You are taking over this work from "+agentName(c.from)) {
					t.Errorf("no handover in %q", inputs)
				}
			}
			t.Logf("%s: limit confirmed (reset %v), switched to %s in %s", agentName(c.from), c.resets, agentName(c.to), c.mode)
		})
	}
}
