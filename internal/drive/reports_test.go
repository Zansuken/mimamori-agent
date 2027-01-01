package drive

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A helper's long report reaches its lead whole, in parts, and a closing note comes with the report before it (MIM-269,
// decisions 0113 and 0127 as amended).

// reads is a lead's call to read a part of a helper's report, which the room allows.
func (l *led) reads(key string, helper, part int) helperReply {
	l.t.Helper()
	done := l.call(key, HelperCall{Action: helperRead, Helper: helper, Part: part})
	a := l.asked()
	if a.Action != helperRead || a.Helper != helper {
		l.t.Fatalf("ask %+v", a)
	}
	l.m.AnswerHelper(id, HelperAnswer{Ask: a.Ask, OK: true})
	return reply(l.t, done)
}

// between is what stands between the report lines.
func between(text string) string {
	_, after, _ := strings.Cut(text, "<<<report ")
	_, after, _ = strings.Cut(after, "\n")
	at := strings.LastIndex(after, "\nreport ")
	if at < 0 {
		return ""
	}
	return after[:at]
}

func TestALongReportIsReadInParts(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "long-report", "accept-all")
	l.until("its result", func() bool { return len(l.state(id).Results) == 1 })
	whole := wordy("LONG REPORT", 25_000)
	told := resultsText(l.state(id).Results)
	if between(told) != whole[:maxReply] || !strings.Contains(told, "This is part 1 of 3") {
		t.Errorf("the lead is told %d characters", len(between(told)))
	}
	if info, err := os.Stat(l.m.reportsPath(otherID)); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("kept as %v, %v", info, err)
	}

	// A later part leaves the message the lead is due.
	second, third := l.reads(key, 1, 2), l.reads(key, 1, 3)
	if second.Failed || third.Failed || between(told)+between(second.Text)+between(third.Text) != whole {
		t.Errorf("the parts don't make the report: %q, %q", second.Text[:80], third.Text[:80])
	}
	if !strings.Contains(second.Text, reportNotice) || !strings.Contains(second.Text, "and part 3.") || !strings.Contains(third.Text, "This is the end") {
		t.Error("a part doesn't say what it is, or where to go on")
	}
	if len(l.state(id).Results) != 1 {
		t.Error("reading a later part dropped the lead's message")
	}
	if got := l.reads(key, 1, 4); !got.Failed || !strings.Contains(got.Text, "has 3 parts") {
		t.Errorf("part 4: %+v", got)
	}

	// The lead's thread keeps which was read, whatever its agent makes of the output, and no part of it.
	quoted, _ := json.Marshal([]any{map[string]string{"type": "text", "text": second.Text}})
	l.emits(id, Entry{Kind: KindToolResult, ID: "a", Output: cutMarked(string(quoted), MaxOutput)}, Entry{Kind: KindToolResult, ID: "b", Output: "another tool's"})
	l.m.mu.Lock()
	journal, _ := json.Marshal(l.m.threads[id].journal)
	raw, _ := os.ReadFile(l.m.journalPath(id))
	l.m.mu.Unlock()
	for where, text := range map[string]string{"in memory": string(journal), "on disk": string(raw)} {
		if !strings.Contains(text, "Part 2 of 3 of helper 1's report was read.") || strings.Contains(text, "- point") || !strings.Contains(text, "another tool's") {
			t.Errorf("%s, the lead's thread holds the part, or not the line", where)
		}
	}

	// The first part reads as the message does, and stands for it.
	if got := l.reads(key, 1, 1); between(got.Text) != whole[:maxReply] || len(l.state(id).Results) != 0 {
		t.Error("part 1 isn't the result")
	}
	l.m.Stop(id)
}

func TestAPartNeedsARead(t *testing.T) {
	for _, c := range []HelperCall{{Action: helperStop, Helper: 1, Part: 2}, {Action: helperRead, Helper: 1, Part: -1}, {Action: helperRead, Helper: 1, Part: maxReportParts + 1}} {
		if c.check() == "" {
			t.Errorf("%+v is taken", c)
		}
	}
	if why := (HelperCall{Action: helperRead, Helper: 1, Part: maxReportParts}).check(); why != "" {
		t.Error(why)
	}
}

// What is kept is bounded, says so, cuts no character in two, and goes with the thread.
func TestWhatIsKeptOfReportsIsBounded(t *testing.T) {
	s := newSetup(t)
	lead, h := &thread{id: id}, &thread{id: otherID, state: state{Number: 2}}
	text := "a" + strings.Repeat("😀", maxReply*maxReportParts/2+10)
	for i := range keptReports + 2 {
		h.state.Next = 10 + i
		last := helperResult{Number: 2, Status: StatusDone}
		s.m.keepReport(h, &last, text)
		h.state.Last = &last
	}
	if last := h.state.Last; last.Parts != maxReportParts || last.Kept != 10+keptReports+1 {
		t.Errorf("result: %d parts, kept as %d", last.Parts, last.Kept)
	}
	end := s.m.readPart(lead, h, maxReportParts)
	if end.Failed || !strings.HasSuffix(end.Text, reportOver) || strings.Contains(end.Text, "\uFFFD") {
		t.Errorf("the last part: %q", end.Text[len(end.Text)-150:])
	}
	if n := len(s.m.readReports(otherID)); n != keptReports {
		t.Errorf("%d reports kept", n)
	}
	// Undoing going back may return to one let go since.
	h.state.Last.Kept = 10
	if got := s.m.readPart(&thread{id: id}, h, 2); !got.Failed || got.Text != reportGone {
		t.Errorf("one let go: %+v", got)
	}
}

func TestAReportThatCantBeKeptIsSaidToBeCut(t *testing.T) {
	s := newSetup(t)
	if err := os.MkdirAll(s.m.reportsPath(otherID)+"/x", 0o700); err != nil {
		t.Fatal(err)
	}
	h, last := &thread{id: otherID}, helperResult{Number: 1, Status: StatusDone}
	s.m.keepReport(h, &last, strings.Repeat("a", maxReply+1))
	h.state.Last = &last
	if text := last.report("f"); !strings.HasSuffix(text, reportLost) {
		t.Errorf("told %q", text[len(text)-200:])
	}
	if got := s.m.readPart(&thread{id: id}, h, 2); !got.Failed {
		t.Error("a part is read all the same")
	}
}

// The rule of 0127, by its numbers: the texts of each result of a turn, and what the lead is given.
func TestAClosingNoteComesWithItsReport(t *testing.T) {
	of := func(lead string, n int) string { return wordy(lead, n) }
	remark, note := "Now the tests.", "NOTE: all is committed."
	report, other := of("REPORT", 6_000), of("OTHER", 3_500)
	both := func(long, note string) string { return long + closingMark + note }
	for name, c := range map[string]struct {
		agent   string
		results [][]string
		want    string
	}{
		"many remarks, then a report":                {"", [][]string{{remark, remark, remark, report}}, report},
		"many remarks, then a short report":          {"", [][]string{{remark, remark, "Done: the fix is in."}}, "Done: the fix is in."},
		"a long remark before a real report":         {"", [][]string{{other, remark, report}}, report},
		"a long remark before a middling report":     {"", [][]string{{report, remark, of("SMALL", closingMost+1)}}, of("SMALL", closingMost+1)},
		"a report, then a note":                      {"", [][]string{{remark, report, note}}, both(report, note)},
		"a report, remarks between tools, then note": {"", [][]string{{remark, report, remark, remark, note}}, both(report, note)},
		"two long ones, the report the nearest":      {"", [][]string{{report, remark, other, note}}, both(other, note)},
		"a middling one after the report":            {"", [][]string{{report, of("MIDDLING", 2_500), note}}, both(report, note)},
		"a report under the least":                   {"", [][]string{{of("SHORT", reportLeast-1), note}}, note},
		"a report at the least":                      {"", [][]string{{of("SHORT", reportLeast), note}}, both(of("SHORT", reportLeast), note)},
		"a note at its most, four times shorter":     {"", [][]string{{of("LONG", 4_000), of("NOTE", 1_000)}}, both(of("LONG", 4_000), of("NOTE", 1_000))},
		"the nearest isn't four times as long, the longest is": {"", [][]string{{of("LONG", 4_000), of("NEAR", 2_000), of("NOTE", 800)}},
			both(of("LONG", 4_000), of("NOTE", 800))},
		"the same, two near ones after the longest": {"", [][]string{{of("LONG", 5_000), remark, of("NEAR", 3_000), of("NEARER", 2_600), of("NOTE", 700)}},
			both(of("LONG", 5_000), of("NOTE", 700))},
		"the nearest of two of the longest": {"", [][]string{{of("FIRST", 4_000), of("SECOND", 4_000), of("NOTE", 800)}},
			both(of("SECOND", 4_000), of("NOTE", 800))},
		"neither is four times as long": {"", [][]string{{of("LONG", 3_100), of("NEAR", 2_000), of("NOTE", 800)}}, of("NOTE", 800)},
		"a note not four times shorter": {"", [][]string{{of("LONG", 3_999), of("NOTE", 1_000)}}, of("NOTE", 1_000)},
		"each result by itself": {"", [][]string{{report}, {note}},
			"[Report]\n" + report + "\n\n[Answer 1 after the report: the agent spoke again once something woke it]\n" + note},
		"a note, then a later answer": {"", [][]string{{report, note}, {"later"}},
			"[Report]\n" + both(report, note) + "\n\n[Answer 1 after the report: the agent spoke again once something woke it]\nlater"},
		"another agent's": {AgentCodex, [][]string{{report, note}}, note},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.m.mu.Lock()
			defer s.m.mu.Unlock()
			h := &thread{id: otherID, state: state{Agent: c.agent, Lead: id}}
			s.m.emit(h, Entry{Kind: KindPrompt, Text: "the task"})
			for _, texts := range c.results {
				for _, text := range texts {
					s.m.emit(h, Entry{Kind: KindText, Text: text})
				}
				if agentOf(h) == AgentClaude {
					h.closes()
					s.m.bank(h)
				}
			}
			if got := s.m.leadReply(h); got != c.want {
				t.Errorf("%d characters, want %d: %.60q … %q", len(got), len(c.want), got, got[max(0, len(got)-60):])
			}
			if h.state.Long != "" || h.state.Top != "" || h.state.Longest != 0 || h.state.Parts != nil {
				t.Error("something of the turn is left for the next")
			}
		})
	}
}

// The same through Claude Code's own stream: the note is in the last part, as the report fills the first.
func TestAClosingNoteReachesTheLead(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "noted-report", "accept-all")
	l.until("its result", func() bool { return len(l.state(id).Results) == 1 })
	got := between(resultsText(l.state(id).Results)) + between(l.reads(key, 1, 2).Text)
	if want := wordy("REPORT", 12_000) + closingMark + "NOTE: all committed."; got != want {
		t.Errorf("%d characters, want %d", len(got), len(want))
	}
	l.m.Stop(id)
}

// The agent's tool passes the part on.
func TestThePartGoesThroughTheTool(t *testing.T) {
	call, err := readCall(helperTools, json.RawMessage(`{"name":"read_helper","arguments":{"helper":1,"part":2}}`))
	if err != nil || call.Part != 2 || call.Helper != 1 || call.Action != helperRead {
		t.Errorf("call %+v, %v", call, err)
	}
	if _, err := readCall(helperTools, json.RawMessage(`{"name":"stop_helper","arguments":{"helper":1,"part":2}}`)); err == nil {
		t.Error("a stop takes a part")
	}
}
