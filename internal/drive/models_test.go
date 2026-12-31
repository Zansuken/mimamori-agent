package drive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// MIM-213, decision 0079: an agent too slow to say its models keeps those it last said, across a restart of `mima serve`.
func TestASlowProbeKeepsTheLastModels(t *testing.T) {
	for at, c := range []struct{ agent, fake string }{
		{AgentClaude, "CLAUDE"}, {AgentAntigravity, "AGY"}, {AgentPi, "PI"}, {AgentCodex, "CODEX"}, {AgentOpenCode, "OPENCODE"}, {AgentGrok, "GROK"},
	} {
		t.Run(c.agent, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_"+c.fake, filepath.Join(t.TempDir(), "record.jsonl"))
			home := t.TempDir()
			probe := func(ctx context.Context, installed bool) MachineAgent {
				finds := slices.Repeat([]func() (string, error){none}, 6)
				if installed {
					finds[at] = os.Executable
				}
				return Probe(ctx, home, finds[0], finds[1], finds[2], finds[3], finds[4], finds[5])[at]
			}
			// Its time is over before it starts.
			late, cancel := context.WithCancel(t.Context())
			cancel()
			if first := probe(late, true); !first.Installed || c.agent != AgentClaude && len(first.Models) != 0 {
				t.Fatalf("never said: %+v", first)
			}
			said := probe(t.Context(), true)
			if len(said.Models) < 2 {
				t.Fatalf("said %+v", said)
			}
			// Claude Code did not say its own version either: the exact models can't be vouched for (MIM-263).
			want := slices.Clone(said.Models)
			for i := range want {
				want[i].Resolved = ""
			}
			if slow := probe(late, true); !slow.Installed || fmt.Sprint(slow.Models) != fmt.Sprint(want) {
				t.Errorf("slow: %+v, want %+v", slow.Models, want)
			}
			raw, err := os.ReadFile(filepath.Join(home, ".mimamori", "models.json"))
			if err != nil || strings.Contains(string(raw), "SECRET") {
				t.Errorf("kept %s, %v", raw, err)
			}
			// Gone from the machine, it has none, then or later.
			if gone := probe(t.Context(), false); gone.Installed || len(gone.Models) != 0 {
				t.Errorf("gone: %+v", gone)
			}
			if slow := probe(late, true); c.agent != AgentClaude && len(slow.Models) != 0 {
				t.Errorf("after it was gone: %+v", slow)
			}
		})
	}
}

func TestSigningOutForgetsTheModels(t *testing.T) {
	for at, c := range []struct{ agent, fake string }{{AgentAntigravity, "AGY"}, {AgentCodex, "CODEX"}, {AgentGrok, "GROK"}} {
		t.Run(c.agent, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_"+c.fake, filepath.Join(t.TempDir(), "record.jsonl"))
			home := t.TempDir()
			at := []int{1, 3, 5}[at]
			probe := func(ctx context.Context) MachineAgent {
				finds := slices.Repeat([]func() (string, error){none}, 6)
				finds[at] = os.Executable
				return Probe(ctx, home, finds[0], finds[1], finds[2], finds[3], finds[4], finds[5])[at]
			}
			if said := probe(t.Context()); len(said.Models) < 2 {
				t.Fatalf("said %+v", said)
			}
			t.Setenv("MIMA_FAKE_"+c.fake+"_BROKEN", "signed-out")
			if out := probe(t.Context()); out.SignedIn == nil || *out.SignedIn {
				t.Fatalf("signed out %+v", out)
			}
			late, cancel := context.WithCancel(t.Context())
			cancel()
			if slow := probe(late); len(slow.Models) != 0 {
				t.Errorf("signed out, then slow: %+v", slow.Models)
			}
		})
	}
}

func TestTheLastModelsStandAWeek(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	list := []AgentModel{{ID: "a", Name: "A", Levels: []string{"low"}}}
	report := func(at time.Time, agent MachineAgent) string {
		agents := []MachineAgent{agent}
		lastModels(home, agents, at)
		raw, _ := json.Marshal(agents[0].Models)
		return string(raw)
	}
	slow := MachineAgent{Agent: AgentPi, Installed: true, Models: []AgentModel{}, unsaid: true}
	said := MachineAgent{Agent: AgentPi, Installed: true, Models: list}
	const kept = `[{"id":"a","name":"A","levels":["low"]}]`
	report(now, said)
	// A slow probe does not make the list any younger.
	for _, c := range []struct {
		after time.Duration
		want  string
	}{{time.Hour, kept}, {modelsKept - time.Minute, kept}, {modelsKept, "[]"}} {
		if got := report(now.Add(c.after), slow); got != c.want {
			t.Errorf("after %s: %s", c.after, got)
		}
	}
	// One that answers with none has none.
	report(now, said)
	none := MachineAgent{Agent: AgentPi, Installed: true, Models: []AgentModel{}}
	if report(now, none) != "[]" || report(now, slow) != "[]" {
		t.Error("it answered with none")
	}
	// A file that can't be read is no list.
	if err := os.WriteFile(filepath.Join(home, ".mimamori", "models.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := report(now, slow); got != "[]" {
		t.Errorf("a broken file: %s", got)
	}
}
