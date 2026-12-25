package drive

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// A message written to join the running turn, and run on its own after all, keeps the settings of that turn, whatever
// runs before it does (MIM-151, decision 0114).

// codexEfforts are the thinking levels of the turns Codex was asked for, in order.
func (s *setup) codexEfforts() string {
	var all []string
	for _, line := range s.told() {
		if line.Method != "turn/start" {
			continue
		}
		var v struct {
			Effort string `json:"effort"`
		}
		_ = json.Unmarshal(line.Params, &v)
		all = append(all, v.Effort)
	}
	return strings.Join(all, " ")
}

// ran checks that the nth prompt is this message's, run on its own with these settings.
func (s *setup) ran(n int, message, model, mode string) {
	s.t.Helper()
	if e := s.waitEntry(KindPrompt, n); e.Message != message || e.Model != model || e.Mode != mode || e.Sent != "" {
		s.t.Errorf("prompt %d: %+v\nwant %s on %s in %s", n, e, message, model, mode)
	}
}

func TestAWaitingMessageRunFirstLendsNothingToTheNext(t *testing.T) {
	s := newCodexSetup(t)
	s.m.At("low").StartAgent(AgentCodex, id, "~/code/api", false, "ask", "gpt-6.2-sol", "ask")
	asked := s.waitEntry(KindApproval, 1)
	s.m.At("medium").SendOnce(msgA, id, "reply first", "gpt-6.3-astra", "accept-all")
	s.m.NowOnce(cmdN, id, msgA)
	// Written with the composer on the waiting message's settings.
	s.m.At("high").SteerOnce(msgB, id, "reply second", "gpt-6.3-astra", "accept-all")
	s.m.Answer(id, asked.ID, false, false)
	s.waitTurns(id, 3)
	s.ran(2, msgA, "gpt-6.3-astra", "accept-all")
	s.ran(3, msgB, "gpt-6.2-sol", "ask")
	if got := s.codexEfforts(); got != "low medium low" {
		t.Errorf("levels %q", got)
	}
}

func TestRulesTightenedBeforeItsTurnLowerAMessageThatWaited(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask", "accept-edits")
	first := s.waitEntry(KindApproval, 1)
	s.m.SendOnce(msgA, id, "ask again", "gpt-6.2-sol", "accept-edits")
	s.m.NowOnce(cmdN, id, msgA)
	s.m.SteerOnce(msgB, id, "reply second", "gpt-6.2-sol", "accept-edits")
	s.m.Answer(id, first.ID, false, false)
	second := s.waitEntry(KindApproval, 2)
	s.m.Rule(id, &Rules{Mode: "ask"})
	s.m.Answer(id, second.ID, false, false)
	s.waitTurns(id, 3)
	s.ran(3, msgB, "gpt-6.2-sol", "ask")
}

// The rules, or the member, change the mode while the message's image downloads: it follows, as a waiting one does.
func TestAMessageOnItsWayFollowsTheModeAsAWaitingOneDoes(t *testing.T) {
	for name, c := range map[string]struct {
		change func(s *setup)
		failed error
	}{
		"the rules tighten": {change: func(s *setup) { s.m.Rule(id, &Rules{Mode: "ask"}) }},
		"the member picks":  {change: func(s *setup) { s.m.Mode(id, "ask") }, failed: errors.New("gone")},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCodexSetup(t)
			release := s.slowImage()
			s.startCodex("paused", "accept-edits")
			s.waitFor(id, KindTool)
			s.m.At("").SteerOnce(msgA, id, "reply later", "gpt-6.2-sol", "accept-edits", png)
			until(s.record + ".downloading")
			c.change(s)
			release(c.failed)
			s.off()
			_ = os.WriteFile(s.record+".end", nil, 0o600)
			entries := s.waitTurns(id, 2)
			s.ran(2, msgA, "gpt-6.2-sol", "ask")
			if last := entries[len(entries)-1]; last.Status != StatusDone {
				t.Errorf("turn %+v", last)
			}
		})
	}
}

// Codex keeps its mode to the turn's end: one written after the member picked another waits in the one picked.
func TestAMessageWrittenAfterAPickWaitsInTheModePicked(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask", "accept-edits")
	asked := s.waitEntry(KindApproval, 1)
	s.m.Mode(id, "ask")
	s.m.SteerOnce(msgA, id, "reply later", "gpt-6.2-sol", "ask")
	s.m.Answer(id, asked.ID, false, false)
	s.waitTurns(id, 2)
	s.ran(2, msgA, "gpt-6.2-sol", "ask")
}
