package drive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A version 2 of OpenCode is not driven (MIM-264, decision 0107 as amended): mima reads the version first, and runs
// nothing else of it.

func TestTheVersionOfOpenCode(t *testing.T) {
	for said, want := range map[string]struct {
		version string
		barred  bool
	}{
		"1.19.6":               {"1.19.6", false},
		"opencode v1.20.0":     {"1.20.0", false},
		"2.7.0":                {"2.7.0", true},
		"opencode v2.7.0":      {"2.7.0", true},
		"opencode v2.8.0-rc.1": {"2.8.0-rc.1", true},
		"opencode v10.0.0":     {"10.0.0", true},
		// Nobody can tell: the checks of decision 0107 decide.
		"opencode v0.0.0-beta-19507": {"0.0.0-beta-19507", false},
		"an error of some kind":      {"", false},
	} {
		t.Run(said, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_OPENCODE", filepath.Join(t.TempDir(), "opencode.jsonl"))
			t.Setenv("MIMA_FAKE_OPENCODE_VERSION", said)
			program, _ := os.Executable()
			got := openCodeVersion(context.Background(), program, t.TempDir())
			if (got == nil) != (want.version == "") || (got != nil && *got != want.version) {
				t.Errorf("version %v, want %q", got, want.version)
			}
			if why := openCodeTooNew(got); (why != "") != want.barred {
				t.Errorf("barred: %q", why)
			}
		})
	}
}

// ranOnly says that the version was asked, and no other command of OpenCode run.
func (s *setup) ranOnly(t *testing.T) {
	t.Helper()
	raw, _ := os.ReadFile(s.record)
	lines := strings.Fields(strings.ReplaceAll(string(raw), "\r", ""))
	if len(lines) == 0 || slices.ContainsFunc(lines, func(line string) bool { return line != "--version" }) {
		t.Errorf("ran %q", lines)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".mimamori", "agents", "opencode")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something was written for OpenCode: %v", err)
	}
}

func TestNoTurnStartsOnOpenCode2(t *testing.T) {
	s := newOpenCodeSetup(t)
	t.Setenv("MIMA_FAKE_OPENCODE_VERSION", "opencode v2.7.0")
	for n, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
		if n == 0 {
			s.startOpenCode("reply", mode)
		} else {
			s.m.Send(id, "reply", "openai/gpt-6-luna", mode)
		}
		last := lastOf(s.waitTurns(id, n+1))
		if last.Status != StatusFailed || last.Error == nil || !strings.HasPrefix(*last.Error, "This machine has a version of OpenCode that mima can't drive yet. Nothing ran.") {
			t.Errorf("%s: turn %+v: %v", mode, last, last.Error)
		}
		s.quiet(id)
	}
	s.ranOnly(t)
}

func TestAThreadDoesNotChangeToOpenCode2(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	two, one := "2.7.0", "1.19.6"
	for said, want := range map[*string]string{&two: changeTooNew, &one: "", nil: ""} {
		s.m.SawAgents([]MachineAgent{{Agent: AgentOpenCode, Installed: true, Version: said}})
		s.m.mu.Lock()
		for _, switching := range []bool{false, true} {
			if got := s.m.switchRefusal(s.m.threads[id], AgentOpenCode, "ask", "go on", false, switching); got != want {
				t.Errorf("switching %v: %q, want %q", switching, got, want)
			}
		}
		s.m.mu.Unlock()
	}
}

func TestNoCopyIsMadeByOpenCode2(t *testing.T) {
	s := newOpenCodeSetup(t)
	t.Setenv("MIMA_FAKE_OPENCODE_VERSION", "opencode v2.7.0")
	if _, _, err := (openCode{s.m}).fork(context.Background(), nil, "", place{Session: "ses_1", At: "msg_1"}); !errors.Is(err, errTooNew) {
		t.Errorf("fork: %v", err)
	}
	s.ranOnly(t)
}

func TestProbeOpenCode2(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	record := filepath.Join(t.TempDir(), "opencode.jsonl")
	t.Setenv("MIMA_FAKE_OPENCODE", record)
	t.Setenv("MIMA_FAKE_OPENCODE_VERSION", "opencode v2.7.0")
	found := Probe(context.Background(), t.TempDir(), none, none, none, none, os.Executable, none)[4]
	raw, _ := json.Marshal(found)
	if string(raw) != `{"agent":"opencode","installed":true,"version":"2.7.0","signedIn":null,"models":[]}` {
		t.Errorf("says %s", raw)
	}
	if ran, _ := os.ReadFile(record); strings.TrimSpace(string(ran)) != "--version" {
		t.Errorf("ran %q", ran)
	}
}
