package drive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withCodex makes the stand-in Codex answer beside the stand-in Claude Code, each recording on its own.
func withCodex(t *testing.T, s *setup) (told func() []agyLine) {
	t.Helper()
	record := filepath.Join(t.TempDir(), "codex.jsonl")
	t.Setenv("MIMA_FAKE_CODEX", record)
	s.m.opts.Codex = os.Executable
	return func() []agyLine {
		was := s.record
		s.record = record
		defer func() { s.record = was }()
		return s.told()
	}
}

func codexInputs(lines []agyLine) []string {
	var out []string
	for _, line := range lines {
		if line.Method == "turn/start" {
			out = append(out, string(line.Params))
		}
	}
	return out
}

func agentEntries(entries []Entry) []Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return e.Kind != KindAgent })
}

func lastTurn(entries []Entry) Entry {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == KindTurn {
			return entries[i]
		}
	}
	return Entry{}
}

// The new agent goes on in the same folder, in a conversation of its own, given the handover before the owner's
// message; going back to the first agent is a new conversation too, never its old one.
func TestAThreadChangesAgentWithAHandover(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply", "default", "accept-edits")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	dir := s.m.threads[id].state.Dir
	s.m.mu.Unlock()

	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "reply please", "gpt-6.2-sol", "ask")
	entries := s.waitTurns(id, 2)
	s.quiet(id)
	changes := agentEntries(entries)
	if len(changes) != 1 {
		t.Fatalf("changes %+v", changes)
	}
	c := changes[0]
	if c.Was != AgentClaude || c.Agent != AgentCodex || c.Mode != "ask" || !c.Stricter || c.Hand == nil {
		t.Fatalf("change %+v", c)
	}
	if c.Hand.Request != "reply" || !strings.Contains(c.Hand.Reply, "the test passes now") {
		t.Errorf("handover parts %+v", c.Hand)
	}
	for _, text := range []string{c.Text, c.Hand.Reply} {
		if strings.Contains(text, "SECRET") || strings.Contains(text, "pnpm test") {
			t.Errorf("a secret or a tool's input was handed over: %q", text)
		}
	}
	if last := lastTurn(entries); last.Status != StatusDone {
		t.Fatalf("turn %+v", last)
	}
	inputs := codexInputs(told())
	if len(inputs) != 1 || !strings.Contains(inputs[0], "## The request") || !strings.Contains(inputs[0], "reply please") ||
		strings.Contains(inputs[0], "SECRET") {
		t.Fatalf("codex was told %q", inputs)
	}
	if started := slices.ContainsFunc(told(), func(l agyLine) bool { return l.Method == "thread/start" }); !started {
		t.Error("codex resumed a conversation instead of starting its own")
	}
	// The thread shows the owner's message alone.
	for _, e := range entries {
		if e.Kind == KindPrompt && strings.Contains(e.Text, "## The request") {
			t.Errorf("the handover is in the prompt: %q", e.Text)
		}
	}
	s.m.mu.Lock()
	th := s.m.threads[id]
	if th.state.Dir != dir || th.state.Agent != AgentCodex || th.state.Handover != "" {
		t.Errorf("after the change: dir %q, agent %q, handover left %t", th.state.Dir, th.state.Agent, th.state.Handover != "")
	}
	s.m.mu.Unlock()

	// Back to Claude Code: a session of its own, the handover from Codex first.
	s.m.At("").To(AgentClaude).SendOnce(otherID, id, "reply", "default", "ask")
	s.waitTurns(id, 3)
	s.quiet(id)
	calls := s.calls()
	last := calls[len(calls)-1]
	session := sessionOf(last.Args)
	if session == "" || session == id || slices.Contains(last.Args, "--resume") {
		t.Errorf("claude resumed its old session: %q", last.Args)
	}
	if !strings.Contains(last.Text, "taking over this work from Codex") || !strings.HasSuffix(last.Text, "reply") {
		t.Errorf("claude read %q", last.Text)
	}
}

// What is refused says why under the message, and changes nothing.
func TestAChangeOfAgentIsRefusedWithItsReason(t *testing.T) {
	cases := map[string]struct {
		mode, to, as string
		rules        *Rules
		want         string
	}{
		"a looser mode":     {mode: "ask", to: AgentCodex, as: "accept-edits", want: changeLooser},
		"no mode as strict": {mode: "plan", to: AgentCodex, as: "ask", want: changeNoMode},
		"not after ask":     {mode: "ask", to: AgentAntigravity, as: "accept-edits", want: changeNoMode},
		"a mode it lacks":   {mode: "accept-all", to: AgentCodex, as: "plan", want: changeLooser},
		"the team's rules":  {mode: "ask", to: AgentCodex, as: "ask", rules: &Rules{Agents: []string{AgentClaude}}, want: changeTeam},
		"an unknown agent":  {mode: "ask", to: "cursor", as: "ask", want: changeUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			withCodex(t, s)
			s.m.Start(id, "~/code/api", false, "slow", "default", c.mode)
			s.waitTurns(id, 1)
			s.quiet(id)
			s.m.At("").Under(c.rules).To(c.to).SendOnce(cmdN, id, "slow", "default", c.as)
			entries := s.waitTurns(id, 2)
			if last := lastTurn(entries); last.Status != StatusFailed || last.Error == nil || *last.Error != c.want {
				t.Errorf("turn %+v", last)
			}
			if len(agentEntries(entries)) != 0 || len(s.calls()) != 1 {
				t.Errorf("something changed or ran: %+v", entries)
			}
			s.m.mu.Lock()
			defer s.m.mu.Unlock()
			if a := s.m.threads[id].state.Agent; a != "" {
				t.Errorf("agent %q", a)
			}
		})
	}
}

// Never during a turn.
func TestNoChangeDuringATurn(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "sleep", "default", "ask")
	s.until("the turn runs", func() bool { return len(s.calls()) == 1 })
	s.m.mu.Lock()
	why := s.m.changeRefusal(s.m.threads[id], AgentCodex, "ask")
	s.m.mu.Unlock()
	if why != changeBusy {
		t.Errorf("refusal %q", why)
	}
	s.m.Stop(id)
}

// A lead with open helpers moves only to an agent that can lead.
func TestALeadMovesOnlyToAnAgentThatLeads(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	lead := s.m.threads[id]
	s.m.threads[otherID] = &thread{id: otherID, state: state{Lead: id, Number: 1}}
	if why := s.m.changeRefusal(lead, AgentGrok, "ask"); why != changeNoLead {
		t.Errorf("to grok: %q", why)
	}
	if why := s.m.changeRefusal(lead, AgentCodex, "ask"); why != "" {
		t.Errorf("to codex: %q", why)
	}
	// One archived or deleted is no longer open.
	s.m.threads[otherID].state.Rest = "archived"
	if why := s.m.changeRefusal(lead, AgentGrok, "ask"); why != "" {
		t.Errorf("with a helper put away: %q", why)
	}
}

// What waited goes to the new agent in order, the handover before the first one only.
func TestWaitingMessagesGoToTheNewAgentInOrder(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.mu.Lock()
	s.m.threads[id].state.Parked = []parked{{Command: msgA, Text: "reply first", Model: "default", Mode: "ask"}}
	s.m.mu.Unlock()
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "reply second", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 3)
	s.quiet(id)
	inputs := codexInputs(told())
	if len(inputs) != 2 {
		t.Fatalf("codex was told %q", inputs)
	}
	if !strings.Contains(inputs[0], "## The request") || !strings.Contains(inputs[0], "reply first") {
		t.Errorf("first %q", inputs[0])
	}
	if strings.Contains(inputs[1], "## The request") || !strings.Contains(inputs[1], "reply second") {
		t.Errorf("second %q", inputs[1])
	}
}

// Going back to a message from before the change isn't possible: the new agent never had it.
func TestNoGoingBackBeforeAChange(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "reply", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.m.At("").RewindOnce(otherID, id, 0, false, "again", "gpt-6.2-sol", "ask")
	entries := s.waitTurns(id, 3)
	if last := lastTurn(entries); last.Status != StatusFailed {
		t.Errorf("went back before the change: %+v", last)
	}
}

// The handover counts attachments and passes none; it is cut, and says nothing of a tool's output.
func TestTheHandoverIsShortAndPassesNoAttachment(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := func(e Entry) { th.journal = append(th.journal, Numbered{Thread: id, Seq: len(th.journal), Entry: e}) }
	add(Entry{Kind: KindPrompt, Text: strings.Repeat("r", MaxHandRequest+50), Images: []Image{{ID: msgA, Type: "image/png"}}})
	add(Entry{Kind: KindTool, Name: "Bash", Input: "cat .env"})
	add(Entry{Kind: KindToolResult, Output: "SECRET-OUTPUT"})
	add(Entry{Kind: KindPlan, Text: "1. do it"})
	add(Entry{Kind: KindText, Text: "first reply"})
	add(Entry{Kind: KindPrompt, Text: "taken back", Attached: []File{{ID: msgB, Name: "a.txt", Size: 1}}})
	add(Entry{Kind: KindText, Text: "a reply going back took away"})
	add(Entry{Kind: KindRewind, To: 5})
	h := m.handover(th)
	if len([]rune(h.Request)) > MaxHandRequest || h.Plan != "1. do it" || h.Reply != "first reply" || h.Images != 1 || h.Files != 0 {
		t.Errorf("handover %+v", h)
	}
	text := h.Text(AgentClaude, AgentCodex)
	if strings.Contains(text, "SECRET") || strings.Contains(text, "cat .env") || !strings.Contains(text, "1 image. They aren't included") {
		t.Errorf("text %q", text)
	}
}
