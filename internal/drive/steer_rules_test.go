package drive

import (
	"strings"
	"testing"
	"time"
)

// A message sent into the running turn follows the team's rules (MIM-151, decisions 0112 and 0114).

// One written in a mode the team forbids never joins the turn: it waits, and runs no looser than the rules.
func TestAMessageInAForbiddenModeIsNotSentIntoTheTurn(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("steered first")
	under := s.m.At("").Under(&Rules{Mode: "ask"})
	under.SteerOnce(msgA, thread, "reply later", "opus", "accept-all")
	under.SteerOnce(msgB, thread, "right", "opus", "ask")
	entries := s.waitTurns(thread, 2)
	want := "prompt(steered first) tool tool-result prompt:during(right) text turn:done prompt(reply later) "
	if got := shape(entries); !strings.HasPrefix(got, want) {
		t.Fatalf("entries %s\nwant %s…", got, want)
	}
	if later := s.waitEntry(KindPrompt, 3); later.Text != "reply later" || later.Mode != "ask" {
		t.Errorf("ran %+v", later)
	}
}

// Sending a waiting message now with rules that bar the agent ends the turn and drops it, as any order does.
func TestSendNowOfABarredAgentSendsNothing(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("waits")
	s.m.SendOnce(msgA, thread, "queued", "sonnet", "ask")
	s.m.At("").Under(&Rules{Agents: []string{AgentCodex}}).NowOnce(cmdN, thread, msgA)
	entries := s.waitTurns(thread, 1)
	failedWith(t, entries, agentBarred)
	waitFor(t, s.m.Idle)
	if got := shape(s.waitTurns(thread, 1)); strings.Contains(got, "queued") {
		t.Errorf("the dropped message is in the thread: %s", got)
	}
}

// Codex keeps the mode its turn started in: a turn looser than the team now allows is fed nothing more.
func TestATurnInAForbiddenModeIsSentNothing(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("steered", "accept-edits")
	s.waitFor(id, KindTool)
	s.m.Rule(id, &Rules{Mode: "ask"})
	s.m.At("").Under(&Rules{Mode: "ask"}).SteerOnce(msgA, id, "not that", "default", "ask")
	time.Sleep(300 * time.Millisecond)
	s.m.Stop(id)
	if got := shape(s.waitTurns(id, 1)); strings.Contains(got, "not that") {
		t.Errorf("sent into a turn the rules forbid: %s", got)
	}
}

// What waited for the end of that turn then runs in the mode the rules leave.
func TestAMessageThatWaitedRunsInTheModeTheRulesLeave(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask", "accept-edits")
	asked := s.waitEntry(KindApproval, 1)
	s.m.SteerOnce(msgA, id, "not that", "default", "ask")
	s.m.Rule(id, &Rules{Mode: "ask"})
	s.m.Answer(id, asked.ID, false, false)
	entries := s.waitTurns(id, 2)
	if next := s.waitEntry(KindPrompt, 2); next.Text != "not that" || next.Mode != "ask" || next.Message != msgA {
		t.Errorf("ran %+v", next)
	}
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
}
