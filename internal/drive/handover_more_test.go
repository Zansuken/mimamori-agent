package drive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What else a handover holds, and what of it stays on this computer (decision 0131 as amended).

func (s *setup) handoverOf(thread string) Handover {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.handover(s.m.threads[thread])
}

// The latest message is there when it isn't the first, after the acks and a restart; what Mimamori wrote for a switch
// never is.
func TestTheLatestMessageIsHandedOver(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply first", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.SendOnce(msgA, id, "limit now the declined cards", "default", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.ackAll(id)
	s.m.Close()
	s.open()
	s.m.opts.Codex = os.Executable
	s.switchTo(id, AgentCodex, "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	text := firstPrompt(t, told)
	if got := section(text, "The request"); got != "reply first" {
		t.Errorf("request %q", got)
	}
	if got := section(text, "The latest message before this change"); got != "limit now the declined cards" {
		t.Errorf("latest %q, in %q", got, text)
	}
	// A second change: "Continue the work." is nobody's message.
	if h := s.handoverOf(id); h.Latest != "limit now the declined cards" || h.Request != "reply first" {
		t.Errorf("after the switch %+v", h)
	}
	// The first message alone has no latest one.
	s.m.Start(otherID, "~/code/api", false, "reply once", "default", "ask")
	s.waitTurns(otherID, 1)
	s.quiet(otherID)
	if h := s.handoverOf(otherID); h.Latest != "" {
		t.Errorf("latest %q", h.Latest)
	}
}

// A lead's open helpers: the new agent is told their numbers, names and states; the thread's entry only how many, since a
// teammate may not open them. A helper stopped on a limit reads as any other that doesn't work.
func TestALeadsHelpersAreToldToTheAgentAlone(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	lead := &thread{id: id}
	keeps(lead)(Entry{Kind: KindPrompt, Text: "ship it"})
	m.threads[id] = lead
	m.threads[otherID] = &thread{id: otherID, busy: true, state: state{Lead: id, Number: 1, Name: "Private-Form-Helper", Task: "do the form"}}
	m.threads[thirdID] = &thread{id: thirdID, state: state{Lead: id, Number: 2, Task: "the limited task",
		Last: &helperResult{Status: StatusFailed}, Limit: &limitState{Resets: resetsAt.UnixMilli()}, Withheld: &helperResult{}}}
	m.threads[fourthID] = &thread{id: fourthID, state: state{Lead: id, Number: 3, Name: "put away", Rest: "archived"}}
	h := m.handover(lead)
	same := func(s string) string { return s }
	told, kept := h.told(AgentClaude, same), h.Text(AgentClaude)
	for _, line := range []string{`- Helper 1, "Private-Form-Helper": working.`, `- Helper 2, "the limited task": not working now.`} {
		if !strings.Contains(told, line) {
			t.Errorf("%q isn't in %q", line, told)
		}
	}
	if strings.Contains(told, "put away") {
		t.Errorf("an archived helper: %q", told)
	}
	helpers := told[strings.Index(told, "## Your helpers"):]
	for _, hint := range []string{"reset", "usage", "failed", "plan"} {
		if strings.Contains(helpers, hint) {
			t.Errorf("%q hints at a limit: %q", hint, helpers)
		}
	}
	if strings.Contains(kept, "Private-Form-Helper") || strings.Contains(kept, "limited task") || strings.Contains(kept, "working") ||
		!strings.Contains(kept, "2 open helpers") {
		t.Errorf("the thread's text %q", kept)
	}
}

// Only what is still there, whole and this thread's is passed on; what is gone, and images, are counted and never named.
func TestOnlyFilesStillThereArePassedOn(t *testing.T) {
	s := newSetup(t)
	withFiles(t, s)
	image := Image{ID: msgB, Type: "image/png"}
	s.m.At("").With([]File{logFile, csvFile}).StartAgent(AgentClaude, id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	s.m.emit(s.m.threads[id], Entry{Kind: KindPrompt, Text: "look", Images: []Image{image}, Attached: []File{logFile}})
	s.m.mu.Unlock()
	if err := os.Remove(s.m.filePath(id, csvFile)); err != nil {
		t.Fatal(err)
	}
	h := s.handoverOf(id)
	if len(h.Passed) != 1 || h.Passed[0].path != s.m.filePath(id, logFile) || h.Files != 1 || h.Images != 1 {
		t.Fatalf("handover %+v", h)
	}
	told := h.told(AgentClaude, func(s string) string { return s })
	if strings.Contains(told, "Relev") || !strings.Contains(told, "1 image and 1 file that can't be passed on") {
		t.Errorf("told %q", told)
	}
	// Something else in its place is not the file.
	path := s.m.filePath(id, logFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("another size"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h := s.handoverOf(id); len(h.Passed) != 0 || h.Files != 2 {
		t.Errorf("handover %+v", h)
	}
}

// What going back took away is not handed over, and undoing it brings it back.
func TestTheHandoverFollowsGoingBack(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := keeps(th)
	add(Entry{Kind: KindPrompt, Text: "first"})
	add(Entry{Kind: KindText, Text: "one"})
	add(Entry{Kind: KindPrompt, Text: "second", Attached: []File{logFile}})
	add(Entry{Kind: KindText, Text: "two"})
	add(Entry{Kind: KindRewind, To: 2})
	add(Entry{Kind: KindPrompt, Text: "other way"})
	if h := m.handover(th); h.Latest != "other way" || h.Reply != "one" || h.Files != 0 {
		t.Errorf("gone back: %+v", h)
	}
	add(Entry{Kind: KindRewind, To: 4, Undo: true})
	if h := m.handover(th); h.Latest != "second" || h.Reply != "two" || h.Files != 1 {
		t.Errorf("undone: %+v", h)
	}
}

// A thread from before mima kept its first message: a later one is never called the request.
func TestAnOlderThreadsRequestIsNotGuessed(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id, known: handKept{Since: 12, Next: 12}}
	th.known.take(Numbered{Seq: 12, Entry: Entry{Kind: KindPrompt, Text: "later"}})
	if h := m.handover(th); h.Request != "" || h.Latest != "later" {
		t.Errorf("handover %+v", h)
	}
	th.state.Task, th.state.Lead = "the task's line", otherID
	if h := m.handover(th); h.Request != "the task's line" || !h.ByLead {
		t.Errorf("a helper's handover %+v", h)
	}
}

// A thread stopped before mima 0.1.37, which was the first to keep a thread's mode: the room stored its messages, so
// nothing here says its mode. The change the server sent is taken, not refused as if the thread had been in Plan.
func TestAnOlderThreadCanStillChangeAgent(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply please", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.ackAll(id)
	s.m.Close()
	if err := os.Remove(s.m.knownPath(id)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.home, ".mimamori", "threads", id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var older map[string]any
	if err := json.Unmarshal(raw, &older); err != nil {
		t.Fatal(err)
	}
	delete(older, "mode")
	if raw, err = json.Marshal(older); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s.open()
	withCodex(t, s)
	s.m.mu.Lock()
	if why := s.m.changeRefusal(s.m.threads[id], AgentCodex, "plan", "go on", false, false); why != changeLooser {
		t.Errorf("a mode Codex lacks: %q", why)
	}
	s.m.mu.Unlock()
	s.switchTo(id, AgentCodex, "accept-all")
	entries := s.waitTurns(id, 1)
	s.quiet(id)
	changed := agentEntries(entries)
	if len(changed) != 1 || changed[0].Mode != "accept-all" || changed[0].Stricter || lastTurn(entries).Status != StatusDone {
		t.Errorf("changes %+v, turn %+v", changed, lastTurn(entries))
	}
	// From here on the mode is known, and a looser one is refused as ever.
	s.m.Mode(id, "ask")
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if why := s.m.changeRefusal(s.m.threads[id], AgentOpenCode, "accept-all", "go on", false, false); why != changeLooser {
		t.Errorf("a looser mode: %q", why)
	}
}

// What is kept is bounded: the first message, the last plan and every file stay, however long the thread.
func TestWhatIsKeptForAHandoverIsBounded(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := keeps(th)
	long := strings.Repeat("x", MaxHandRequest*2)
	add(Entry{Kind: KindPrompt, Text: "first"})
	add(Entry{Kind: KindPlan, Text: "the plan"})
	add(Entry{Kind: KindPrompt, Text: long, Attached: []File{logFile}})
	for i := range 4 * knownTurns {
		add(Entry{Kind: KindPrompt, Text: fmt.Sprint("message ", i)})
		for range 5 {
			add(Entry{Kind: KindText, Text: long})
		}
	}
	h := m.handover(th)
	if h.Request != "first" || h.Plan != "the plan" || h.Files != 1 || h.Latest != fmt.Sprint("message ", 4*knownTurns-1) {
		t.Errorf("request %q, plan %q, files %d, latest %q", h.Request, h.Plan, h.Files, h.Latest)
	}
	raw, _ := json.Marshal(th.known)
	if most := (knownTurns + 2) * (MaxHandReply + 500); len(raw) > most {
		t.Errorf("%d bytes kept, more than %d", len(raw), most)
	}
}

// The file goes with its thread.
func TestWhatIsKeptGoesWithTheThread(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	info, err := os.Stat(s.m.knownPath(id))
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("kept as %v, %v", info, err)
	}
	s.m.Rest(id, true)
	s.until("gone", func() bool { return !exists(s.m.knownPath(id)) })
}

// The guard is the thread's, not its agent's: after a change each agent may read the thread's files, as on a first turn,
// and still nothing else of mima's folder.
func TestEachAgentMayReadTheFilesAfterAChange(t *testing.T) {
	s := newSetup(t)
	withFiles(t, s)
	s.m.At("").With([]File{logFile}).StartAgent(AgentClaude, id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	path, other := s.m.filePath(id, logFile), s.m.filePath(otherID, logFile)
	for _, agent := range []string{AgentClaude, AgentCodex, AgentAntigravity, AgentPi, AgentOpenCode, AgentGrok} {
		t.Run(agent, func(t *testing.T) {
			s.m.mu.Lock()
			th := s.m.threads[id]
			th.state.Agent = agent
			c := s.m.closure(th, s.folder)
			s.m.mu.Unlock()
			if c.path(path, s.folder) || c.command("cat '"+path+"'", s.folder) || !c.path(other, s.folder) || !c.command("cat '"+other+"'", s.folder) {
				t.Errorf("its own file closed %t, another thread's %t", c.path(path, s.folder), c.path(other, s.folder))
			}
			switch agent {
			case AgentClaude:
				if rules := s.m.claudeReads(id); len(rules) == 0 || !strings.Contains(rules[0], "files/"+id) {
					t.Errorf("rules %q", rules)
				}
			case AgentOpenCode:
				if dirs := s.m.readableDirs(id); len(dirs) == 0 || !strings.HasSuffix(dirs[0], "files/"+id) {
					t.Errorf("dirs %q", dirs)
				}
			case AgentCodex:
				// Its sandbox names the folder as one to read, never to write.
				raw, _ := json.Marshal(c.codexDenies(true, codexMember{}))
				if !strings.Contains(string(raw), s.m.filesDir(id)) || strings.Contains(string(raw), s.m.filesDir(id)+`":"write"`) {
					t.Errorf("profile %s", raw)
				}
			}
		})
	}
	if names := saved(t, s, id); !slices.Equal(names, []string{logFile.ID[:8] + "-" + logFile.Name}) {
		t.Errorf("files %q", names)
	}
}

// What waited at the limit was written for the other agent: in the new one it runs in the model and level the change came
// with, and never in a looser mode than its own (review of #367).
func TestWhatWaitedAtTheLimitFitsTheNewAgent(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "slow", "default", "accept-all")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	s.m.threads[id].state.Parked = []parked{{Command: msgA, Text: "reply first", Model: "sonnet", Level: "max", Mode: "accept-edits"}}
	s.m.threads[id].state.Unsent = []parked{{Command: msgB, Text: "left by a restart", Model: "sonnet", Mode: "accept-edits"}}
	s.m.mu.Unlock()
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "reply second", "gpt-6.2-sol", "accept-all")
	entries := s.waitTurns(id, 3)
	s.quiet(id)
	inputs := codexInputs(told())
	if len(inputs) != 2 || strings.Contains(strings.Join(inputs, ""), "sonnet") {
		t.Errorf("codex was told %q", inputs)
	}
	for _, e := range entries {
		// Accept edits lets Codex run commands, which Claude Code would have asked for.
		if e.Kind == KindPrompt && e.Text == "reply first" && (e.Model != "gpt-6.2-sol" || e.Mode != "ask") {
			t.Errorf("the message that waited ran as %q, %q", e.Model, e.Mode)
		}
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if left := s.m.threads[id].state.Unsent; len(left) != 1 || left[0].Model != "gpt-6.2-sol" || left[0].Mode != "ask" {
		t.Errorf("unsent %+v", left)
	}
}
