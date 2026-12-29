package drive

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What `agy usage --json` says after a failed turn (decision 0115, MIM-250). The fake answers with the recorded copy
// of a real answer, every value made up, changed as the case says.
func newAgyLimitSetup(t *testing.T, usage string) *setup {
	t.Helper()
	s := newAgySetup(t)
	file, err := filepath.Abs(filepath.Join("..", "..", "testdata", "agy", "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIMA_FAKE_AGY_USAGE", usage)
	t.Setenv("MIMA_FAKE_AGY_USAGE_FILE", file)
	old := agyUsageWait
	agyUsageWait = 500 * time.Millisecond
	t.Cleanup(func() { agyUsageWait = old })
	return s
}

func (s *setup) askedUsage() bool {
	_, err := os.Stat(s.record + ".usage")
	return err == nil
}

// The limit of the thread's model group is reached: the turn ends on it, and says nothing of it.
func TestAntigravitySaysItsLimit(t *testing.T) {
	for usage, resets := range map[string]time.Time{
		"exhausted": resetsAt,
		// Two limits used up: the thread can go on once both have reset.
		"exhausted-two": resetsAt.Add(3 * time.Hour),
		// One used up, one not: the one's reset.
		"exhausted-one-of-two": resetsAt,
		// A limit with no time we can take.
		"exhausted-nodate": {}, "exhausted-odd-date": {},
		// Another group at zero too, and the thread's own.
		"exhausted-other-group": resetsAt,
	} {
		for _, prompt := range []string{"failing", "refused"} {
			t.Run(usage+"/"+prompt, func(t *testing.T) {
				s := newAgyLimitSetup(t, usage)
				s.start(prompt, "accept-edits")
				s.stoppedByLimit(s.waitTurns(id, 1), resets)
			})
		}
	}
}

// Anything but a model group at zero is today's error, and the usage is looked at only after a failure.
func TestWhatIsNoLimitOfAntigravity(t *testing.T) {
	for usage, asked := range map[string]bool{
		"left": true, "fails": true, "hangs": true, "not-json": true,
		"exhausted-no-fraction": true, "exhausted-only-other-group": true, "exhausted-no-group": true,
		"exhausted-not-success": true, "exhausted-not-usage": true,
	} {
		t.Run(usage, func(t *testing.T) {
			s := newAgyLimitSetup(t, usage)
			s.start("failing", "accept-edits")
			entries := s.waitTurns(id, 1)
			failedWith(t, entries, "SECRET words of the plan")
			s.quiet(id)
			if got := s.m.Limits(); len(got) != 0 {
				t.Errorf("limits %+v", got)
			}
			if s.askedUsage() != asked {
				t.Errorf("usage asked: %v", s.askedUsage())
			}
		})
	}
	t.Run("a turn that went well", func(t *testing.T) {
		s := newAgyLimitSetup(t, "exhausted")
		s.start("reply", "accept-edits")
		s.waitTurns(id, 1)
		if s.askedUsage() {
			t.Error("usage asked after a good turn")
		}
	})
	t.Run("an agy older than the command", func(t *testing.T) {
		for _, version := range []string{"1.5.21", "1.4.0", "SECRET"} {
			t.Setenv("MIMA_FAKE_AGY_VERSION", version)
			s := newAgyLimitSetup(t, "exhausted")
			s.start("failing", "accept-edits")
			failedWith(t, s.waitTurns(id, 1), "SECRET words of the plan")
			if s.askedUsage() || len(s.m.Limits()) != 0 {
				t.Errorf("agy %q: usage asked or limit said", version)
			}
		}
	})
	t.Run("the version that has it", func(t *testing.T) {
		t.Setenv("MIMA_FAKE_AGY_VERSION", "1.5.22")
		s := newAgyLimitSetup(t, "exhausted")
		s.start("failing", "accept-edits")
		s.stoppedByLimit(s.waitTurns(id, 1), resetsAt)
	})
	// A model that no group covers: with the model left to agy, the one it opened with is not a Gemini one.
	t.Run("a model no group covers", func(t *testing.T) {
		s := newAgyLimitSetup(t, "exhausted")
		s.m.StartAgent(AgentAntigravity, id, "~/code/api", false, "failing", "default", "accept-edits")
		failedWith(t, s.waitTurns(id, 1), "SECRET words of the plan")
		if len(s.m.Limits()) != 0 {
			t.Error("a limit")
		}
	})
}

// The command is asked once, and read only: `usage --json`, nothing else.
func TestAntigravityUsageIsAskedOnceAndOnlyThat(t *testing.T) {
	s := newAgyLimitSetup(t, "exhausted")
	s.start("failing", "accept-edits")
	s.waitTurns(id, 1)
	raw, _ := os.ReadFile(s.record + ".usage")
	if string(raw) != "usage --json\n" {
		t.Errorf("asked %q", raw)
	}
}

func TestAnAntigravityThreadResumesAtItsReset(t *testing.T) {
	s := newAgyLimitSetup(t, "exhausted")
	s.start("failing", "accept-edits")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.plan(id, orderID)
	s.at(resetsAt.Add(time.Minute))
	s.askedFor(orderID)
	s.allow(id, orderID, continues)
	s.waitTurns(id, 2)
	s.quiet(id)
	s.prompted(id, "failing", "resumed: "+continues)
}
