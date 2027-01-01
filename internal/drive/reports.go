package drive

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// A helper's report, whole (MIM-269, decisions 0113 and 0127 as amended). The message that wakes its lead holds the first
// 10,000 characters; the rest stays on this machine, in the helper's own file beside its state, and read_helper gives it
// in parts. What a lead read of it is not in the lead's thread: its entry says which part.

const (
	// maxReportParts bounds what is kept of a report: 200,000 characters. keptReports is how many long ones stay, for the
	// one that undoing going back returns to (decision 0116).
	maxReportParts = 20
	keptReports    = 4
)

// A closing note (decision 0127): a last text of closingMost at most, after one of reportLeast at least and reportTimes as
// long.
const (
	closingMost = 1_000
	reportLeast = 2_000
	reportTimes = 4
)

const (
	reportMark  = "[Report]\n"
	answerMark  = "\n\n[Answer %d after the report: the agent spoke again once something woke it]\n"
	closingMark = "\n\n[The agent's last words, after that]\n"
)

const (
	reportLost = "The report was cut here: its end could not be kept on this machine. The helper's thread in Mimamori has it all."
	reportGone = "This part is no longer kept on this machine. Read the helper's last result without a part."
	reportOver = "The report ends here: it was longer than what is kept of one. The helper's thread in Mimamori has it all."
)

// keptReport is a report of more than one part. Number is the helper's result it belongs to.
type keptReport struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
	// Cut says it was longer still.
	Cut bool `json:"cut,omitempty"`
}

func (m *Manager) reportsPath(id string) string { return filepath.Join(m.dir(), id+".reports") }

// spoke notes a text of a helper's turn: the one that stands for its lead. Called with the lock held.
func (t *thread) spoke(text string) {
	if agentOf(t) == AgentClaude && !t.state.Banked {
		// What stood until now is an earlier text of the same result: the report, if the last one is a closing note.
		if n := Length(t.state.Reply); n >= reportLeast && 2*n >= t.state.Longest {
			switch {
			case n >= t.state.Longest:
				t.state.Top, t.state.Longest = "", n
			case t.state.Top == "":
				t.state.Top = t.state.Long
			}
			t.state.Long = t.state.Reply
		}
	}
	t.state.Reply, t.state.Banked = text, false
}

// closes gives the report before a closing note with the note, when the text that stands at a result is one: the nearest
// long text, or the longest when that one is not long enough beside the note. Called with the lock held, at a result of
// Claude Code's alone.
func (t *thread) closes() {
	n := Length(t.state.Reply)
	if t.state.Banked || n == 0 || n > closingMost {
		return
	}
	for _, long := range []string{t.state.Long, t.state.Top} {
		if long != "" && Length(long) >= reportTimes*n {
			t.state.Reply = long + closingMark + t.state.Reply
			return
		}
	}
}

// forgetLong lets go of the texts that stood for a closing note. Called with the lock held.
func (t *thread) forgetLong() { t.state.Long, t.state.Top, t.state.Longest = "", "", 0 }

// bank notes the text that stands as the one at an agent's result: the report, or an answer after it. Called with the
// lock held, on a thread that has a lead.
func (m *Manager) bank(t *thread) {
	t.forgetLong()
	if t.state.Lead == "" || t.state.Reply == "" || t.state.Banked {
		return
	}
	said := 0
	for _, part := range t.state.Parts {
		said += Length(part)
	}
	t.state.Banked = true
	// Past what is kept of a report, one more text would only be held for nothing.
	if said <= maxReportParts*maxReply {
		t.state.Parts = append(t.state.Parts, t.state.Reply)
	}
}

// leadReply is what a helper's turn came to for its lead, whole: its last text, as before, unless the agent gave results
// of its own more than once or the turn followed another one: then the report and what came after (decision 0127). It
// forgets the parts. Called with the lock held.
func (m *Manager) leadReply(t *thread) string {
	parts := t.state.Parts
	if !t.state.Banked && t.state.Reply != "" && len(parts) > 0 {
		parts = append(slices.Clone(parts), t.state.Reply)
	}
	t.state.Parts, t.state.Banked = nil, false
	t.forgetLong()
	if len(parts) == 0 {
		return t.state.Reply
	}
	return composeReply(parts)
}

// composeReply is a helper's report with the answers that followed it, each marked.
func composeReply(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	var b strings.Builder
	b.WriteString(reportMark + parts[0])
	for i, part := range parts[1:] {
		fmt.Fprintf(&b, answerMark, i+1)
		b.WriteString(part)
	}
	return b.String()
}

// reportParts cuts a report in parts of maxReply characters at most, and says whether even the last one left some out.
func reportParts(text string) (parts []string, over bool) {
	for text != "" && len(parts) < maxReportParts {
		part := cut(text, maxReply)
		parts, text = append(parts, part), text[len(part):]
	}
	return parts, text != ""
}

// keepReport puts a helper's report in its result: whole when one part holds it, else its first part, the others kept for
// read_helper. Called with the lock held.
func (m *Manager) keepReport(t *thread, last *helperResult, text string) {
	parts, over := reportParts(text)
	if len(parts) < 2 {
		last.Reply = text
		return
	}
	last.Reply, last.Parts, last.Kept = parts[0], len(parts), t.state.Next
	all := append(m.readReports(t.id), keptReport{Number: last.Kept, Text: strings.Join(parts, ""), Cut: over})
	raw, err := json.Marshal(all[max(0, len(all)-keptReports):])
	if err == nil {
		err = writeAtomic(m.dir(), m.reportsPath(t.id), raw)
	}
	if err != nil {
		m.opts.Log("thread %s: a helper's whole report could not be kept: %v", t.id, pathless.Bare(err))
		last.Kept = 0
	}
}

func (m *Manager) readReports(id string) []keptReport {
	raw, err := os.ReadFile(m.reportsPath(id))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			m.opts.Log("thread %s: its reports can't be read: %v", id, pathless.Bare(err))
		}
		return nil
	}
	var all []keptReport
	if json.Unmarshal(raw, &all) != nil {
		return nil
	}
	return all
}

// more tells a lead that a report goes on, and how to read on, "" when it holds it all.
func (r helperResult) more() string {
	switch {
	case r.Parts < 2:
		return ""
	case r.Kept == 0:
		return reportLost
	}
	return fmt.Sprintf("This is part 1 of %d: the report is longer than this message may hold. To read on, call read_helper with helper %d and part 2, and so on.",
		r.Parts, r.Number)
}

// given notes the results a lead's agent was just given, for the later parts it may ask for. One that is whole changes
// nothing: the agent may still be reading an earlier, longer one. Called with the lock held.
func (t *thread) given(results ...helperResult) {
	for _, r := range results {
		if r.Parts < 2 {
			continue
		}
		next := maps.Clone(t.state.Given)
		if next == nil {
			next = map[int]int{}
		}
		next[r.Number] = r.Kept
		t.state.Given = next
	}
}

// readPart is a later part of a helper's report, for its lead: of the one its agent was last given the first part of,
// whatever the helper did since, else of the last one. The lead's thread is told which was read, never the part: its
// entry is known by the part's own fence (unread). Called with the lock held.
func (m *Manager) readPart(lead, t *thread, part int) helperReply {
	number, last := t.state.Number, helperResult{}
	if t.state.Last != nil {
		last = *t.state.Last
	}
	kept, begun := lead.state.Given[number]
	if !begun {
		if last.Parts < 2 {
			return refused(fmt.Sprintf("Helper %d's last report has one part. Read it without a part.", number))
		}
		kept = last.Kept
	}
	// A result that is whole is kept under no number.
	latest := last.Parts > 1 && last.Kept == kept
	all := m.readReports(t.id)
	i := len(all) - 1
	for i >= 0 && all[i].Number != kept {
		i--
	}
	if kept == 0 || i < 0 {
		if latest || kept == 0 {
			return refused(reportGone)
		}
		return refused(fmt.Sprintf("That report is no longer kept on this machine: helper %d has ended another turn since. Read it without a part.", number))
	}
	parts, _ := reportParts(all[i].Text)
	if part > len(parts) {
		return refused(fmt.Sprintf("Helper %d's report has %d parts.", number, len(parts)))
	}
	if !begun {
		lead.given(last)
		m.save(lead)
	}
	fence := newAskID()[:12]
	which := fmt.Sprintf("Part %d of %d of helper %d's report", part, len(parts), number)
	if lead.partsRead == nil {
		lead.partsRead = map[string]string{}
	}
	lead.partsRead[fence] = which + " was read. The helper's thread has the whole report."
	next := "This is the end of the report."
	if part < len(parts) {
		next = fmt.Sprintf("To read on, call read_helper with helper %d and part %d.", number, part+1)
	} else if all[i].Cut {
		next = reportOver
	}
	if !latest {
		// Not "a newer one": undoing going back may have returned the helper to an earlier one (decision 0116).
		next += fmt.Sprintf(" This is no longer helper %d's last report: for that one, read the helper without a part.", number)
	}
	return helperReply{Text: fmt.Sprintf("%s.\n%s\n\n%s\n%s", which, reportNotice, fenced(fence, parts[part-1]), next)}
}

// fenced puts what a helper wrote between its report lines. fence is random: nothing a helper wrote can close it.
func fenced(fence, text string) string {
	return fmt.Sprintf("<<<report %s\n%s\nreport %s>>>", fence, text, fence)
}

// unread is a tool's output as the thread keeps it: one line in the place of a part of a helper's report, whatever the
// agent calls the tool and however it writes what came back. Called with the lock held.
func (t *thread) unread(output string) string {
	for fence, line := range t.partsRead {
		if strings.Contains(output, fence) {
			return line
		}
	}
	return output
}
