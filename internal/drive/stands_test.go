package drive

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// Where the work stands as a new agent takes it over (MIM-269, decision 0131 as amended): told to the agent alone, and
// only what mima knows.

const standsTitle = "Where the work stands"

func TestTheNewAgentIsToldWhereTheWorkStands(t *testing.T) {
	s := newRepo(t)
	told := withCodex(t, s)
	s.git(s.folder, "commit", "-q", "--allow-empty", "-m", "WORDS-OF-AN-AGENT")
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.put(filepath.Join(s.folder, "left.txt"), "work\n")
	s.m.mu.Lock()
	s.m.threads[id].left.hadTasks(2)
	s.m.mu.Unlock()
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "go on", "gpt-6.2-sol", "ask")
	entries := s.waitTurns(id, 2)
	s.quiet(id)

	head := s.git(s.folder, "rev-parse", "HEAD")
	got := section(firstPrompt(t, told), standsTitle)
	for _, line := range []string{"The last commit is " + head[:shortHash] + ".", "Some changes in this folder are not committed.",
		"Claude Code had 2 background tasks when it last ended", "doesn't know whether any check passed"} {
		if !strings.Contains(got, line) {
			t.Errorf("%q isn't in %q", line, got)
		}
	}
	if strings.Contains(got, "WORDS-OF-AN-AGENT") || strings.Contains(got, "still running") {
		t.Errorf("told %q", got)
	}
	sent, _ := json.Marshal([]any{entries, s.m.Reports()})
	if strings.Contains(string(sent), standsTitle) || strings.Contains(string(sent), head[:shortHash]+".") {
		t.Error("it left the machine")
	}
}

// What a switch at a limit commits is the last commit, and nothing is left then.
func TestWhereTheWorkStandsIsReadOnceTheWorkIsCommitted(t *testing.T) {
	s, tree := stopped(t)
	told := withCodex(t, s)
	s.switchTo(id, AgentCodex, "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	got := section(firstPrompt(t, told), standsTitle)
	if head := s.git(tree, "rev-parse", "HEAD"); !strings.Contains(got, head[:shortHash]) || !strings.Contains(got, "No change in this folder is left uncommitted.") {
		t.Errorf("told %q, the head is %s", got, head)
	}
}

// Out of a repository, with nothing running: nothing is known, so nothing is said.
func TestNothingKnownIsNotSaid(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "go on", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	if text := firstPrompt(t, told); strings.Contains(text, standsTitle) {
		t.Errorf("told %q", text)
	}
}
