package drive

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

const (
	cmdUnsentSend   = "3c9e1a47-5b02-4d86-8e1f-7a4d2c6b9e30"
	cmdUnsentRemove = "8d2f6b10-4a73-4c95-b0e8-1f5a9c3d7e42"
)

func queued(report []QueueEntry) []string {
	var out []string
	for _, e := range report {
		out = append(out, e.ID+" "+e.Text)
	}
	return out
}

// What waits is told to its owner in order, and leaves the list as its turn starts. The same id sent again queues it once.
func TestWhatWaitsIsToldInOrder(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.At("").SendOnce(msgA, id, "slow first", "default", "ask")
	s.m.At("").SendOnce(msgB, id, "slow second", "default", "ask")
	s.m.At("").SendOnce(msgA, id, "slow first", "default", "ask")
	got := s.m.Queue(id)
	if want := []string{msgA + " slow first", msgB + " slow second"}; !slices.Equal(queued(got.Waiting), want) || len(got.Unsent) != 0 {
		t.Fatalf("waiting %q, want %q (%+v)", queued(got.Waiting), want, got)
	}
	s.m.Stop(id)
	if got := s.m.Queue(id); len(got.Waiting) != 0 {
		t.Errorf("a stop leaves %+v", got)
	}
	if got := s.m.Queue("not-a-thread"); len(got.Waiting)+len(got.Unsent) != 0 {
		t.Errorf("a thread nobody knows has %+v", got)
	}
}

// A restart runs none of what waited: it is unsent, whoever sends it again, until its owner says so, and then once.
func TestWhatWaitedAcrossARestartIsUnsentAndRunsOnlyOnOrder(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.At("").SendOnce(msgA, id, "slow first", "default", "ask")
	s.m.At("").SendOnce(msgB, id, "slow second", "default", "ask")
	s.m.Close()
	s.open()
	s.quiet(id)
	got := s.m.Queue(id)
	if want := []string{msgA + " slow first", msgB + " slow second"}; !slices.Equal(queued(got.Unsent), want) || len(got.Waiting) != 0 {
		t.Fatalf("unsent %q, waiting %q, want %q", queued(got.Unsent), queued(got.Waiting), want)
	}
	// Sent again by a page, by a reload, by a command the room repeats: nothing runs, and nothing is queued twice.
	for range 3 {
		s.m.At("").SendOnce(msgA, id, "slow first", "default", "ask")
		s.m.At("").SendOnce(msgB, id, "slow second", "default", "ask")
	}
	time.Sleep(300 * time.Millisecond)
	s.quiet(id)
	if n := len(s.calls()); n != 1 {
		t.Fatalf("%d runs, the restart ran something by itself", n)
	}
	if got := s.m.Queue(id); len(got.Unsent) != 2 || len(got.Waiting) != 0 {
		t.Fatalf("after sending again: %+v", got)
	}
	// Still unsent after another restart: it was written.
	s.m.Close()
	s.open()
	s.quiet(id)
	if got := s.m.Queue(id); len(got.Unsent) != 2 {
		t.Fatalf("after a second restart: %+v", got)
	}
	// Send one, and remove the other.
	s.m.At("").UnsentOnce(cmdUnsentSend, id, msgA, true)
	s.m.At("").UnsentOnce(cmdUnsentSend, id, msgA, true)
	s.m.At("").UnsentOnce(cmdUnsentRemove, id, msgB, false)
	s.waitTurns(id, 2)
	s.quiet(id)
	// Whatever comes again now runs nothing: the first one has run, the second was removed.
	s.m.At("").SendOnce(msgA, id, "slow first", "default", "ask")
	s.m.At("").SendOnce(msgB, id, "slow second", "default", "ask")
	s.m.At("").UnsentOnce(otherID, id, msgB, true)
	time.Sleep(300 * time.Millisecond)
	s.quiet(id)
	if got := s.m.Queue(id); len(got.Unsent) != 0 || len(got.Waiting) != 0 {
		t.Errorf("left: %+v", got)
	}
	var texts []string
	for _, e := range s.m.Pending() {
		if e.Thread == id && e.Entry.Kind == KindPrompt {
			texts = append(texts, e.Entry.Text)
		}
	}
	if want := []string{"sleep", "slow first"}; !slices.Equal(texts, want) {
		t.Errorf("prompts %q, want %q", texts, want)
	}
	if n := len(s.calls()); n != 2 {
		t.Errorf("%d runs, want 2", n)
	}
}

// The queue is on disk with its owner's own words only: what a lead or the watch wrote is not told, and an attachment is
// told as a count.
func TestOnlyTheOwnersWordsAreTold(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.mu.Lock()
	t0 := s.m.threads[id]
	t0.queue = append(t0.queue,
		message{command: msgA, text: "mine", images: []Image{{ID: msgB, Type: "image/png"}}},
		message{command: msgB, text: "lead's", from: "lead"},
		message{command: cmdN, text: "watch", watch: true},
	)
	s.m.mu.Unlock()
	got := s.m.Queue(id)
	if len(got.Waiting) != 1 || got.Waiting[0].Text != "mine" || got.Waiting[0].Attachments != 1 {
		t.Errorf("told %+v", got)
	}
	s.m.Stop(id)
}

// One more than the contract's 100 would have the room close the machine's channel: only 100 are told.
func TestAtMostAHundredAreTold(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.mu.Lock()
	t0 := s.m.threads[id]
	for i := range 101 {
		t0.queue = append(t0.queue, message{command: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), text: "w"})
		t0.state.Unsent = append(t0.state.Unsent, parked{Command: fmt.Sprintf("10000000-0000-4000-8000-%012d", i), Text: "u"})
	}
	s.m.mu.Unlock()
	if got := s.m.Queue(id); len(got.Waiting) != 100 || len(got.Unsent) != 100 {
		t.Errorf("%d waiting, %d unsent", len(got.Waiting), len(got.Unsent))
	}
	s.m.Stop(id)
}

// A message taken out of the queue to go into the turn, and not given to the agent yet, is on disk: a crash then leaves
// it unsent rather than lost.
func TestAMessageGoingIntoTheTurnSurvivesACrash(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.mu.Lock()
	t0 := s.m.threads[id]
	t0.sending = append(t0.sending, &steering{msg: message{command: msgA, text: "going in", now: 1}})
	s.m.save(t0)
	s.m.mu.Unlock()
	if got := s.m.Queue(id); len(got.Waiting) != 1 || got.Waiting[0].ID != msgA || !got.Waiting[0].Now {
		t.Errorf("told %+v", got)
	}
	s.m.Close()
	s.open()
	s.quiet(id)
	got := s.m.Queue(id)
	if len(got.Unsent) != 1 || got.Unsent[0].ID != msgA || !got.Unsent[0].Now || len(s.calls()) != 1 {
		t.Errorf("after the crash: %+v, %d runs", got, len(s.calls()))
	}
}

// What a restart cannot show any more is still taken: it comes again and runs nothing.
func TestWhatIsTrimmedIsStillTaken(t *testing.T) {
	th := &thread{}
	for i := range maxUnsent + 3 {
		th.state.Waiting = append(th.state.Waiting, parked{Command: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Text: "w"})
	}
	th.unsentOf()
	if len(th.state.Unsent) != maxUnsent {
		t.Fatalf("%d unsent", len(th.state.Unsent))
	}
	for i := range 3 {
		if !th.handled(fmt.Sprintf("00000000-0000-4000-8000-%012d", i)) {
			t.Errorf("message %d would run if it came again", i)
		}
	}
	if th.handled(fmt.Sprintf("00000000-0000-4000-8000-%012d", 3)) != true {
		t.Error("an unsent message counts as taken")
	}
}

// A message a restart left unsent runs as it was written: at its thinking level (review of #367).
func TestAnUnsentMessageKeepsItsLevel(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply please", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	s.m.threads[id].state.Unsent = []parked{{Command: msgA, Text: "reply again", Model: "default", Mode: "ask", Level: "high", Helpers: true}}
	s.m.mu.Unlock()
	s.m.At("").UnsentOnce(cmdUnsentSend, id, msgA, true)
	s.waitTurns(id, 2)
	s.quiet(id)
	runs := s.calls()
	if len(runs) != 2 || effortOf(runs[1].Args) != "high" {
		t.Errorf("runs %+v", runs)
	}
}
