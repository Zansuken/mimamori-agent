package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Claude Code's own memory is off in each run mima starts (MIM-254, decision 0133). Not one test's matter: the stand-in
// says of every run whether it would keep notes, and each test that ran one fails for it (newSetup).

// ownMemory is why this run of the stand-in would read or write Claude Code's notes, "" when it wouldn't. As the real
// one was seen to do (0133): a variable set in the run's settings wins over those of the member and the project, which
// win over the environment's; and a conversation keeps the instructions it began with unless told otherwise.
func ownMemory() string {
	var given struct {
		On  *bool             `json:"autoMemoryEnabled"`
		Env map[string]string `json:"env"`
	}
	raw, err := os.ReadFile(argAfter("--settings"))
	if err != nil || json.Unmarshal(raw, &given) != nil {
		return "no settings"
	}
	switch {
	case os.Getenv(claudeMemoryVar) != "1":
		return "not in the environment"
	case given.On == nil || *given.On || given.Env[claudeMemoryVar] != "1":
		return "a project's settings can turn it on"
	case slices.Contains(os.Args, "--no-session-persistence") || os.Getenv("MIMA_FAKE_CLAUDE_OLD") != "" || os.Getenv("MIMA_FAKE_CLAUDE_HELP") != "":
		return ""
	case argAfter("--system-prompt-snapshot") != "off":
		return "its recorded instructions may hold notes"
	}
	return ""
}

// checkOwnMemory fails a test one of whose runs would have kept notes.
func (s *setup) checkOwnMemory() {
	for i, call := range s.calls() {
		if call.Memory != "" {
			s.t.Errorf("run %d of Claude Code keeps its own notes: %s", i+1, call.Memory)
		}
	}
}

func TestClaudeCodesOwnMemoryIsOff(t *testing.T) {
	// What the machine's environment says of it loses.
	t.Setenv(claudeMemoryVar, "0")
	s := newSetup(t)
	putFile(t, filepath.Join(s.home, ".claude", "settings.json"), `{"autoMemoryEnabled":true}`)
	putFile(t, filepath.Join(s.folder, ".claude", "settings.json"), `{"env":{"CLAUDE_CODE_DISABLE_AUTO_MEMORY":"0"}}`)
	own := filepath.Join(s.home, ".mimamori")
	before := filesUnder(t, s.home, own)
	// Without notes of the member's, with some, and on a later turn.
	s.m.Start(id, "~/code/api", false, "reply", "sonnet", "accept-edits")
	s.waitTurns(id, 1)
	s.sendNoted("sonnet", "reply", firstNotes)
	s.waitTurns(id, 2)
	s.quiet(id)
	claudeCommands(t, claudeEntry("mine", "Mine.", "user"))
	if _, failure := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, ""); failure != "" {
		t.Fatal(failure)
	}
	calls := s.calls()
	if len(calls) != 3 {
		t.Fatalf("%d runs", len(calls))
	}
	for _, call := range calls {
		if n := strings.Count(strings.Join(call.Args, " "), "--system-prompt-snapshot"); n > 1 {
			t.Errorf("the flag is given %d times", n)
		}
	}
	after := filesUnder(t, s.home, own)
	if len(after) != len(before) {
		t.Error("a file was made or removed")
	}
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s was changed", filepath.Base(path))
		}
	}
}

// What a member allowed for good in a folder stays in the settings of its turns, and their file is left as it is.
func TestAFoldersLastingRulesStayBesideIt(t *testing.T) {
	s := newSetup(t)
	if err := s.m.allow("~/code/api", "Bash", "pnpm test"); err != nil {
		t.Fatal(err)
	}
	s.m.Start(id, "~/code/api", false, "reply", "sonnet", "accept-edits")
	s.waitTurns(id, 1)
	args := s.calls()[0].Args
	raw, _ := os.ReadFile(args[slices.Index(args, "--settings")+1])
	if !strings.Contains(string(raw), "pnpm test") {
		t.Error("the rule is gone")
	}
	kept, _ := os.ReadFile(s.m.lastingPath("~/code/api"))
	if len(kept) == 0 || strings.Contains(strings.ToLower(string(kept)), "memory") {
		t.Error("the member's lasting file was touched")
	}
}

// One too old to know the flag still runs, and is not given it.
func TestAnOldClaudeCodeStillRuns(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE_OLD", "1")
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply", "sonnet", "accept-edits")
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("the turn ended %s", last.Status)
	}
	if slices.Contains(s.calls()[0].Args, "--system-prompt-snapshot") {
		t.Error("it was given a flag it doesn't know")
	}
}

// Codex's memory, for a member who turned it on: each thread it opens reads none and feeds none, by that call alone.
func TestCodexsOwnMemoryIsOff(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("reply please", "accept-edits")
	s.waitTurns(id, 1)
	s.m.Send(id, "reply again", "gpt-6.2-sol", "accept-edits")
	s.waitTurns(id, 2)
	for _, method := range []string{"thread/start", "thread/resume"} {
		asked := s.asks(method)
		if len(asked) == 0 {
			t.Fatalf("no %s", method)
		}
		for _, one := range asked {
			checkCodexMemory(t, method, one)
		}
	}
	// Never on its command line, where a Codex that doesn't know a key refuses to start.
	for _, call := range s.calls() {
		if strings.Contains(strings.Join(call.Args, " "), "memor") {
			t.Error("a key is on the command line")
		}
	}
}

// Going back opens a copy, which is a thread of its own.
func TestACopyOfACodexThreadFeedsNoMemory(t *testing.T) {
	s := remembering(t, AgentCodex)
	s.starts(AgentCodex, false, "do know PLUM")
	s.turned(1)
	s.says("do know CEDAR")
	s.goBack(at(t, s.turned(2), KindPrompt, "do know CEDAR"), false, "do know OAK")
	s.turned(3)
	forked := s.asks("thread/fork")
	if len(forked) != 1 {
		t.Fatalf("%d copies", len(forked))
	}
	checkCodexMemory(t, "thread/fork", forked[0])
}

func checkCodexMemory(t *testing.T, method string, one codexAsked) {
	t.Helper()
	for _, key := range []string{"features.memories", "memories.use_memories", "memories.generate_memories"} {
		if off, ok := one.Config[key].(bool); !ok || off {
			t.Errorf("%s: %s is not off", method, key)
		}
	}
}
