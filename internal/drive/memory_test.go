package drive

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// Every note and offer here is invented. A failure says which check failed, never a note: the member's are their own
// words, and a test is read as an example.

// notedTurn is what a fake agent was given in a turn: its prompt without what stands in front, what stood there, and what
// came by the agent's own way.
type notedTurn struct{ Prompt, Front, Own string }

func argAfter(flag string) string {
	if i := slices.Index(os.Args, flag); i >= 0 && i+1 < len(os.Args) {
		return os.Args[i+1]
	}
	return ""
}

func noteSaid(record, prompt, own string) string {
	rest := notes.Strip(prompt)
	raw, _ := json.Marshal(notedTurn{Prompt: rest, Front: strings.TrimSuffix(prompt, rest), Own: own})
	if f, err := os.OpenFile(record+".notes", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(raw, '\n'))
		_ = f.Close()
	}
	return rest
}

// noteTaken is noteSaid for an agent that reads files, while its turn runs.
func noteTaken(record, prompt string, files ...string) string {
	own := ""
	for _, file := range files {
		if raw, err := os.ReadFile(file); err == nil {
			own += string(raw)
		}
	}
	return noteSaid(record, prompt, own)
}

func (s *setup) noted() []notedTurn {
	raw, _ := os.ReadFile(s.record + ".notes")
	var all []notedTurn
	for line := range strings.Lines(string(raw)) {
		var one notedTurn
		if json.Unmarshal([]byte(line), &one) == nil {
			all = append(all, one)
		}
	}
	return all
}

// noteAgents are the six, each with its fake.
var noteAgents = []struct {
	agent, model string
	setup        func(*testing.T) *setup
}{
	{AgentClaude, "default", newSetup},
	{AgentCodex, "gpt-6.2-sol", newCodexSetup},
	{AgentAntigravity, "gemini-4-hydrogen-high", newAgySetup},
	{AgentOpenCode, "openai/gpt-6-luna", newOpenCodeSetup},
	{AgentPi, "laptop/qwen4", newPiSetup},
	{AgentGrok, "grok-4.7", newGrokSetup},
}

var (
	firstNotes  = []string{"Answers in two sentences.", "Tests before done."}
	secondNotes = []string{"Answers in two sentences.", "No semicolons."}
)

func (s *setup) startNoted(agent, model, prompt string, given []string) {
	s.m.At("").Noting(Noted{Notes: given}).StartAgent(agent, id, "~/code/api", false, prompt, model, noteMode(model))
}

// noteMode is a mode in which the fake asks nothing.
func noteMode(model string) string {
	if model == "laptop/qwen4" {
		return "accept-all"
	}
	return "accept-edits"
}

func (s *setup) sendNoted(model, prompt string, given []string) {
	s.m.At("").Noting(Noted{Notes: given}).SendOnce("", id, prompt, model, noteMode(model))
}

// filesUnder is every file under a folder with what it holds.
func filesUnder(t *testing.T, dir string, skip ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if slices.Contains(skip, path) {
			return filepath.SkipDir
		}
		if entry.Type().IsRegular() {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[path] = string(raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func putFile(t *testing.T, path, holds string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(holds), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mentionsNotes(text string) bool {
	return strings.Contains(text, "two sentences") || strings.Contains(text, "Tests before") || strings.Contains(text, "semicolons") ||
		strings.Contains(text, "mimamori-notes>")
}

// Each agent reads the notes in a new conversation, reads them changed on the next turn, and nothing once none is left.
// The room is told each time they are new, and nothing of them is in what the thread shows, in the agent's or the
// project's files, on a command line or left on the disk.
func TestEachAgentIsGivenTheNotes(t *testing.T) {
	for _, a := range noteAgents {
		t.Run(a.agent, func(t *testing.T) {
			s := a.setup(t)
			own := filepath.Join(s.home, ".mimamori")
			putFile(t, filepath.Join(s.folder, "AGENTS.md"), "Theirs.")
			putFile(t, filepath.Join(s.home, ".claude", "CLAUDE.md"), "Theirs.")
			before := filesUnder(t, s.home, own)
			s.startNoted(a.agent, a.model, "reply", firstNotes)
			s.waitTurns(id, 1)
			for i, given := range [][]string{firstNotes, secondNotes, {}, {}} {
				s.sendNoted(a.model, "reply", given)
				s.waitTurns(id, i+2)
			}
			s.quiet(id)
			first, second, last := notes.Block(firstNotes), notes.Block(secondNotes), ""
			switch a.agent {
			case AgentAntigravity:
				last = notes.Gone
			case AgentCodex:
				last = "taken away"
			}
			want := []notedTurn{{Own: first}, {Own: first}, {Own: second}, {Own: last}, {}}
			if a.agent == AgentGrok {
				want = []notedTurn{{Front: first + "\n\n"}, {}, {Front: second + "\n\n"}, {Front: notes.Gone + "\n\n"}, {}}
			}
			got := s.noted()
			if len(got) != len(want) {
				t.Fatalf("%d turns were recorded, not %d", len(got), len(want))
			}
			for i := range want {
				if got[i].Front != want[i].Front || got[i].Own != want[i].Own || got[i].Prompt != "reply" {
					t.Errorf("turn %d wasn't given what it should be", i+1)
				}
			}
			var prompts []int
			for i, e := range s.m.Pending() {
				if e.Entry.Kind == KindPrompt {
					prompts = append(prompts, e.Seq)
				}
				if raw, _ := json.Marshal(e.Entry); mentionsNotes(string(raw)) {
					t.Errorf("entry %d holds a note", i)
				}
			}
			if read := s.m.NotesRead(); !slices.Equal(read, []NotesRead{{id, prompts[0], 2}, {id, prompts[2], 2}}) {
				t.Errorf("the room was told of %d readings, not of the two new ones", len(read))
			}
			after := filesUnder(t, s.home, own)
			for path, was := range before {
				if after[path] != was {
					t.Errorf("%s was changed", filepath.Base(path))
				}
			}
			for path := range after {
				if _, was := before[path]; !was {
					t.Errorf("%s was made", filepath.Base(path))
				}
			}
			for path, holds := range filesUnder(t, own) {
				if mentionsNotes(holds) {
					t.Errorf("%s keeps a note after its turn", filepath.Base(path))
				}
			}
			for _, call := range s.calls() {
				if mentionsNotes(strings.Join(call.Args, " ")) {
					t.Error("a note is on a command line")
				}
			}
			for _, part := range []string{".env", ".gate", ".args"} {
				if raw, _ := os.ReadFile(s.record + part); mentionsNotes(string(raw)) {
					t.Errorf("a note is in the turn's %s", part)
				}
			}
		})
	}
}

// A server that doesn't know the notes is told nothing of them, and its agents are given nothing.
func TestAnOlderServerGivesNoNotes(t *testing.T) {
	for _, a := range noteAgents {
		t.Run(a.agent, func(t *testing.T) {
			s := a.setup(t)
			s.startNoted(a.agent, a.model, "reply", nil)
			s.waitTurns(id, 1)
			if got := s.noted(); len(got) != 1 || got[0] != (notedTurn{Prompt: "reply"}) {
				t.Error("the agent was given something")
			}
			if len(s.m.NotesRead()) != 0 {
				t.Error("the room was told of notes")
			}
		})
	}
}

// A message that starts with `/` reaches its agent, or is refused, as it does without notes: nothing goes in front.
func TestACommandIsTheSameWithNotes(t *testing.T) {
	for _, a := range noteAgents {
		t.Run(a.agent, func(t *testing.T) {
			var seen [2][]notedTurn
			var ends [2]string
			for i, given := range [][]string{firstNotes, nil} {
				s := a.setup(t)
				s.startNoted(a.agent, a.model, "/ping now", given)
				entries := s.waitTurns(id, 1)
				seen[i], ends[i] = s.noted(), entries[len(entries)-1].Status
				if a.agent == AgentGrok && len(s.m.NotesRead()) != 0 {
					t.Error("the room was told of notes the agent was not given")
				}
			}
			if len(seen[0]) != len(seen[1]) || ends[0] != ends[1] {
				t.Fatalf("%d prompts and %s with notes, %d and %s without", len(seen[0]), ends[0], len(seen[1]), ends[1])
			}
			for i, with := range seen[0] {
				if with.Prompt != seen[1][i].Prompt || with.Front != "" {
					t.Error("the command isn't the one its owner wrote")
				}
			}
		})
	}
}

// Codex's own call to compact takes no notes: the next message does.
func TestCompactingCodexLeavesTheNotesForLater(t *testing.T) {
	s := newCodexSetup(t)
	s.startNoted(AgentCodex, "gpt-6.2-sol", "reply", []string{})
	s.waitTurns(id, 1)
	s.sendNoted("gpt-6.2-sol", "/compact", firstNotes)
	s.waitTurns(id, 2)
	if len(s.m.NotesRead()) != 0 {
		t.Error("the room was told of notes that were not given")
	}
	s.sendNoted("gpt-6.2-sol", "reply", firstNotes)
	s.waitTurns(id, 3)
	if read := s.m.NotesRead(); len(read) != 1 || read[0].Count != 2 {
		t.Error("the notes were not given after")
	}
}

// Claude Code records its instructions once per conversation, unless told not to by a flag an older one doesn't know:
// the installed one is asked, and no turn fails to find out.
func TestClaudeCodeIsAskedAboutItsFlag(t *testing.T) {
	flagged := func(s *setup, i int) bool { return slices.Contains(s.calls()[i].Args, claudeSnapshotFlag) }
	t.Run("known", func(t *testing.T) {
		s := newSetup(t)
		s.startNoted(AgentClaude, "default", "reply", firstNotes)
		s.waitTurns(id, 1)
		s.sendNoted("default", "reply", secondNotes)
		s.waitTurns(id, 2)
		if !flagged(s, 0) || !flagged(s, 1) || s.noted()[1].Front != "" {
			t.Error("the flag isn't used on each turn, or the notes are in the message too")
		}
	})
	t.Run("unknown", func(t *testing.T) {
		t.Setenv("MIMA_FAKE_CLAUDE_OLD", "1")
		s := newSetup(t)
		s.startNoted(AgentClaude, "default", "reply", firstNotes)
		s.waitTurns(id, 1)
		for i, given := range [][]string{firstNotes, secondNotes, {}} {
			s.sendNoted("default", "reply", given)
			s.waitTurns(id, i+2)
		}
		s.sendNoted("default", "/ping", firstNotes)
		s.waitTurns(id, 5)
		s.sendNoted("default", "reply", firstNotes)
		s.waitTurns(id, 6)
		first, second := notes.Block(firstNotes), notes.Block(secondNotes)
		want := []notedTurn{{"reply", "", first}, {"reply", "", first}, {"reply", second + "\n\n", second}, {"reply", notes.Gone + "\n\n", ""},
			{"/ping", "", first}, {"reply", first + "\n\n", first}}
		got := s.noted()
		for i := range want {
			if flagged(s, i) {
				t.Errorf("turn %d: a flag it doesn't know", i+1)
			}
			if i >= len(got) || got[i] != want[i] {
				t.Errorf("turn %d wasn't given what it should be", i+1)
			}
		}
		if read := s.m.NotesRead(); len(read) != 3 {
			t.Errorf("the room was told of %d readings, not 3", len(read))
		}
	})
	t.Run("no notes", func(t *testing.T) {
		s := newSetup(t)
		s.startNoted(AgentClaude, "default", "reply", []string{})
		s.waitTurns(id, 1)
		// The flag is there for Claude Code's own notes (decision 0133), with nothing of ours.
		if !flagged(s, 0) || slices.Contains(s.calls()[0].Args, "--append-system-prompt-file") {
			t.Error("a member with no note is given a file, or an old conversation keeps Claude Code's own notes")
		}
	})
}

// Two threads of two projects: what waits in one is given its own notes, whatever came for the other meanwhile.
func TestANoteStaysInItsThread(t *testing.T) {
	s := newSetup(t)
	s.startNoted(AgentClaude, "default", "reply", firstNotes)
	s.waitTurns(id, 1)
	s.m.At("").Noting(Noted{Notes: secondNotes}).StartAgent(AgentClaude, otherID, "~/code/api", false, "reply", "default", "accept-edits")
	s.waitTurns(otherID, 1)
	s.m.mu.Lock()
	kept, other := s.m.threads[id].memory, s.m.threads[otherID].memory
	s.m.mu.Unlock()
	if !slices.Equal(kept, firstNotes) || !slices.Equal(other, secondNotes) {
		t.Error("a thread took another's notes")
	}
}

// What a daemon that died left goes when the next one opens.
func TestALeftNotesFileGoes(t *testing.T) {
	s := newSetup(t)
	left := filepath.Join(s.m.notesDir(), "left.md")
	putFile(t, left, "invented")
	s.m.Close()
	s.open()
	if _, err := os.Stat(left); err == nil {
		t.Error("it is still there")
	}
}

// claudeHelps is a Claude Code whose help goes wrong: "fails" ends badly, "hangs" never ends, "held" leaves a child that
// keeps its output open. Each time it is asked is counted.
func claudeHelps(how, record string) int {
	if f, err := os.OpenFile(record+".helped", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString("x")
		_ = f.Close()
	}
	fmt.Println("  " + claudeSnapshotFlag + " <on|off>")
	switch how {
	case "fails":
		return 1
	case "hangs":
		time.Sleep(60 * time.Second)
	case "held":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "MIMA_FAKE_ROLE=sleeper", "MIMA_FAKE_PID="+record+".pid")
		child.Stdout = os.Stdout
		if child.Start() != nil {
			return 1
		}
		until(record + ".pid")
	}
	return 0
}

func (s *setup) helped() int {
	raw, _ := os.ReadFile(s.record + ".helped")
	return len(raw)
}

// A child that keeps the help's output open holds no turn, and what the help said is taken.
func TestAHeldHelpHoldsNoTurn(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE_HELP", "held")
	s := newSetup(t)
	t.Cleanup(func() {
		raw, _ := os.ReadFile(s.record + ".pid")
		if pid, err := strconv.Atoi(string(raw)); err == nil {
			if child, err := os.FindProcess(pid); err == nil {
				_ = child.Kill()
			}
		}
	})
	began := time.Now()
	s.startNoted(AgentClaude, "default", "reply", firstNotes)
	s.waitTurns(id, 1)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("the turn took %s", took)
	}
	if !slices.Contains(s.calls()[0].Args, claudeSnapshotFlag) {
		t.Error("what the help said is lost")
	}
}

// A help that fails is asked once for that program, not on each turn: the notes go as with an older Claude Code. Another
// program is asked again.
func TestAHelpThatFailsIsAskedOnce(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE_HELP", "fails")
	s := newSetup(t)
	s.startNoted(AgentClaude, "default", "reply", firstNotes)
	s.waitTurns(id, 1)
	s.sendNoted("default", "reply", secondNotes)
	s.waitTurns(id, 2)
	if got := s.helped(); got != 1 {
		t.Errorf("asked %d times", got)
	}
	if got := s.noted(); len(got) != 2 || got[1].Front == "" || got[1].Own == "" {
		t.Error("the changed notes were not given")
	}
	s.m.mu.Lock()
	s.m.claudeHelpOf.size++
	s.m.mu.Unlock()
	s.sendNoted("default", "reply", secondNotes)
	s.waitTurns(id, 3)
	if got := s.helped(); got != 2 {
		t.Errorf("another program: asked %d times in all", got)
	}
}

// Stop ends a help that hangs, and the program is asked again on the next turn: nothing says it can't answer.
func TestStopEndsAHelpThatHangs(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE_HELP", "hangs")
	s := newSetup(t)
	s.startNoted(AgentClaude, "default", "reply", firstNotes)
	s.until("the help", func() bool { return s.helped() == 1 })
	began := time.Now()
	s.m.Stop(id)
	if last := lastTurn(s.waitTurns(id, 1)); last.Status != StatusStopped || time.Since(began) > 5*time.Second {
		t.Errorf("the turn ended %s after %s", last.Status, time.Since(began))
	}
	s.quiet(id)
	t.Setenv("MIMA_FAKE_CLAUDE_HELP", "")
	s.sendNoted("default", "reply", firstNotes)
	s.waitTurns(id, 2)
	if calls := s.calls(); len(calls) != 1 || !slices.Contains(calls[0].Args, claudeSnapshotFlag) {
		t.Error("the program wasn't asked again")
	}
}
