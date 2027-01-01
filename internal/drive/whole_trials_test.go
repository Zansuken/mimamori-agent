package drive

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The trials of MIM-269: each of the six agents, by its stand-in, hands a thread over whose first message has 20,000
// characters and whose latest has 9,000, then takes the same one over. What is checked is what the stand-in of the new
// agent was sent, and that it may open the files it names.
func TestWholeTrials(t *testing.T) {
	// standIn makes the stand-in of an agent answer, beside another's, and says what it was sent.
	standIn := func(t *testing.T, s *setup, agent string) func() string {
		t.Helper()
		record := filepath.Join(t.TempDir(), agent+".jsonl")
		t.Setenv("MIMA_FAKE_CLAUDE", "")
		t.Setenv("MIMA_FAKE_CODEX", "")
		env := map[string]string{AgentClaude: "MIMA_FAKE_CLAUDE", AgentCodex: "MIMA_FAKE_CODEX", AgentAntigravity: "MIMA_FAKE_AGY",
			AgentPi: "MIMA_FAKE_PI", AgentOpenCode: "MIMA_FAKE_OPENCODE", AgentGrok: "MIMA_FAKE_GROK"}
		for _, name := range env {
			t.Setenv(name, "")
		}
		t.Setenv(env[agent], record)
		s.m.opts.Codex, s.m.opts.Pi = os.Executable, os.Executable
		return func() string {
			raw, _ := os.ReadFile(record)
			return string(raw)
		}
	}
	models := map[string]string{AgentClaude: "default", AgentCodex: "gpt-6.2-sol", AgentAntigravity: "gemini-4-hydrogen-high",
		AgentPi: "laptop/qwen4", AgentOpenCode: "openai/gpt-6-luna", AgentGrok: "grok-4.7"}
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("OPENCODE_PURE", "1")
	// Antigravity has no Accept all.
	mode := func(agent string) string {
		if agent == AgentAntigravity {
			return "accept-edits"
		}
		return "accept-all"
	}
	first, latest := wordy("reply to the first", 20_000), wordy("reply to the latest", 9_000)

	check := func(t *testing.T, s *setup, to, sent string, entry Entry) {
		t.Helper()
		for name, whole := range map[string]string{wholeRequest: first, wholeLatest: latest} {
			path := filepath.Join(s.m.filesDir(id), name)
			if raw, err := os.ReadFile(path); err != nil || string(raw) != whole {
				t.Errorf("%s holds %d characters, %v", name, len(raw), err)
			}
			if quoted, _ := json.Marshal(path); !strings.Contains(sent, strings.Trim(string(quoted), `"`)) {
				t.Errorf("%s was not told of %s", to, name)
			}
			s.m.mu.Lock()
			c := s.m.closure(s.m.threads[id], s.folder)
			s.m.mu.Unlock()
			if c.path(path, s.folder) || c.command("cat '"+path+"'", s.folder) {
				t.Errorf("%s is closed to %s", name, to)
			}
		}
		if strings.Count(sent, "[Cut here. The whole message is in a file") < 2 {
			t.Errorf("%s isn't told of what is cut", to)
		}
		if Length(entry.Hand.Request) > MaxHandRequest || Length(entry.Hand.Latest) > MaxHandLatest ||
			!strings.HasSuffix(entry.Hand.Request, cutPassed) || !strings.HasSuffix(entry.Hand.Latest, cutPassed) {
			t.Errorf("the entry has %d and %d characters", Length(entry.Hand.Request), Length(entry.Hand.Latest))
		}
		if raw, _ := json.Marshal(entry); strings.Contains(string(raw), "whole-") {
			t.Error("the entry names a file")
		}
	}

	for _, agent := range Agents {
		other := AgentCodex
		if agent == AgentCodex {
			other = AgentClaude
		}
		t.Run("from "+agent, func(t *testing.T) {
			s := newSetup(t)
			standIn(t, s, agent)
			s.m.StartAgent(agent, id, "~/code/api", false, first, models[agent], mode(agent))
			s.waitTurns(id, 1)
			s.quiet(id)
			s.m.Send(id, latest, models[agent], mode(agent))
			s.waitTurns(id, 2)
			s.quiet(id)
			sent := standIn(t, s, other)
			s.m.At("").To(other).SendOnce(cmdN, id, "reply", models[other], TakeoverMode(agent, mode(agent), other))
			entries := s.waitTurns(id, 3)
			s.quiet(id)
			if last := lastTurn(entries); last.Status != StatusDone {
				t.Fatalf("the turn %s: %s", last.Status, orElse(*cmp.Or(last.Error, new(string)), "no reason"))
			}
			check(t, s, other, sent(), agentEntries(entries)[0])
		})
		t.Run("to "+agent, func(t *testing.T) {
			s := newSetup(t)
			standIn(t, s, other)
			s.m.StartAgent(other, id, "~/code/api", false, first, models[other], "accept-all")
			s.waitTurns(id, 1)
			s.quiet(id)
			s.m.Send(id, latest, models[other], "accept-all")
			s.waitTurns(id, 2)
			s.quiet(id)
			sent := standIn(t, s, agent)
			s.m.At("").To(agent).SendOnce(cmdN, id, "reply", models[agent], mode(agent))
			entries := s.waitTurns(id, 3)
			s.quiet(id)
			if last := lastTurn(entries); last.Status != StatusDone {
				t.Fatalf("the turn %s: %s", last.Status, orElse(*cmp.Or(last.Error, new(string)), "no reason"))
			}
			check(t, s, agent, sent(), agentEntries(entries)[0])
		})
	}
}
