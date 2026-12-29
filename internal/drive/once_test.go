package drive

import (
	"testing"
	"time"
)

const (
	commandOne = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"
	commandTwo = "a1c5a7de-6f3b-4d53-8a0f-0b9a3f1f2c22"
)

// settled waits until no turn runs, then counts the thread's turns.
func (s *setup) settled(thread string) int {
	s.t.Helper()
	waitFor(s.t, s.m.Idle)
	turns := 0
	for _, e := range s.m.Pending() {
		if e.Thread == thread && e.Entry.Kind == KindTurn {
			turns++
		}
	}
	return turns
}

// A message that comes twice runs once, also after a restart of the daemon (MIM-84, decision 0086).
func TestAMessageDeliveredTwiceRunsOnce(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow one", "default", "plan")
	// Waiting in the queue, then taken from it.
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	s.waitTurns(id, 2)
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	if turns := s.settled(id); turns != 2 {
		t.Fatalf("%d turns", turns)
	}
	// Begun at once.
	s.m.SendOnce(commandTwo, id, "slow three", "default", "plan")
	s.waitTurns(id, 3)
	s.m.Close()
	s.open()
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	s.m.SendOnce(commandTwo, id, "slow three", "default", "plan")
	if turns := s.settled(id); turns != 3 {
		t.Errorf("%d turns after a restart", turns)
	}
	if calls := len(s.calls()); calls != 3 {
		t.Errorf("claude ran %d times", calls)
	}
}

// A message the daemon held in its queue when it died never ran, and does not run by itself when it comes again: it is
// unsent until its owner has it sent (decision 0130, waiting_test.go).
func TestAQueuedMessageLostWithTheDaemonIsUnsentWhenItComesAgain(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "plan")
	waitFor(t, func() bool { return len(s.calls()) == 1 })
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	s.m.Close()
	s.open()
	s.m.SendOnce(commandOne, id, "slow two", "default", "plan")
	s.quiet(id)
	if got := s.m.Queue(id); len(got.Unsent) != 1 || got.Unsent[0].ID != commandOne || len(s.calls()) != 1 {
		t.Fatalf("unsent %+v, calls %+v", got, s.calls())
	}
	s.m.At("").UnsentOnce(commandTwo, id, commandOne, true)
	s.waitTurns(id, 2)
	if calls := s.calls(); len(calls) != 2 || calls[1].Text != "slow two" {
		t.Errorf("calls %+v", calls)
	}
}

// A stop that comes again ends nothing, and neither it nor a message it dropped comes back to life.
func TestAStopDeliveredTwiceStopsOnce(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "plan")
	waitFor(t, func() bool { return len(s.calls()) == 1 })
	s.m.SendOnce(commandOne, id, "reply dropped", "default", "plan")
	s.m.StopOnce(commandTwo, id)
	s.waitTurns(id, 1)
	s.m.SendOnce(commandOne, id, "reply dropped", "default", "plan")
	s.m.Send(id, "slow one", "default", "plan")
	s.m.StopOnce(commandTwo, id)
	entries := s.waitTurns(id, 2)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	s.m.Close()
	s.open()
	s.m.StopOnce(commandTwo, id)
	if turns := s.settled(id); turns != 2 {
		t.Errorf("%d turns", turns)
	}
}

// A message sent after a stop, while the stopped turn still ends, was accepted: it runs.
func TestAMessageSentWhileStoppingRuns(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "plan")
	waitFor(t, func() bool { return len(s.calls()) == 1 })
	s.m.Stop(id)
	s.m.Send(id, "slow one", "default", "plan")
	entries := s.waitTurns(id, 2)
	if got := kinds(entries); got != "prompt,turn,prompt,turn" {
		t.Fatalf("kinds %s", got)
	}
	if entries[1].Status != StatusStopped || entries[3].Status != StatusDone {
		t.Errorf("turns %+v %+v", entries[1], entries[3])
	}
}

func TestHandledIsBounded(t *testing.T) {
	th := &thread{}
	for range maxHandled + 5 {
		th.take(time.Now().String())
	}
	th.take(commandOne)
	if len(th.state.Handled) != maxHandled || !th.handled(commandOne) || th.handled("") {
		t.Errorf("%d kept", len(th.state.Handled))
	}
}
