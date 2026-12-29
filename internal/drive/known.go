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
// the thread's own, masked as they were sent and cut to a handover's bounds: its prompts, then for each turn its last
// text and its last plan. It never leaves the machine but as a handover, and goes with the thread.

// knownTurns is how many prompts keep their words and what was answered. Of an older one only the files it carried stay,
// and the first message, which is the thread's request, stays whole.
const knownTurns = 50

type knownEntry struct {
	Seq   int   `json:"seq"`
	Entry Entry `json:"entry"`
	// Auto says Mimamori wrote the prompt, not its owner or its lead: a switch's or a resume's own words.
	Auto bool `json:"auto,omitempty"`
	// Old says its words were let go: only what it carried counts.
	Old bool `json:"old,omitempty"`
}

// handKept is what the thread's file holds.
type handKept struct {
	// Since is the first entry seen: above 0 for a thread from before this was kept, whose first message is not here.
	Since   int          `json:"since,omitempty"`
	Entries []knownEntry `json:"entries,omitempty"`
	// Back is what a rewind took away, for the one order that can undo it: the entries as they were before it.
	Back     []knownEntry `json:"back,omitempty"`
	BackFrom int          `json:"backFrom,omitempty"`
}

func (m *Manager) knownPath(id string) string { return filepath.Join(m.dir(), id+".known") }

// loadKnown reads the thread's file. A thread that has none is from an older mima: what its journal still holds counts.
func (m *Manager) loadKnown(t *thread) {
	raw, err := os.ReadFile(m.knownPath(t.id))
	if err == nil && json.Unmarshal(raw, &t.known) == nil {
		return
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.opts.Log("thread %s: what it keeps for a handover can't be read: %v", t.id, pathless.Bare(err))
	}
	t.known = handKept{Since: t.state.Next}
	if len(t.journal) > 0 {
		t.known.Since = t.journal[0].Seq
	}
	for _, n := range t.journal {
		t.known.take(n)
	}
}

// remember keeps what a handover needs of an entry just numbered. Called with the lock held.
func (m *Manager) remember(t *thread, n Numbered) {
	if !t.known.take(n) {
		return
	}
	raw, err := json.Marshal(t.known)
	if err == nil {
		err = writeAtomic(m.dir(), m.knownPath(t.id), raw)
	}
	if err != nil {
		m.opts.Log("thread %s: could not keep what a handover needs: %v", t.id, pathless.Bare(err))
	}
}

// take adds an entry, and says whether it changed anything.
func (k *handKept) take(n Numbered) bool {
	e := n.Entry
	switch {
	case e.Kind == KindPrompt:
		k.Entries = append(k.Entries, knownEntry{Seq: n.Seq, Auto: e.auto, Entry: Entry{Kind: e.Kind, At: e.At, Text: cut(e.Text, MaxHandRequest),
			Model: e.Model, Mode: e.Mode, Images: e.Images, Attached: e.Attached, Watch: e.Watch, From: e.From}})
		k.prune()
	case e.Kind == KindText && strings.TrimSpace(e.Text) != "":
		k.last(KindText, n.Seq, Entry{Kind: KindText, At: e.At, Text: cut(e.Text, MaxHandReply)})
	case e.Kind == KindPlan, e.Kind == KindApproval && e.Name == planTool:
		k.last(KindPlan, n.Seq, Entry{Kind: KindPlan, At: e.At, Text: cut(cmpText(e.Text, e.Request), MaxHandPlan)})
	case e.Kind == KindRewind && e.Error == nil && e.Undo:
		if e.To != k.BackFrom || k.Back == nil {
			return false
		}
		k.Entries, k.Back, k.BackFrom = k.Back, nil, 0
	case e.Kind == KindRewind && e.Error == nil:
		// What came from the message it went back to is no part of the work any more (decision 0116).
		k.Back, k.BackFrom = k.Entries, n.Seq
		k.Entries = slices.DeleteFunc(slices.Clone(k.Entries), func(one knownEntry) bool { return one.Seq >= e.To })
	default:
		return false
	}
	return true
}

// last puts e in the place of the turn's entry of that kind: only the last one of a turn is kept.
func (k *handKept) last(kind string, seq int, e Entry) {
	from := 0
	for i, one := range k.Entries {
		if one.Entry.Kind == KindPrompt {
			from = i
		}
	}
	turn := slices.DeleteFunc(slices.Clone(k.Entries[from:]), func(one knownEntry) bool { return one.Entry.Kind == kind })
	k.Entries = append(slices.Clone(k.Entries[:from]), append(turn, knownEntry{Seq: seq, Entry: e})...)
}

// prune lets go of the words of prompts far behind, and of what was answered to them. The thread's first message, the
// last plan and the files each prompt carried stay.
func (k *handKept) prune() {
	prompts := 0
	from := len(k.Entries)
	for from > 0 && prompts < knownTurns {
		from--
		if k.Entries[from].Entry.Kind == KindPrompt {
			prompts++
		}
	}
	if from == 0 {
		return
	}
	first := slices.IndexFunc(k.Entries, func(one knownEntry) bool { return one.asked() })
	plan := -1
	for i, one := range k.Entries {
		if one.Entry.Kind == KindPlan {
			plan = i
		}
	}
	var kept []knownEntry
	for i, one := range k.Entries[:from] {
		switch {
		case i == first, i == plan:
		case one.Entry.Kind == KindPrompt && len(one.Entry.Images)+len(one.Entry.Attached) > 0:
			one.Entry.Text, one.Old = "", true
		default:
			continue
		}
		kept = append(kept, one)
	}
	k.Entries = append(kept, k.Entries[from:]...)
}

// asked says a prompt is what the thread was asked: its owner's words, or its lead's to a helper, the only thread that
// is ever given such a one (decision 0113). Never what its helpers reported, what the watch of a pull request said, nor
// what Mimamori wrote.
func (one knownEntry) asked() bool {
	e := one.Entry
	return e.Kind == KindPrompt && !one.Auto && !e.Watch && (e.From == "" || e.From == FromLead)
}
