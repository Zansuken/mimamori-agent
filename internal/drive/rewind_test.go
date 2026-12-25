package drive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

const (
	backOrderID = "2f6d1c1e-90a4-4d53-8a3e-1f0a5f3c7b21"
	undoOrderID = "b1c5b0a7-6f0e-4f3f-9b52-6a1d0e7c9f33"
)

// starts begins a remembering agent's thread.
func (s *setup) starts(agent string, worktree bool, prompt string) {
	s.m.StartAgent(agent, id, "~/code/api", worktree, prompt, "default", "accept-edits")
}

func (s *setup) says(prompt string) { s.m.Send(id, prompt, "default", "accept-edits") }

func (s *setup) goBack(to int, files bool, prompt string) {
	s.m.At("").RewindOnce(newUUID(), id, to, files, prompt, "default", "accept-edits")
}

func (s *setup) undoes(to int) { s.m.UndoOnce(newUUID(), id, to) }

// turned waits for n turns and for the thread to be quiet, and returns its entries.
func (s *setup) turned(n int) []Entry {
	s.t.Helper()
	s.waitTurns(id, n)
	s.quiet(id)
	return s.waitTurns(id, n)
}

// knows is the last reply: every prompt the agent remembers.
func knows(entries []Entry) string {
	for _, e := range slices.Backward(entries) {
		if e.Kind == KindText {
			return e.Text
		}
	}
	return ""
}

// at is the number of the entry with this kind and text.
func at(t *testing.T, entries []Entry, kind, text string) int {
	t.Helper()
	i := slices.IndexFunc(entries, func(e Entry) bool { return e.Kind == kind && e.Text == text })
	if i < 0 {
		t.Fatalf("no %s %q in %+v", kind, text, entries)
	}
	return i
}

func rewinds(entries []Entry) []Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return e.Kind != KindRewind })
}

func why(e Entry) string {
	if e.Error == nil {
		return ""
	}
	return *e.Error
}

// A thread goes back in a copy of its conversation: the agent no longer knows what came after, no entry changes, and
// what it goes back from stays as it was. Undo returns to it (decision 0116).
func TestAThreadGoesBack(t *testing.T) {
	for _, agent := range []string{AgentClaude, AgentAntigravity, AgentCodex, AgentOpenCode} {
		t.Run(agent, func(t *testing.T) {
			s := remembering(t, agent)
			s.starts(agent, false, "do know PLUM")
			s.turned(1)
			s.says("do know CEDAR")
			before := s.turned(2)
			if got := knows(before); got != "do know PLUM|do know CEDAR" {
				t.Fatalf("it remembers %q", got)
			}
			if got := []string{before[2].Back, before[5].Back}; got[0] != BackTalk || got[1] != BackTalk {
				t.Fatalf("its turns say %q: %+v", got, before)
			}
			memory, _ := os.ReadFile(transcriptOf(s.home, id))
			held := memories(s.home)

			to := at(t, before, KindPrompt, "do know CEDAR")
			s.goBack(to, false, "do know OAK")
			after := s.turned(3)
			if got := knows(after); got != "do know PLUM|do know OAK" {
				t.Errorf("after going back it remembers %q", got)
			}
			if got := kinds(after); got != "prompt,text,turn,prompt,text,turn,rewind,prompt,text,turn" {
				t.Errorf("entries: %s", got)
			}
			if !slices.EqualFunc(before, after[:len(before)], sameEntry) {
				t.Errorf("an entry changed: %+v", after)
			}
			if e := after[6]; e.To != to || e.Files != FilesKept || e.Undo || e.Error != nil {
				t.Errorf("the rewind says %+v", e)
			}
			if now, _ := os.ReadFile(transcriptOf(s.home, id)); !bytes.Equal(memory, now) {
				t.Error("the transcript it went back from changed")
			}
			for session, was := range held {
				if !slices.Equal(was, memories(s.home)[session]) {
					t.Errorf("the conversation %s changed", session)
				}
			}

			// It goes on in the copy, then back again, to a point of before the copy.
			s.says("do know FIG")
			if got := knows(s.turned(4)); got != "do know PLUM|do know OAK|do know FIG" {
				t.Errorf("it goes on with %q", got)
			}
			s.goBack(0, false, "do know LIME")
			entries := s.turned(5)
			if got := knows(entries); got != "do know LIME" {
				t.Errorf("back at the start it remembers %q", got)
			}
			rewind := len(entries) - 4
			s.undoes(rewind)
			s.quiet(id)
			entries = s.turned(5)
			if e := entries[len(entries)-1]; e.Kind != KindRewind || e.To != rewind || !e.Undo || e.Error != nil {
				t.Fatalf("the undo says %+v", e)
			}
			s.says("do know NEXT")
			if got := knows(s.turned(6)); got != "do know PLUM|do know OAK|do know FIG|do know NEXT" {
				t.Errorf("after Undo it remembers %q", got)
			}
			// Another message came: too late to undo what the first rewind did.
			s.undoes(6)
			s.quiet(id)
			entries = s.turned(6)
			if e := entries[len(entries)-1]; e.Kind != KindRewind || why(e) != backTooLate {
				t.Errorf("a late undo says %+v", e)
			}
		})
	}
}

func sameEntry(a, b Entry) bool {
	one, _ := json.Marshal(a)
	other, _ := json.Marshal(b)
	return bytes.Equal(one, other)
}

// Points are kept across a restart of the daemon.
func TestGoingBackAfterARestart(t *testing.T) {
	for _, agent := range []string{AgentClaude, AgentCodex, AgentOpenCode} {
		t.Run(agent, func(t *testing.T) {
			s := remembering(t, agent)
			s.starts(agent, false, "do know PLUM")
			s.turned(1)
			s.says("do know CEDAR")
			s.turned(2)
			s.m.Close()
			s.open()
			s.m.opts.Codex = os.Executable
			s.goBack(3, false, "do know OAK")
			entries := s.turned(3)
			if got := knows(entries); got != "do know PLUM|do know OAK" {
				t.Errorf("it remembers %q", got)
			}
			s.m.Close()
			s.open()
			s.m.opts.Codex = os.Executable
			s.undoes(6)
			s.quiet(id)
			s.says("do know FIG")
			if got := knows(s.turned(4)); got != "do know PLUM|do know CEDAR|do know FIG" {
				t.Errorf("after Undo it remembers %q", got)
			}
		})
	}
}

// Claude Code goes on in a session of its own: its hooks are given the thread's id with the session it stands for, and
// what its copy holds from before is under a floor, counted and shared never (decisions 0065 and 0099).
func TestAClaudeThreadKeepsItsNameAfterGoingBack(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.starts(AgentClaude, false, "do know PLUM")
	s.turned(1)
	s.says("do know CEDAR")
	s.turned(2)
	s.goBack(3, false, "do know OAK")
	s.turned(3)
	s.says("do know FIG")
	s.turned(4)

	calls := s.calls()
	if first := calls[0]; first.Driven != id || first.Thread != "" || first.Session != "" {
		t.Errorf("before going back its hooks are given %+v", first)
	}
	back, next := calls[2], calls[3]
	session := sessionOf(back.Args)
	if session == id || !ValidID(session) {
		t.Fatalf("it went on in %q", session)
	}
	args := strings.Join(back.Args, " ")
	if !strings.Contains(args, "--resume "+id+" --fork-session --session-id "+session+" --resume-session-at ") {
		t.Errorf("started with %s", args)
	}
	for _, call := range []invocation{back, next} {
		if call.Thread != id || call.Session != session || call.Driven != id {
			t.Errorf("its hooks are given %q, %q, %q", call.Thread, call.Session, call.Driven)
		}
	}
	if args := strings.Join(next.Args, " "); !strings.Contains(args, "--resume "+session) || strings.Contains(args, "--fork") {
		t.Errorf("then started with %s", args)
	}
	if _, ok := floor.At(s.home, session); !ok {
		t.Error("no floor under the copy")
	}
	if _, ok := floor.At(s.home, id); ok {
		t.Error("a floor under the thread's own session")
	}
}

// treeOfFiles is every file of a folder and what it holds, but .git.
func treeOfFiles(t *testing.T, dir string) string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		if !d.IsDir() {
			raw, _ := os.ReadFile(path)
			name, _ := filepath.Rel(dir, path)
			all = append(all, filepath.ToSlash(name)+"="+strings.TrimSpace(string(raw)))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(all, " ")
}

// A worktree's files go back with the thread, or stay: the branch, its commits, the remote and what Git ignores do not
// move. What was there comes back with Undo (decision 0116).
func TestFilesGoBack(t *testing.T) {
	s := newRepo(t).remembers(AgentClaude)
	remote := filepath.Join(s.home, "remote.git")
	s.git(s.folder, "init", "-q", "--bare", remote)
	s.git(s.folder, "remote", "add", "origin", remote)
	s.git(s.folder, "push", "-q", "origin", "dev")

	s.starts(AgentClaude, true, "do write a.txt one; write old.txt old; write node_modules/m.js one")
	s.turned(1)
	s.says("do write a.txt two; remove old.txt; write new.txt new; write node_modules/m.js two; commit; write late.txt late")
	entries := s.turned(2)
	if entries[2].Back != BackFiles || entries[5].Back != BackFiles {
		t.Fatalf("its turns say %+v", entries)
	}
	tree := s.tree()
	s.git(tree, "push", "-q", "origin", "HEAD")
	head, refs := s.git(tree, "rev-parse", "HEAD"), s.git(remote, "for-each-ref")
	branch := s.git(tree, "branch", "--show-current")
	present := treeOfFiles(t, tree)

	// Kept: no file changes.
	s.goBack(3, false, "do know KEPT")
	s.turned(3)
	if got := treeOfFiles(t, tree); got != present {
		t.Errorf("files kept: %s", got)
	}
	s.undoes(6)
	s.quiet(id)

	s.goBack(3, true, "do write a.txt three")
	entries = s.turned(4)
	back := rewinds(entries)[2]
	if back.Files != FilesRestored || back.Error != nil {
		t.Fatalf("the rewind says %+v", back)
	}
	if got := treeOfFiles(t, tree); got != ".gitignore=node_modules a.txt=three node_modules/m.js=two old.txt=old" {
		t.Errorf("files put back: %s", got)
	}
	same := func(when string) {
		t.Helper()
		if got := s.git(tree, "rev-parse", "HEAD"); got != head {
			t.Errorf("%s: the branch moved", when)
		}
		if got := s.git(tree, "branch", "--show-current"); got != branch {
			t.Errorf("%s: on another branch", when)
		}
		if got := s.git(remote, "for-each-ref"); got != refs {
			t.Errorf("%s: the remote has\n%s", when, got)
		}
	}
	same("after going back")
	if got := s.git(tree, "status", "--porcelain"); got != "M a.txt\n D new.txt\n?? old.txt" {
		t.Errorf("left to commit:\n%s", got)
	}
	// Ignored files are where they are left, and the message it brought was given.
	if got := knows(entries); !strings.HasSuffix(got, "|do write a.txt three") || strings.Contains(got, "late") {
		t.Errorf("it remembers %q", got)
	}

	number := len(entries) - 4
	s.undoes(number)
	s.quiet(id)
	entries = s.turned(4)
	if e := entries[len(entries)-1]; !e.Undo || e.Files != FilesRestored || e.Error != nil {
		t.Fatalf("the undo says %+v", e)
	}
	if got := treeOfFiles(t, tree); got != present {
		t.Errorf("after Undo: %s", got)
	}
	same("after Undo")

	// One snapshot per turn, and one of what was there each time.
	found := s.git(s.folder, "for-each-ref", "--format=%(refname)", "refs/mimamori/")
	turns, backs := strings.Count(found, turnRefs(id)), strings.Count(found, backRefs(id))
	if turns != 4 || backs != 4 || len(strings.Fields(found)) != 8 {
		t.Errorf("snapshots:\n%s", found)
	}
	s.git(tree, "push", "-q", "origin", "HEAD")
	same("after another push")

	// They go with the thread.
	s.put(filepath.Join(tree, "late.txt"), "late\n")
	s.git(tree, "add", "-A")
	s.git(tree, "commit", "-qm", "late")
	s.git(tree, "push", "-q", "origin", "HEAD")
	s.m.Rest(id, false)
	s.quiet(id)
	if exists(tree) || s.git(s.folder, "for-each-ref", "refs/mimamori/") == "" {
		t.Error("an archived thread keeps its snapshots, not its worktree")
	}
	s.m.Rest(id, true)
	s.quiet(id)
	if got := s.git(s.folder, "for-each-ref", "refs/mimamori/"); got != "" {
		t.Errorf("left once it is gone: %s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(s.m.dir(), id+"*")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

// Asked for what can't be, or at the wrong time, nothing changes and the thread says why; the message it came with is
// shown, and never given to the agent.
func TestAThreadThatCantGoBackSaysWhy(t *testing.T) {
	refused := func(t *testing.T, s *setup, want string) {
		t.Helper()
		s.waitTurns(id, 1)
		s.quiet(id)
		var entries []Entry
		s.until("the refusal", func() bool {
			entries = s.entries(id)
			return len(rewinds(entries)) > 0 && entries[len(entries)-1].Kind == KindTurn
		})
		s.quiet(id)
		n := len(entries)
		if got := kinds(entries[n-3:]); got != "rewind,prompt,turn" {
			t.Fatalf("entries: %s", kinds(entries))
		}
		if e := entries[n-3]; why(e) != want || e.Files != FilesKept {
			t.Errorf("the rewind says %+v: %s", e, why(e))
		}
		if e := entries[n-2]; e.Text != "do know OAK" {
			t.Errorf("the message: %+v", e)
		}
		if e := entries[n-1]; e.Status != StatusFailed || e.Back != "" || why(e) != notBack && why(e) != want {
			t.Errorf("the turn: %+v", e)
		}
		if raw, _ := os.ReadFile(s.record); bytes.Contains(raw, []byte("do know OAK")) {
			t.Error("the agent was given the message")
		}
	}
	started := func(t *testing.T, agent string) *setup {
		s := remembering(t, agent)
		s.starts(agent, false, "do know PLUM")
		s.turned(1)
		return s
	}
	t.Run("no such point", func(t *testing.T) {
		s := started(t, AgentClaude)
		s.goBack(1, false, "do know OAK")
		refused(t, s, backNoPlace)
	})
	t.Run("files in a folder", func(t *testing.T) {
		s := started(t, AgentClaude)
		s.goBack(0, true, "do know OAK")
		refused(t, s, backNoPlace)
	})
	t.Run("not on this machine", func(t *testing.T) {
		s := remembering(t, AgentClaude)
		s.goBack(0, false, "do know OAK")
		refused(t, s, notHere)
	})
	t.Run("a turn running", func(t *testing.T) {
		s := started(t, AgentClaude)
		s.says("do wait")
		s.goBack(0, false, "do know OAK")
		s.put(filepath.Join(s.home, "go"), "")
		s.waitTurns(id, 3)
		refused(t, s, backBusy)
		s.says("do know FIG")
		if got := knows(s.turned(4)); got != "do know PLUM|do wait|do know FIG" {
			t.Errorf("then it remembers %q", got)
		}
	})
	t.Run("the team's rules", func(t *testing.T) {
		s := started(t, AgentClaude)
		s.m.At("").Under(&Rules{Mode: "plan"}).RewindOnce(newUUID(), id, 0, false, "do know OAK", "default", "accept-edits")
		refused(t, s, modeForbidden)
	})
	t.Run("a place Claude Code lost", func(t *testing.T) {
		s := started(t, AgentClaude)
		s.says("do know CEDAR")
		s.turned(2)
		s.noTranscripts()
		s.goBack(3, false, "do know OAK")
		refused(t, s, backNoCopy)
	})
	t.Run("an Antigravity that copies everything", func(t *testing.T) {
		s := started(t, AgentAntigravity)
		s.says("do know CEDAR")
		s.turned(2)
		t.Setenv("MIMA_FAKE_AGY_BROKEN", "deaf")
		s.goBack(3, false, "do know OAK")
		refused(t, s, backNoCopy)
	})
	t.Run("an OpenCode that lost the message", func(t *testing.T) {
		s := started(t, AgentOpenCode)
		s.says("do know CEDAR")
		s.turned(2)
		if err := os.WriteFile(memoryPath(s.home), []byte(`{"oc-1":[{"ID":"x","Role":"user"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		s.goBack(3, false, "do know OAK")
		refused(t, s, backNoCopy)
	})
	for agent := range map[string]bool{AgentPi: true, AgentGrok: true} {
		t.Run(agent, func(t *testing.T) {
			s := newSetup(t)
			s.m.threads[id] = &thread{id: id, state: state{Agent: agent, Path: "~/code/api", Dir: s.folder}}
			s.goBack(0, false, "do know OAK")
			refused(t, s, backAgent)
		})
	}
}

// Claude Code makes its copy as the turn starts: when it can't, the thread is as it was, its files too.
func TestACopyThatFailsAtTheStartIsUndone(t *testing.T) {
	s := newRepo(t).remembers(AgentClaude)
	s.starts(AgentClaude, true, "do write a.txt one")
	s.turned(1)
	s.says("do write a.txt two")
	s.turned(2)
	t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "1")
	s.goBack(3, true, "do write a.txt three")
	entries := s.turned(3)
	if got := kinds(entries[6:]); got != "rewind,prompt,rewind,turn" {
		t.Fatalf("entries: %s: %s", kinds(entries), why(entries[6])+why(entries[8]))
	}
	if e := entries[8]; !e.Undo || e.To != 6 || e.Files != FilesRestored || e.Error != nil {
		t.Errorf("it undid it: %+v", e)
	}
	if e := entries[9]; why(e) != noCopy || e.Back != "" {
		t.Errorf("the turn: %+v", e)
	}
	if got := treeOfFiles(t, s.tree()); !strings.Contains(got, "a.txt=two") {
		t.Errorf("files: %s", got)
	}
	s.says("do know FIG")
	if got := knows(s.turned(4)); got != "do write a.txt one|do write a.txt two|do know FIG" {
		t.Errorf("it remembers %q", got)
	}
}

// A daemon that ended while a thread went back says so, with the message that came with it.
func TestGoingBackCutByTheDaemonsEnd(t *testing.T) {
	for _, files := range []bool{false, true} {
		t.Run(fmt.Sprint(files), func(t *testing.T) {
			s := remembering(t, AgentClaude)
			s.starts(AgentClaude, false, "do know PLUM")
			s.turned(1)
			s.m.mu.Lock()
			th := s.m.threads[id]
			th.points.Going = &going{To: 0, Files: files, Prompt: &Entry{Kind: KindPrompt, At: stamp(s.m.opts.Now()), Text: "do know OAK", Model: "default", Mode: "ask"}}
			th.state.Running = true
			s.m.savePoints(th)
			s.m.save(th)
			s.m.mu.Unlock()
			s.m.Close()
			s.open()
			entries := s.waitTurns(id, 2)
			if got := kinds(entries[3:]); got != "rewind,prompt,turn" {
				t.Fatalf("entries: %s", kinds(entries))
			}
			want := backStopped
			if files {
				want = backCut
			}
			if e := entries[3]; why(e) != want {
				t.Errorf("the rewind says %q", why(e))
			}
			if e := entries[5]; why(e) != serveStopped || e.Back != "" {
				t.Errorf("the turn: %+v", e)
			}
		})
	}
}

// A message sent into a turn is no point, and what the agent did after its last words has no name to go back to.
func TestATurnWithNoPlaceIsNoPoint(t *testing.T) {
	s := remembering(t, AgentAntigravity)
	s.starts(AgentAntigravity, false, "do know PLUM")
	s.turned(1)
	s.says("do silent work")
	s.turned(2)
	s.says("do know CEDAR")
	entries := s.turned(3)
	var backs []string
	for _, e := range entries {
		if e.Kind == KindTurn {
			backs = append(backs, e.Back)
		}
	}
	if !slices.Equal(backs, []string{BackTalk, BackTalk, ""}) {
		t.Errorf("its turns say %q", backs)
	}
}

// The first message of a thread that continues a terminal's session goes back to a copy of that session as it was, and
// the terminal's own messages are no point (decision 0099).
func TestAContinuedThreadGoesBackToItsFirstMessage(t *testing.T) {
	s := remembering(t, AgentClaude)
	path := transcriptOf(s.home, terminalID)
	last := newUUID()
	folder, _ := json.Marshal(s.folder)
	s.put(path, `{"type":"user","uuid":"`+newUUID()+`","cwd":`+string(folder)+`,"text":"do know TERMINAL","message":{"role":"user","content":"do know TERMINAL"}}`+"\n"+
		`{"type":"assistant","uuid":"`+last+`","message":{"id":"m","model":"claude-haiku-5-5","content":[{"type":"text","text":"ok"}]}}`+"\n")
	before, _ := os.ReadFile(path)
	s.m.StartSession(id, "~/code/api", terminalID, "do know PLUM", "default", "accept-edits")
	entries := s.turned(1)
	if got := knows(entries); got != "do know TERMINAL|do know PLUM" {
		t.Fatalf("it remembers %q", got)
	}
	s.goBack(at(t, entries, KindPrompt, "do know TERMINAL"), false, "do know NO")
	entries = s.turned(2)
	if got := rewinds(entries); len(got) != 1 || why(got[0]) != backNoPlace {
		t.Errorf("back before its first message: %+v", got)
	}
	s.goBack(at(t, entries, KindPrompt, "do know PLUM"), false, "do know OAK")
	if got := knows(s.turned(3)); got != "do know TERMINAL|do know OAK" {
		t.Errorf("back at its first message it remembers %q", got)
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(before, now) {
		t.Error("the terminal's transcript changed")
	}
}

// One order, one move: a command that comes again changes nothing. And a stop ends going back as it ends a turn.
func TestAnOrderToGoBackIsTakenOnce(t *testing.T) {
	s := remembering(t, AgentClaude)
	s.starts(AgentClaude, false, "do know PLUM")
	s.turned(1)
	for range 2 {
		s.m.At("").RewindOnce(backOrderID, id, 0, false, "do know OAK", "default", "accept-edits")
		s.turned(2)
	}
	for range 2 {
		s.m.UndoOnce(undoOrderID, id, 3)
		s.quiet(id)
	}
	if got := kinds(s.turned(2)); got != "prompt,text,turn,rewind,prompt,text,turn,rewind" {
		t.Errorf("entries: %s", got)
	}
}

// Going back ends the watch on the pull request, which would push what was put back (decision 0110).
func TestGoingBackEndsTheWatch(t *testing.T) {
	w := newWatch(t, passed)
	w.remember()
	w.says("do know PLUM")
	w.turned(2)
	w.says("do know CEDAR")
	entries := w.turned(3)
	if w.watch() == nil {
		t.Fatal("no watch")
	}
	w.goBack(at(t, entries, KindPrompt, "do know CEDAR"), true, "do know OAK")
	entries = w.turned(4)
	if got := rewinds(entries); len(got) != 1 || got[0].Error != nil {
		t.Fatalf("the rewind says %+v: %s", got, why(got[0]))
	}
	if w.watch() != nil {
		t.Error("still watched")
	}
}

// Another entry may come while the files move, such as an Undo refused meanwhile: the way back is still the rewind's.
func TestUndoNamesTheRewindItUndoes(t *testing.T) {
	s := newRepo(t).remembers(AgentClaude)
	s.starts(AgentClaude, true, "do know PLUM")
	s.turned(1)
	s.says("do know CEDAR")
	before := s.turned(2)
	s.m.mu.Lock()
	thread := s.m.threads[id]
	s.m.mu.Unlock()
	s.goBack(at(t, before, KindPrompt, "do know CEDAR"), true, "do know OAK")
	// The files take several runs of git to move: this one comes in between.
	for deadline := time.Now().Add(15 * time.Second); ; runtime.Gosched() {
		s.m.mu.Lock()
		moving := thread.points.Going != nil && thread.points.Going.Files
		s.m.mu.Unlock()
		if moving {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("its files never moved")
		}
	}
	s.undoes(0)
	after := s.turned(3)
	all := rewinds(after)
	if len(all) != 2 || why(all[0]) != backBusy || why(all[1]) != "" {
		t.Fatalf("rewinds %+v", all)
	}
	s.undoes(slices.IndexFunc(after, func(e Entry) bool { return e.Kind == KindRewind && e.Error == nil }))
	s.until("undone", func() bool { return len(rewinds(s.entries(id))) == 3 })
	s.quiet(id)
	if last := rewinds(s.entries(id))[2]; !last.Undo || why(last) != "" {
		t.Errorf("undo says %+v: %s", last, why(last))
	}
}

// runs waits for the thread's agent to run.
func (s *setup) runs() {
	s.t.Helper()
	s.until("its agent to run", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return s.m.threads[id].cmd != nil
	})
}

// A ship commits what is in the folder: none starts while files are being put back, and none that runs is overtaken.
func TestNothingShipsWhileAThreadGoesBack(t *testing.T) {
	s := newRepo(t).remembers(AgentClaude)
	// The ship commits: it needs an author, which a machine without a Git identity doesn't give.
	s.git(s.folder, "config", "user.name", "t")
	s.git(s.folder, "config", "user.email", "t@t")
	s.starts(AgentClaude, true, "do write a.txt one")
	s.turned(1)
	s.says("do write a.txt two")
	s.turned(2)
	head := s.git(s.tree(), "rev-parse", "HEAD")
	s.m.mu.Lock()
	th := s.m.threads[id]
	s.m.mu.Unlock()
	refused := func(when string) {
		t.Helper()
		s.m.ShipOnce(newUUID(), id, order)
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		if got := th.state.Ship; th.shipping || got == nil || got.Failure == nil || got.Failure.Detail != shipBack {
			t.Errorf("%s, a ship: %+v", when, got)
		}
	}

	// It waits for the folder, before anything moves.
	th.tree.Lock()
	s.goBack(3, true, "do wait")
	refused("going back")
	th.tree.Unlock()
	s.until("the copy", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return th.state.Started && th.state.Session != "" && th.state.Fork == nil
	})
	if got := s.git(s.tree(), "rev-parse", "HEAD"); got != head {
		t.Error("something was committed")
	}
	// Its agent works in the copy: a ship is as during any turn.
	s.m.ShipOnce(newUUID(), id, order)
	var got *ShipFailure
	s.until("the ship", func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		got = th.state.Ship.Failure
		return !th.shipping
	})
	if got == nil || got.Code != ship.NoRemote {
		t.Errorf("once back, a ship: %+v", got)
	}
	s.put(filepath.Join(s.home, "go"), "")
	if got := rewinds(s.turned(3)); len(got) != 1 || got[0].Error != nil || got[0].Files != FilesRestored {
		t.Fatalf("the rewind says %+v", got)
	}

	th.tree.Lock()
	s.undoes(6)
	refused("undoing it")
	th.tree.Unlock()
	s.quiet(id)

	// One that started all the same is seen right before the files move.
	th.tree.Lock()
	s.goBack(3, true, "do know OAK")
	s.m.mu.Lock()
	th.shipping = true
	s.m.mu.Unlock()
	th.tree.Unlock()
	entries := s.waitTurns(id, 4)
	s.m.mu.Lock()
	th.shipping = false
	s.m.mu.Unlock()
	if got := rewinds(entries); why(got[len(got)-1]) != backShipping {
		t.Errorf("the rewind says %q", why(got[len(got)-1]))
	}
}

// Why a thread did not go back leaves the machine: one line, masked, no longer than the contract's, and no path.
func TestWhyAThreadDidNotGoBackNamesNoPath(t *testing.T) {
	s := newRepo(t).remembers(AgentClaude)
	s.starts(AgentClaude, true, "do know PLUM")
	s.turned(1)
	// Its branch is taken elsewhere: Git says where.
	tree := s.tree()
	branch := s.git(tree, "branch", "--show-current")
	s.git(s.folder, "worktree", "remove", "--force", tree)
	s.git(s.folder, "worktree", "add", "-q", filepath.Join(s.home, "elsewhere"), branch)
	s.goBack(0, true, "do know OAK")
	got := rewinds(s.turned(2))
	if len(got) != 1 || why(got[0]) != "could not make the worktree again" {
		t.Errorf("the rewind says %+v: %s", got, why(got[0]))
	}

	long := "ghp_" + strings.Repeat("a1B2", 9) + " " + strings.Repeat("é", 2*MaxTurnError) + "\nmore"
	s.m.mu.Lock()
	s.m.emit(s.m.threads[id], Entry{Kind: KindRewind, At: stamp(s.m.opts.Now()), Files: FilesKept, Error: &long})
	s.m.mu.Unlock()
	entries := s.entries(id)
	if said := why(entries[len(entries)-1]); Length(said) > MaxTurnError || strings.Contains(said, "ghp_") || strings.Contains(said, "\n") {
		t.Errorf("%d characters: %.60s", Length(said), said)
	}
}

// Its copy is not made until Claude Code's first line: a turn that never started it leaves the copy to the next message,
// and that one too returns the thread to what it was when the copy can't be made.
func TestACopyThatFailsLaterIsUndone(t *testing.T) {
	unstarted := func(t *testing.T, s *setup, turns int, act func()) {
		t.Helper()
		claude := s.m.opts.Claude
		s.m.opts.Claude = func() (string, error) { return "", os.ErrNotExist }
		act()
		entries := s.turned(turns)
		if e := entries[len(entries)-1]; why(e) != notInstalled {
			t.Fatalf("the turn: %+v", e)
		}
		s.m.opts.Claude = claude
	}
	begin := func(t *testing.T) *setup {
		s := newRepo(t).remembers(AgentClaude)
		s.starts(AgentClaude, true, "do write a.txt one")
		s.turned(1)
		s.says("do write a.txt two")
		s.turned(2)
		s.says("do write a.txt three")
		s.turned(3)
		return s
	}
	returns := func(t *testing.T, s *setup, turns, to int) {
		t.Helper()
		entries := s.turned(turns)
		if got := kinds(entries[len(entries)-3:]); got != "prompt,rewind,turn" {
			t.Fatalf("entries: %s", kinds(entries))
		}
		if e := entries[len(entries)-2]; !e.Undo || e.To != to || e.Files != FilesRestored || e.Error != nil {
			t.Errorf("it undid %+v, want %d", e, to)
		}
		if e := entries[len(entries)-1]; why(e) != noCopy || e.Back != "" {
			t.Errorf("the turn: %+v", e)
		}
	}
	whole := func(t *testing.T, s *setup, turns int) {
		t.Helper()
		if got := treeOfFiles(t, s.tree()); !strings.Contains(got, "a.txt=three") {
			t.Errorf("files: %s", got)
		}
		t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "")
		s.says("do know FIG")
		if got := knows(s.turned(turns)); got != "do write a.txt one|do write a.txt two|do write a.txt three|do know FIG" {
			t.Errorf("it remembers %q", got)
		}
	}

	t.Run("by the next message", func(t *testing.T) {
		s := begin(t)
		unstarted(t, s, 4, func() { s.goBack(3, true, "do write a.txt four") })
		// Another message came: the member can't undo it any more.
		unstarted(t, s, 5, func() { s.says("do know ELM") })
		s.undoes(9)
		s.quiet(id)
		entries := s.turned(5)
		if e := entries[len(entries)-1]; why(e) != backTooLate {
			t.Errorf("the undo says %+v", e)
		}
		t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "1")
		s.says("do know OAK")
		returns(t, s, 6, 9)
		whole(t, s, 7)
	})
	t.Run("after going back twice", func(t *testing.T) {
		s := begin(t)
		unstarted(t, s, 4, func() { s.goBack(6, true, "do write a.txt four") })
		t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "1")
		s.goBack(3, true, "do write a.txt five")
		returns(t, s, 5, 12)
		s.says("do know OAK")
		returns(t, s, 6, 9)
		whole(t, s, 7)
	})
	t.Run("stopped before its first line", func(t *testing.T) {
		s := begin(t)
		t.Setenv("MIMA_FAKE_CLAUDE_HANGS", "1")
		s.goBack(3, true, "do write a.txt four")
		s.runs()
		s.m.Stop(id)
		entries := s.turned(4)
		if got := kinds(entries[9:]); got != "rewind,prompt,rewind,turn" || entries[12].Status != StatusStopped {
			t.Errorf("entries: %s: %+v", got, entries[len(entries)-1])
		}
		t.Setenv("MIMA_FAKE_CLAUDE_HANGS", "")
		whole(t, s, 5)
	})
	t.Run("with a message waiting", func(t *testing.T) {
		s := begin(t)
		t.Setenv("MIMA_FAKE_CLAUDE_HANGS", "1")
		t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "1")
		s.goBack(3, true, "do write a.txt four")
		s.runs()
		t.Setenv("MIMA_FAKE_CLAUDE_HANGS", "")
		t.Setenv("MIMA_FAKE_CLAUDE_NOCOPY", "")
		s.says("do know FIG")
		s.put(filepath.Join(s.home, "go"), "")
		if got := knows(s.turned(5)); got != "do write a.txt one|do write a.txt two|do write a.txt three|do know FIG" {
			t.Errorf("it remembers %q", got)
		}
	})
}
