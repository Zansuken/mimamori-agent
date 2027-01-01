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

// Of OpenCode 2 and above, only what was tried is driven (MIM-264, decision 0107 as amended): mima reads the version
// first, and runs nothing else of another.

func TestTheVersionOfOpenCode(t *testing.T) {
	for said, want := range map[string]string{
		"1.19.6": "1.19.6", "opencode v1.20.0": "1.20.0", "2.7.0": "2.7.0", "opencode v2.7.0": "2.7.0", "opencode v2.8.0-rc.1": "2.8.0-rc.1",
		"opencode v0.0.0-beta-19507": "0.0.0-beta-19507", "an error of some kind": "",
	} {
		t.Run(said, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_OPENCODE", filepath.Join(t.TempDir(), "opencode.jsonl"))
			t.Setenv("MIMA_FAKE_OPENCODE_VERSION", said)
			program, _ := os.Executable()
			got := openCodeVersion(context.Background(), program, t.TempDir())
			if (got == nil) != (want == "") || (got != nil && *got != want) {
				t.Errorf("version %v, want %q", got, want)
			}
		})
	}
}

// The list is the page's too: one file of cases for both.
func TestTheVersionsOfOpenCodeThatAreDriven(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "opencode-versions.json"))
	var cases []struct {
		Version *string `json:"version"`
		OS      string  `json:"os"`
		Driven  bool    `json:"driven"`
	}
	if err != nil || json.Unmarshal(raw, &cases) != nil || len(cases) < 10 {
		t.Fatalf("%d cases: %v", len(cases), err)
	}
	for _, c := range cases {
		if got := openCodeDriven(c.Version, c.OS); got != c.Driven {
			said := "no version"
			if c.Version != nil {
				said = *c.Version
			}
			t.Errorf("%s on %s: %v", said, c.OS, got)
		}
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
	for _, folder := range []string{"opencode", "opencode2"} {
		if _, err := os.Stat(filepath.Join(s.home, ".mimamori", "agents", folder)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("something was written for OpenCode: %v", err)
		}
	}
}

// onSystem makes the rest of the test run as if on another system.
func onSystem(t *testing.T, goos string) {
	t.Helper()
	was := openCodeOS
	openCodeOS = goos
	t.Cleanup(func() { openCodeOS = was })
}

func TestNoTurnStartsOnAnOpenCodeThatWasNotTried(t *testing.T) {
	for _, c := range [][2]string{{"opencode v2.8.0", "windows"}, {"opencode v3.0.0", "windows"}, {"opencode v2.7.0", "linux"}, {"opencode v2.7.0", "darwin"}} {
		t.Run(c[0]+" on "+c[1], func(t *testing.T) {
			s := newOpenCodeSetup(t)
			onSystem(t, c[1])
			t.Setenv("MIMA_FAKE_OPENCODE_VERSION", c[0])
			for n, mode := range modeOrder {
				if n == 0 {
					s.startOpenCode("reply", mode)
				} else {
					s.m.Send(id, "reply", "openai/gpt-6-luna", mode)
				}
				last := lastOf(s.waitTurns(id, n+1))
				if last.Status != StatusFailed || last.Error == nil || *last.Error != openCodeNotDriven {
					t.Errorf("%s: turn %+v: %v", mode, last, last.Error)
				}
				s.quiet(id)
			}
			s.ranOnly(t)
		})
	}
	// A turn's entry may be read by others: the version is for the machine's owner (decision 0079).
	if strings.ContainsAny(openCodeNotDriven+openCodeUnheld, "0123456789") {
		t.Error("the thread says a version")
	}
}

func TestAThreadChangesOnlyToAnOpenCodeThatIsDriven(t *testing.T) {
	s := newSetup(t)
	onSystem(t, "windows")
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	three, two, one := "3.0.0", "2.7.0", "1.19.6"
	for said, want := range map[*string]string{&three: changeTooNew, &two: "", &one: "", nil: ""} {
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

// Version 2 copies a whole conversation only, on any system.
func TestNoCopyIsMadeByOpenCode2(t *testing.T) {
	s := newOpenCodeSetup(t)
	t.Setenv("MIMA_FAKE_OPENCODE_VERSION", "opencode v2.7.0")
	if _, _, err := (openCode{s.m}).fork(context.Background(), nil, "", place{Session: "ses_1", At: "msg_1"}); !errors.Is(err, errStays) {
		t.Errorf("fork: %v", err)
	}
	s.ranOnly(t)
}

func TestProbeAnOpenCodeThatIsNotDriven(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	record := filepath.Join(t.TempDir(), "opencode.jsonl")
	t.Setenv("MIMA_FAKE_OPENCODE", record)
	t.Setenv("MIMA_FAKE_OPENCODE_VERSION", "opencode v2.8.0")
	found := Probe(context.Background(), t.TempDir(), none, none, none, none, os.Executable, none)[4]
	raw, _ := json.Marshal(found)
	if string(raw) != `{"agent":"opencode","installed":true,"version":"2.8.0","signedIn":null,"models":[]}` {
		t.Errorf("says %s", raw)
	}
	if ran, _ := os.ReadFile(record); strings.TrimSpace(string(ran)) != "--version" {
		t.Errorf("ran %q", ran)
	}
}
