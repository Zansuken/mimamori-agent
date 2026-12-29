package drive

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The switch at a usage limit (MIM-246, decision 0115 as amended): MIM-148's change of agent, which the room sends with
// `switch`. Without it, a change of agent is as it was (handover_test.go).

const switchText = "Continue the work."

// switchTo sends the room's switch to agent.
func (s *setup) switchTo(thread, agent, mode string) {
	s.m.At("").To(agent).Switching(true).SendOnce(cmdN, thread, switchText, "default", mode)
}

// stopped starts a thread in its own worktree whose turn meets Claude Code's limit, and leaves work in it.
func stopped(t *testing.T) (*setup, string) {
	t.Helper()
	s := newRepo(t)
	for _, set := range [][2]string{{"user.name", "t"}, {"user.email", "t@t"}, {"commit.gpgsign", "false"}} {
		s.git(s.folder, "config", set[0], set[1])
	}
	s.m.Start(id, "~/code/api", true, "limit", "default", "accept-edits")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	dir := s.m.threads[id].state.Dir
	s.m.mu.Unlock()
	if dir == "" {
		t.Fatal("no worktree")
	}
	s.put(filepath.Join(dir, "work.txt"), "half done\n")
	return s, dir
}

// What the stopped agent changed is committed on the thread's own branch before the new agent reads anything, and the
// new agent takes over with MIM-148's handover.
func TestASwitchCommitsTheWorkThenHandsOver(t *testing.T) {
	s, dir := stopped(t)
	withCodex(t, s)
	s.switchTo(id, AgentCodex, "ask")
	entries := s.waitTurns(id, 2)
	s.quiet(id)
	if changes := agentEntries(entries); len(changes) != 1 || changes[0].Agent != AgentCodex || changes[0].Was != AgentClaude {
		t.Fatalf("changes %+v", changes)
	}
	if subject := s.git(dir, "log", "-1", "--format=%s"); subject != "Claude Code's work so far, before Codex goes on" {
		t.Errorf("commit %q", subject)
	}
	if branch := s.git(dir, "rev-parse", "--abbrev-ref", "HEAD"); branch != treeBranch(id) {
		t.Errorf("committed on %q", branch)
	}
	if files := s.git(dir, "show", "--name-only", "--format=", "HEAD"); files != "work.txt" {
		t.Errorf("committed %q", files)
	}
	// Never pushed: the project's own branch is as it was.
	if subject := s.git(s.folder, "log", "-1", "--format=%s", "dev"); subject != "init" {
		t.Errorf("dev moved: %q", subject)
	}
	s.m.mu.Lock()
	saving := s.m.threads[id].state.SaveWork
	s.m.mu.Unlock()
	if saving != "" {
		t.Errorf("still to save: %q", saving)
	}
}

// A change of agent by hand, with no switch, commits nothing: as before (MIM-148).
func TestAChangeByHandCommitsNothing(t *testing.T) {
	s, dir := stopped(t)
	withCodex(t, s)
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, switchText, "default", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	if status := s.git(dir, "status", "--porcelain"); !strings.Contains(status, "work.txt") {
		t.Errorf("status %q", status)
	}
}

// A thread with no worktree of its own keeps its files where they are: never a commit on the member's own branch.
func TestASwitchOutsideAWorktreeCommitsNothing(t *testing.T) {
	s := newRepo(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "limit", "default", "accept-edits")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.put(filepath.Join(s.folder, "work.txt"), "half done\n")
	s.switchTo(id, AgentCodex, "ask")
	entries := s.waitTurns(id, 2)
	s.quiet(id)
	if len(agentEntries(entries)) != 1 {
		t.Fatalf("entries %+v", entries)
	}
	if subject := s.git(s.folder, "log", "-1", "--format=%s"); subject != "init" {
		t.Errorf("commit %q", subject)
	}
}

// An agent at its own limit on this machine, whose reset is still ahead, can't be switched to; by hand it still can. The
// words say nothing of a limit: whoever the thread is shared with reads them.
func TestASwitchRefusesAnAgentAtItsOwnLimit(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.StartAgent(AgentCodex, otherID, "~/code/api", false, "limit", "default", "ask")
	s.waitTurns(otherID, 1)
	s.quiet(otherID)
	s.m.Start(id, "~/code/api", false, "limit", "default", "accept-edits")
	s.waitTurns(id, 1)
	s.quiet(id)

	s.switchTo(id, AgentCodex, "ask")
	entries := s.waitTurns(id, 2)
	s.quiet(id)
	if len(agentEntries(entries)) != 0 {
		t.Fatalf("changed: %+v", entries)
	}
	failedWith(t, entries, switchCant)
	if strings.Contains(switchCant, "limit") || strings.Contains(switchCant, "reset") {
		t.Errorf("the words tell the limit: %q", switchCant)
	}

	s.m.At("").To(AgentCodex).SendOnce(msgB, id, "reply", "default", "ask")
	if entries := s.waitTurns(id, 3); len(agentEntries(entries)) != 1 {
		t.Errorf("a change by hand was refused: %+v", entries)
	}
}

// A helper switches while its lead works. Its lead hears nothing of the turn that met the limit, then one report: the
// switched turn's, which says it changed agent and never why.
func TestASwitchedHelperTellsItsLeadOnce(t *testing.T) {
	l := newLed(t)
	l.m.Orders(true)
	withCodex(t, l.setup)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	got := l.m.Limits()
	if len(got) != 1 {
		t.Fatalf("limits %+v", got)
	}
	l.m.AckLimit(otherID, got[0].Rev, "switch")
	if r := l.state(id).Results; len(r) != 0 {
		t.Fatalf("the lead was told of the limit: %+v", r)
	}
	l.switchTo(otherID, AgentCodex, "accept-all")
	l.waitTurns(otherID, 2)
	l.until("one result", func() bool { return len(l.state(id).Results) == 1 })
	r := l.state(id).Results[0]
	if r.Agent != AgentCodex || r.Status != StatusDone || !r.Changed {
		t.Fatalf("result %+v", r)
	}
	// The task is the test's own word.
	text := strings.Replace(r.report("fence"), "Task: limit", "", 1)
	if !strings.Contains(text, "It changed agent before this turn.") || strings.Contains(text, "limit") || strings.Contains(text, "reset") {
		t.Errorf("report %q", text)
	}
	if l.state(otherID).Withheld != nil {
		t.Error("still withheld")
	}
	l.m.Stop(id)
}

// With no order, the room's ack says nothing follows: the lead hears of the turn as before. A wait whose resume is
// called off tells it too.
func TestALimitedHelperIsToldOnceNothingFollows(t *testing.T) {
	for _, next := range []string{"", "wait"} {
		t.Run("next "+next, func(t *testing.T) {
			l := newLed(t)
			l.m.Orders(true)
			key := l.works("accept-all")
			l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
			l.waitTurns(otherID, 1)
			l.quiet(otherID)
			l.m.AckLimit(otherID, l.m.Limits()[0].Rev, next)
			if next == "wait" {
				if r := l.state(id).Results; len(r) != 0 {
					t.Fatalf("results %+v", r)
				}
				l.plan(otherID, orderID)
				l.m.ResumeOnce("", otherID, ResumeOrder{Order: orderID, On: false})
			}
			r := l.state(id).Results
			if len(r) != 1 || r[0].Status != StatusFailed || r[0].Error != noResultError || r[0].Changed {
				t.Fatalf("results %+v", r)
			}
			l.m.Stop(id)
		})
	}
}

// limitedHelper is a lead whose helper met Claude Code's limit, with the member's order of agents on as the room said,
// and the room's ack said.
func limitedHelper(t *testing.T, next string) *led {
	t.Helper()
	l := newLed(t)
	l.m.Orders(true)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	l.m.AckLimit(otherID, l.m.Limits()[0].Rev, next)
	if r := l.state(id).Results; len(r) != 0 {
		t.Fatalf("the lead was told before what follows: %+v", r)
	}
	return l
}

func toldOnce(t *testing.T, l *led) {
	t.Helper()
	l.until("one result", func() bool { return len(l.state(id).Results) == 1 })
	if r := l.state(id).Results[0]; r.Status != StatusFailed || r.Changed {
		t.Errorf("result %+v", r)
	}
	if l.state(otherID).Withheld != nil {
		t.Error("still withheld")
	}
}

// A switch the machine refuses (here, the agent is at its own limit by now) gives the lead the result it held back.
func TestARefusedSwitchTellsTheLead(t *testing.T) {
	l := limitedHelper(t, "switch")
	withCodex(t, l.setup)
	l.m.StartAgent(AgentCodex, thirdID, "~/code/api", false, "limit", "default", "ask")
	l.waitTurns(thirdID, 1)
	l.quiet(thirdID)
	l.switchTo(otherID, AgentCodex, "accept-all")
	toldOnce(t, l)
	l.m.Stop(id)
}

// A wait the room never ordered (it could not plan the resume, or the machine was away), or a switch it never sent:
// after a while with no turn and no resume planned, the lead is told. A planned resume keeps it waiting.
func TestAWaitNeverOrderedTellsTheLeadInTheEnd(t *testing.T) {
	l := limitedHelper(t, "wait")
	l.later(withholdMost - time.Second)
	l.m.LookHelpers()
	if r := l.state(id).Results; len(r) != 0 {
		t.Fatalf("told too soon: %+v", r)
	}
	l.plan(otherID, orderID)
	l.later(2 * time.Second)
	l.m.LookHelpers()
	if r := l.state(id).Results; len(r) != 0 {
		t.Fatalf("told while a resume is planned: %+v", r)
	}
	l.m.ResumeOnce("", otherID, ResumeOrder{Order: orderID, On: false})
	toldOnce(t, l)
	l.m.Stop(id)

	never := limitedHelper(t, "switch")
	never.later(withholdMost + time.Second)
	never.m.LookHelpers()
	toldOnce(t, never)
	never.m.Stop(id)
}

// With no order of agents, or before the room said (offline after a restart), the lead hears of the limit at once, as
// before MIM-246.
func TestWithNoOrderTheLeadIsToldAtOnce(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "limit", "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	toldOnce(t, l)
	l.m.Stop(id)
}

// A switch never goes back to an agent this very thread left at its limit while that limit holds: Claude Code out for
// hours, Codex takes over and ends a turn well, then a switch back to Claude Code is refused.
func TestASwitchNeverGoesBackToAnAgentThisThreadLeftAtItsLimit(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "limit", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.switchTo(id, AgentCodex, "ask")
	if entries := s.waitTurns(id, 2); lastTurn(entries).Status != StatusDone {
		t.Fatalf("entries %+v", entries)
	}
	s.quiet(id)
	s.m.At("").To(AgentClaude).Switching(true).SendOnce(msgB, id, "reply", "default", "ask")
	entries := s.waitTurns(id, 3)
	s.quiet(id)
	if changes := agentEntries(entries); len(changes) != 1 {
		t.Fatalf("changed back: %+v", changes)
	}
	failedWith(t, entries, switchCant)
	// Once its reset passed, it may.
	s.at(resetsAt.Add(time.Minute))
	s.m.At("").To(AgentClaude).Switching(true).SendOnce(msgA, id, "reply", "default", "ask")
	if entries := s.waitTurns(id, 4); len(agentEntries(entries)) != 2 {
		t.Errorf("entries %+v", entries)
	}
}

// A switch that came while the owner's own turn ran is dropped when that turn ends well: nothing to go on from.
func TestASwitchQueuedBehindATurnThatEndsWellIsDropped(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.until("busy", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return s.m.threads[id] != nil && s.m.threads[id].busy
	})
	s.switchTo(id, AgentCodex, "ask")
	entries := s.waitTurns(id, 1)
	s.quiet(id)
	if len(agentEntries(entries)) != 0 || kinds(entries) != "prompt,turn" {
		t.Errorf("entries %+v", entries)
	}
	s.m.mu.Lock()
	queued := len(s.m.threads[id].queue)
	s.m.mu.Unlock()
	if queued != 0 {
		t.Errorf("still queued: %d", queued)
	}
	// The room is told, once: its owner's page no longer says the switch happened.
	if got := s.m.DroppedSwitches(); len(got) != 1 || got[0] != (SwitchDrop{Thread: id, Command: cmdN}) {
		t.Errorf("dropped %+v", got)
	}
	if got := s.m.DroppedSwitches(); len(got) != 0 {
		t.Errorf("told again: %+v", got)
	}
}

// A switch that runs, and a switch refused, are no drop: the room learns of those from the thread's entries.
func TestOnlyADroppedSwitchIsSaidDropped(t *testing.T) {
	s, _ := stopped(t)
	withCodex(t, s)
	s.switchTo(id, AgentCodex, "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	if got := s.m.DroppedSwitches(); len(got) != 0 {
		t.Errorf("dropped %+v", got)
	}
}
