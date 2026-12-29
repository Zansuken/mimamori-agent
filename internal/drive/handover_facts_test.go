package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the new agent receives when a thread changes agent (MIM-148, MIM-246, decision 0131 as amended), read in what the
// stand-in Codex was really given: a limit, the room's switch, the change, then the new agent's first prompt.

// ackAll is the room storing every entry, as it does within moments: the journal is empty from then on.
func (s *setup) ackAll(thread string) { s.m.Ack(thread, MaxEntries) }

// firstPrompt is the text of the stand-in Codex's first turn.
func firstPrompt(t *testing.T, told func() []agyLine) string {
	t.Helper()
	inputs := codexInputs(told())
	if len(inputs) == 0 {
		t.Fatal("codex was given no turn")
	}
	var v struct {
		Input []struct {
			Text string `json:"text"`
		} `json:"input"`
	}
	if err := json.Unmarshal([]byte(inputs[0]), &v); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, one := range v.Input {
		texts = append(texts, one.Text)
	}
	return strings.Join(texts, "\n")
}

// keeps adds entries to a thread made by hand, as emit does.
func keeps(t *thread) func(Entry) {
	seq := 0
	return func(e Entry) {
		t.known.take(Numbered{Thread: t.id, Seq: seq, Entry: e})
		seq++
	}
}

// section is a part of a handover, by its title: "" when it isn't there.
func section(text, title string) string {
	_, after, ok := strings.Cut(text, "## "+title+"\n")
	if !ok {
		return ""
	}
	after, _, _ = strings.Cut(after, "\n\n## ")
	after, _, _ = strings.Cut(after, handoverEnd)
	return after
}

// The room acks each entry within moments, and the journal drops it: the handover holds what the thread said all the same.
func TestTheHandoverSurvivesTheRoomsAcks(t *testing.T) {
	s := newSetup(t)
	told := withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply about the login", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.ackAll(id)
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "go on", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	text := firstPrompt(t, told)
	if got := section(text, "The request"); got != "reply about the login" {
		t.Errorf("request %q, in %q", got, text)
	}
	if !strings.Contains(text, "the test passes now") {
		t.Errorf("no last reply in %q", text)
	}
}

// (a) A helper that switches at a limit: the task its lead gave it is the request.
func TestASwitchedHelperIsGivenItsLeadsTask(t *testing.T) {
	l := newLed(t)
	told := withCodex(t, l.setup)
	l.m.Orders(true)
	key := l.works("accept-all")
	const task = "limit but first fix the login form"
	l.starts(key, otherID, 1, "claude-code", task, "accept-all")
	l.waitTurns(otherID, 1)
	l.quiet(otherID)
	l.m.AckLimit(otherID, l.m.Limits()[0].Rev, "switch")
	l.switchTo(otherID, AgentCodex, "accept-all")
	l.waitTurns(otherID, 2)
	l.quiet(otherID)
	text := firstPrompt(t, told)
	if got := section(text, "The request, from the thread that leads this one"); got != task {
		t.Errorf("request %q, in %q", got, text)
	}
	l.m.Stop(id)
}

// A report of its helpers never becomes a lead's request, nor its latest message.
func TestAHelpersReportIsNeverALeadsRequest(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := keeps(th)
	add(Entry{Kind: KindPrompt, From: FromHelper, Text: "Mimamori sends you this message: helper 1 finished"})
	add(Entry{Kind: KindPrompt, Text: "the owner's own words"})
	add(Entry{Kind: KindPrompt, From: FromHelper, Text: "helper 2 finished"})
	h := m.handover(th)
	if h.Request != "the owner's own words" || h.Latest != "" {
		t.Errorf("handover %+v", h)
	}
}

// (b) A thread started with a pasted file and no word: the file stays the request, the new agent is given its path, opens
// it and reads it, and the owner's later message is not taken for the request. Nothing sent names the folder.
func TestAThreadStartedWithAFileHandsItsPathOver(t *testing.T) {
	s := newSetup(t)
	withFiles(t, s)
	told := withCodex(t, s)
	opened := filepath.Join(t.TempDir(), "opened")
	t.Setenv("MIMA_FAKE_CODEX_OPENS", opened)
	s.m.At("").With([]File{logFile}).StartAgent(AgentClaude, id, "~/code/api", false, "", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.SendOnce(msgA, id, "limit of the later message", "default", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.m.AckLimit(id, s.m.Limits()[0].Rev, "switch")
	s.switchTo(id, AgentCodex, "ask")
	entries := s.waitTurns(id, 3)
	s.quiet(id)

	text := firstPrompt(t, told)
	if got := section(text, "The request"); strings.Contains(got, "later message") || !strings.Contains(got, "file") {
		t.Errorf("request %q", got)
	}
	path := s.m.filePath(id, logFile)
	if !strings.Contains(text, `- "`+path+`" (9 bytes)`) {
		t.Errorf("the file's path isn't in %q", text)
	}
	if raw, _ := os.ReadFile(opened); string(raw) != fileBytes[logFile.ID] {
		t.Errorf("codex read %q of the file", raw)
	}
	// Everything the machine sends: the entries, the reports, the limits.
	sent, err := json.Marshal([]any{entries, s.m.Reports(), s.m.Limits()})
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{s.filesRoot(), ".mimamori", filepath.Base(path)} {
		if strings.Contains(string(sent), folder) {
			t.Errorf("%q is in what was sent: %s", folder, sent)
		}
	}
}
