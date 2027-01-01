package drive

import (
	"strings"
	"testing"
)

// A lead reads the later parts of the report whose first part it was given, whatever its helper did since (decision 0113,
// "A report longer than that").

// reportA is the long report the lead is given the first part of, and reads the second of, with its helper idle.
var reportA, reportB = wordy("LONG REPORT", 25_000), wordy("SECOND REPORT", 22_000)

// again has the helper's owner send it on, and waits for the end of that turn.
func (l *led) again(text string) {
	l.t.Helper()
	l.m.At("").SendOnce("", otherID, text, "default", "accept-all")
	l.until("the helper's next result", func() bool {
		last := l.state(otherID).Last
		return !l.busy(otherID) && last != nil && !strings.HasPrefix(last.Reply, "LONG REPORT")
	})
}

// begun is a lead whose helper ended with reportA, which it was given the first part of by a read.
func begun(t *testing.T) (*led, string) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "long-report", "accept-all")
	l.until("its result", func() bool { return len(l.state(id).Results) == 1 })
	if got := l.reads(key, 1, 1); between(got.Text) != reportA[:maxReply] {
		t.Fatal("part 1 isn't the first report's")
	}
	return l, key
}

// older checks a part of reportA read once the helper has a newer one.
func (l *led) older(key string, part int, want string) {
	l.t.Helper()
	got := l.reads(key, 1, part)
	if got.Failed || between(got.Text) != want {
		l.t.Errorf("part %d is not the one of the report the lead began: %.200q", part, got.Text)
	}
	if end := got.Text[strings.LastIndex(got.Text, ">>>")+1:]; !strings.Contains(end, "no longer helper 1's last report") {
		l.t.Errorf("part %d doesn't say at its end that there is a newer one: %q", part, end)
	}
}

func TestPartsOfTwoLong(t *testing.T) {
	l, key := begun(t)
	l.again("second-report")
	l.older(key, 2, reportA[maxReply:2*maxReply])
	l.older(key, 3, reportA[2*maxReply:])
	// Given the newer one, the lead reads on in that one.
	if got := l.reads(key, 1, 1); between(got.Text) != reportB[:maxReply] {
		t.Error("part 1 isn't the newer report's")
	}
	if got := l.reads(key, 1, 2); between(got.Text) != reportB[maxReply:2*maxReply] || strings.Contains(got.Text, "no longer") {
		t.Errorf("part 2 after it: %.200q", got.Text)
	}
	l.m.Stop(id)
}

func TestPartsThenShort(t *testing.T) {
	l, key := begun(t)
	l.again("reply")
	l.older(key, 2, reportA[maxReply:2*maxReply])
	l.m.Stop(id)
}

func TestPartsLetGo(t *testing.T) {
	l, key := begun(t)
	l.m.mu.Lock()
	h := l.m.threads[otherID]
	for i := range keptReports {
		h.state.Next += i + 1
		last := helperResult{Number: 1, Status: StatusDone}
		l.m.keepReport(h, &last, reportB)
		h.state.Last = &last
	}
	l.m.mu.Unlock()
	got := l.reads(key, 1, 2)
	if !got.Failed || !strings.Contains(got.Text, "ended another turn since") || !strings.Contains(got.Text, "without a part") {
		t.Errorf("one let go: %.200q", got.Text)
	}
	l.m.Stop(id)
}

// By the message that wakes the lead, and through a restart.
func TestPartsRestart(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "long-report", "accept-all")
	l.until("its result", func() bool { return len(l.state(id).Results) == 1 })
	l.done()
	l.quiet(id)
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	l.until("the lead's turn on it", func() bool { return len(l.state(id).Results) == 0 && !l.busy(id) })
	l.again("second-report")
	l.m.Close()
	l.open()
	key = l.works("accept-all")
	l.older(key, 2, reportA[maxReply:2*maxReply])
	l.m.Stop(id)
}
