package drive

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// What a thread keeps for the agent that may take it over (decision 0131 as amended). The journal can't serve: it drops
// each entry as soon as the room stored it, within moments. So the few entries a handover is made of stay in a file of
// the thread's own, masked as they were sent and cut to a handover's bounds: its first message, and for its last
// prompts what was asked, the turn's last text and its last plan, which going back needs. The first message and the last
// ones asked stay whole (MIM-269), for the file the next agent reads them in (whole.go). It never leaves the machine
// but as a handover, and goes with the thread. It is written at a prompt, a plan, a rewind and a turn's end, never at
// each reply: a daemon that dies during a turn may lose that turn's reply, and nothing else.

const (
	// knownTurns is how many prompts keep their words and what was answered. Before them stay the first message, the latest
	// one, the last plan, the last reply and which files each prompt carried.
	knownTurns = 8
	// knownGone is how many of the prompts going back took away keep theirs, for the orders that may undo it.
	knownGone = 8
	// knownWhole is how many of the last messages asked stay whole: the latest, and the one before it, which is the latest
	// once its owner goes back to that one.
	knownWhole = 2
)

// ownWords are what the room writes itself in a message, for a switch and for a resume (apps/app shared/agent-order
// SWITCH_TEXT, thread-limit CONTINUE; both sides test testdata/contract/own-words.json). "Retry turn" sends them again
// as an ordinary message: they are nobody's words all the same.
var ownWords = []string{"Continue the work.", "Continue where you stopped."}

type knownEntry struct {
	Seq   int   `json:"seq"`
	Entry Entry `json:"entry"`
	// By is the agent that wrote a reply or a plan.
	By string `json:"by,omitempty"`
	// Whole says its words are all there: false for a prompt that was cut, by this mima or an older one.
	Whole bool `json:"whole,omitempty"`
	// Old says its words were let go, or were nobody's: only what it carried counts.
	Old bool `json:"old,omitempty"`
	// Gone is the rewind that took it away, 0 while it stands: undoing that rewind brings it back.
	Gone int `json:"gone,omitempty"`
}

// handKept is what the thread's file holds.
type handKept struct {
	// Since is the first entry seen: above 0 for a thread from before this was kept, whose first message is not here.
	Since int `json:"since,omitempty"`
	// Next is the number after the last entry seen: the journal's later ones are taken as a daemon starts.
	Next int `json:"next"`
	// Agent is the one that writes now.
	Agent   string       `json:"agent,omitempty"`
	Entries []knownEntry `json:"entries,omitempty"`
	// dirty says the file doesn't hold the latest.
	dirty bool
}

func (m *Manager) knownPath(id string) string { return filepath.Join(m.dir(), id+".known") }

// loadKnown reads the thread's file, then takes what the journal has after it: a daemon may have died between the two.
// A thread that has no file is from an older mima: what its journal still holds counts.
func (m *Manager) loadKnown(t *thread) {
	raw, err := os.ReadFile(m.knownPath(t.id))
	if err != nil || json.Unmarshal(raw, &t.known) != nil {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.opts.Log("thread %s: what it keeps for a handover can't be read: %v", t.id, pathless.Bare(err))
		}
		t.known = handKept{Since: t.state.Next, Agent: agentOf(t)}
		if len(t.journal) > 0 {
			t.known.Since = t.journal[0].Seq
		}
		t.known.Next = t.known.Since
		// Who wrote before the first change the journal holds.
		if i := slices.IndexFunc(t.journal, func(n Numbered) bool { return n.Entry.Kind == KindAgent }); i >= 0 {
			t.known.Agent = t.journal[i].Entry.Was
		}
	}
	for _, n := range t.journal {
		t.known.take(n)
	}
	t.known.Agent = agentOf(t)
	if t.known.dirty {
		m.saveKnown(t)
	}
}

// remember keeps what a handover needs of an entry just numbered. Called with the lock held.
func (m *Manager) remember(t *thread, n Numbered) {
	if t.known.Agent == "" {
		t.known.Agent = agentOf(t)
	}
	t.known.take(n)
	kind := n.Entry.Kind
	if t.known.dirty && (oneOf(kind, []string{KindPrompt, KindPlan, KindRewind, KindTurn}) || kind == KindApproval && n.Entry.Name == planTool) {
		m.saveKnown(t)
	}
}

// saveKnown writes the thread's file. Called with the lock held.
func (m *Manager) saveKnown(t *thread) {
	raw, err := json.Marshal(t.known)
	if err == nil {
		err = writeAtomic(m.dir(), m.knownPath(t.id), raw)
	}
	if err != nil {
		m.opts.Log("thread %s: could not keep what a handover needs: %v", t.id, pathless.Bare(err))
		return
	}
	t.known.dirty = false
}

// take adds an entry, once: one already seen changes nothing.
func (k *handKept) take(n Numbered) {
	if n.Seq < k.Next {
		return
	}
	k.Next = n.Seq + 1
	e := n.Entry
	switch {
	case e.Kind == KindPrompt:
		k.prompt(n.Seq, e)
	case e.Kind == KindText && strings.TrimSpace(e.Text) != "":
		k.last(n.Seq, Entry{Kind: KindText, At: e.At, Text: cut(e.Text, MaxHandReply)})
	case e.Kind == KindPlan, e.Kind == KindApproval && e.Name == planTool:
		k.last(n.Seq, Entry{Kind: KindPlan, At: e.At, Text: cut(cmpText(e.Text, e.Request), MaxHandPlan)})
	case e.Kind == KindRewind && e.Error == nil && e.Undo:
		// The thread is as it was before that rewind: what came since goes, what it took away stands again.
		k.Entries = slices.DeleteFunc(k.Entries, func(one knownEntry) bool { return one.Seq > e.To })
		for i := range k.Entries {
			if k.Entries[i].Gone == e.To {
				k.Entries[i].Gone = 0
			}
		}
	case e.Kind == KindRewind && e.Error == nil:
		// What came from the message it went back to is no part of the work any more (decision 0116).
		for i, one := range k.Entries {
			if one.Gone == 0 && one.Seq >= e.To {
				k.Entries[i].Gone = n.Seq
			}
		}
	case e.Kind == KindAgent:
		k.Agent = e.Agent
	default:
		return
	}
	k.dirty = true
}

// prompt adds one: its words when it was asked something, and what it carried.
func (k *handKept) prompt(seq int, e Entry) {
	one := knownEntry{Seq: seq, Entry: Entry{Kind: e.Kind, At: e.At, Text: e.Text, Images: e.Images, Attached: e.Attached, Watch: e.Watch, From: e.From}}
	if one.asked() {
		one.Entry.Text, one.Whole = cut(e.Text, MaxText), true
	} else {
		one.Entry.Text, one.Old = "", true
	}
	// Another message since the last rewind: nothing undoes it any more (rewind.go noUndo).
	rewind := 0
	for _, one := range k.Entries {
		rewind = max(rewind, one.Gone)
	}
	if rewind > 0 && slices.ContainsFunc(k.Entries, func(one knownEntry) bool {
		return one.Gone == 0 && one.Entry.Kind == KindPrompt && one.Seq > rewind
	}) {
		k.Entries = slices.DeleteFunc(k.Entries, func(one knownEntry) bool { return one.Gone > 0 })
	}
	k.Entries = append(k.Entries, one)
	k.shorten()
	k.prune()
}

// shorten cuts what was asked between the first message and the last ones, among those that stand: what going back took
// away stays as it is, for the order that may undo it.
func (k *handKept) shorten() {
	var asked []int
	for i, one := range k.Entries {
		if one.Gone == 0 && one.asked() {
			asked = append(asked, i)
		}
	}
	for n, i := range asked {
		one := &k.Entries[i]
		if n > 0 && n < len(asked)-knownWhole && Length(one.Entry.Text) > MaxHandLatest {
			one.Entry.Text, one.Whole = cut(one.Entry.Text, MaxHandLatest), false
		}
	}
}

// last puts e in the place of the turn's entry of that kind: only the last one of a turn is kept, with who wrote it.
func (k *handKept) last(seq int, e Entry) {
	from := 0
	for _, one := range k.Entries {
		if one.Gone == 0 && one.Entry.Kind == KindPrompt {
			from = one.Seq
		}
	}
	k.Entries = slices.DeleteFunc(k.Entries, func(one knownEntry) bool {
		return one.Gone == 0 && one.Entry.Kind == e.Kind && one.Seq >= from
	})
	k.Entries = append(k.Entries, knownEntry{Seq: seq, Entry: e, By: k.Agent})
}

// prune lets go of the words of prompts far behind, and of what was answered to them, among those that stand and among
// those going back took away.
func (k *handKept) prune() {
	k.let(knownTurns, func(one knownEntry) bool { return one.Gone == 0 })
	k.let(knownGone, func(one knownEntry) bool { return one.Gone > 0 })
}

// let keeps the last prompts of those in picks with their answers. Of what came before them stay the first message, the
// latest one, the last plan, the last reply, and which files and images each prompt carried.
func (k *handKept) let(prompts int, in func(knownEntry) bool) {
	from, seen := len(k.Entries), 0
	for i := len(k.Entries) - 1; i >= 0 && seen < prompts; i-- {
		if in(k.Entries[i]) && k.Entries[i].Entry.Kind == KindPrompt {
			from = i
			seen++
		}
	}
	if seen < prompts {
		return
	}
	stay := map[int]bool{}
	for i, one := range k.Entries[:from] {
		if in(one) && one.asked() {
			stay[i] = true
			break
		}
	}
	// The last one asked too: many turns may come after it that nobody wrote, as its helpers' reports.
	for i := from - 1; i >= 0; i-- {
		if in(k.Entries[i]) && k.Entries[i].asked() {
			stay[i] = true
			break
		}
	}
	for _, kind := range []string{KindPlan, KindText} {
		for i := from - 1; i >= 0; i-- {
			if in(k.Entries[i]) && k.Entries[i].Entry.Kind == kind {
				stay[i] = true
				break
			}
		}
	}
	var kept []knownEntry
	for i, one := range k.Entries {
		switch {
		case i >= from, !in(one), stay[i]:
		case one.Entry.Kind == KindPrompt && len(one.Entry.Images)+len(one.Entry.Attached) > 0:
			one.Entry.Text, one.Old = "", true
		default:
			continue
		}
		kept = append(kept, one)
	}
	k.Entries = kept
}

// standing are the entries going back did not take away.
func (k *handKept) standing() []knownEntry {
	return slices.DeleteFunc(slices.Clone(k.Entries), func(one knownEntry) bool { return one.Gone > 0 })
}

// asked says a prompt is what the thread was asked: its owner's words, or its lead's to a helper, the only thread that
// is ever given such a one (decision 0113). Never what its helpers reported, what the watch of a pull request said, nor
// what Mimamori wrote, sent again by hand or not.
func (one knownEntry) asked() bool {
	e := one.Entry
	return e.Kind == KindPrompt && !one.Old && !e.Watch && (e.From == "" || e.From == FromLead) && !slices.Contains(ownWords, strings.TrimSpace(e.Text))
}
