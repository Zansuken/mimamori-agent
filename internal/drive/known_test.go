package drive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// What a thread keeps for a handover (known.go), after the review of #365.

// emits writes entries in a thread at rest, as its turns would.
func (s *setup) emits(thread string, entries ...Entry) {
	s.t.Helper()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	for _, e := range entries {
		s.m.emit(s.m.threads[thread], e)
	}
}

// Claude Code is out, Codex takes over and is out before a word, a third agent takes over: what Claude Code wrote is
// still said to be Claude Code's.
func TestAReplyIsCreditedToWhoWroteIt(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply", "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.emits(id, Entry{Kind: KindPlan, Text: "1. the form"})
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	th := s.m.threads[id]
	s.m.changeAgent(th, AgentCodex, "ask")
	s.m.changeAgent(th, AgentOpenCode, "ask")
	text := th.state.Handover
	if strings.Contains(text, "Codex's last reply") || !strings.Contains(text, "## Claude Code's last reply\n") {
		t.Errorf("the reply is credited wrongly in %q", text)
	}
	if !strings.Contains(text, "## The plan, by Claude Code\n1. the form") {
		t.Errorf("the plan is credited wrongly in %q", text)
	}
	if !strings.Contains(text, "You are taking over this work from Codex") {
		t.Errorf("text %q", text)
	}
}

// "Retry turn" sends Mimamori's own words again as an ordinary message: they are never the latest message, nor the
// request. The words are the server's (apps/app shared/agent-order and thread-limit): one list for both sides.
func TestMimamorisOwnWordsAreNobodysMessage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "own-words.json"))
	if err != nil {
		t.Fatal(err)
	}
	var own []string
	if err := json.Unmarshal(raw, &own); err != nil || len(own) != 2 {
		t.Fatalf("words %q, %v", own, err)
	}
	m := &Manager{threads: map[string]*thread{}}
	for _, words := range own {
		th := &thread{id: id}
		add := keeps(th)
		add(Entry{Kind: KindPrompt, Text: words})
		add(Entry{Kind: KindPrompt, Text: "the request"})
		add(Entry{Kind: KindPrompt, Text: "the latest"})
		add(Entry{Kind: KindPrompt, Text: words})
		if h := m.handover(th); h.Request != "the request" || h.Latest != "the latest" {
			t.Errorf("%q: request %q, latest %q", words, h.Request, h.Latest)
		}
	}
}

// A daemon that dies between the journal and the thread's file loses nothing: the journal's later entries are taken as
// it starts again.
func TestWhatTheFileMissedIsTakenFromTheJournal(t *testing.T) {
	for name, c := range map[string]struct {
		lost          []Entry
		latest, reply string
	}{
		"a prompt lost": {[]Entry{{Kind: KindPrompt, Text: "third", Attached: []File{logFile}}}, "third", "two"},
		"a rewind lost": {[]Entry{{Kind: KindRewind, To: 3, Files: FilesKept}, {Kind: KindPrompt, Text: "other way"}}, "other way", "one"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			// A thread of no turn: its entries are the test's.
			s.m.mu.Lock()
			s.m.threads[id] = &thread{id: id}
			s.m.mu.Unlock()
			s.emits(id, Entry{Kind: KindPrompt, Text: "first"}, Entry{Kind: KindText, Text: "one"}, turnEntry(s.m.opts.Now(), StatusDone, ""),
				Entry{Kind: KindPrompt, Text: "second"}, Entry{Kind: KindText, Text: "two"}, turnEntry(s.m.opts.Now(), StatusDone, ""))
			older, err := os.ReadFile(s.m.knownPath(id))
			if err != nil {
				t.Fatal(err)
			}
			s.emits(id, c.lost...)
			s.m.Close()
			if err := os.WriteFile(filepath.Join(s.home, ".mimamori", "threads", id+".known"), older, 0o600); err != nil {
				t.Fatal(err)
			}
			s.open()
			h := s.handoverOf(id)
			if h.Request != "first" || h.Latest != c.latest || h.Reply != c.reply {
				t.Errorf("request %q, latest %q, reply %q", h.Request, h.Latest, h.Reply)
			}
			// And only once: opening again changes nothing.
			s.m.Close()
			s.open()
			if again := s.handoverOf(id); again.Latest != h.Latest || again.Files != h.Files || again.Reply != h.Reply {
				t.Errorf("again %+v, was %+v", again, h)
			}
		})
	}
}

// Turns nobody wrote, a lead's on its helpers' reports, don't push its owner's latest message out.
func TestTheLatestMessageStaysBehindManyReports(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := keeps(th)
	add(Entry{Kind: KindPrompt, Text: "first"})
	add(Entry{Kind: KindPrompt, Text: "the latest"})
	for range 3 * knownTurns {
		add(Entry{Kind: KindPrompt, From: FromHelper, Text: "a report"})
		add(Entry{Kind: KindText, Text: "noted"})
	}
	if h := m.handover(th); h.Request != "first" || h.Latest != "the latest" || h.Reply != "noted" {
		t.Errorf("request %q, latest %q, reply %q", h.Request, h.Latest, h.Reply)
	}
}

// Going back twice, then undoing both, brings each one's work back.
func TestGoingBackTwiceIsUndoneTwice(t *testing.T) {
	m := &Manager{threads: map[string]*thread{}}
	th := &thread{id: id}
	add := keeps(th)
	for _, words := range []string{"first", "second", "third"} {
		add(Entry{Kind: KindPrompt, Text: words})
		add(Entry{Kind: KindText, Text: "after " + words})
	}
	check := func(when, latest, reply string) {
		t.Helper()
		if h := m.handover(th); h.Request != "first" || h.Latest != latest || h.Reply != reply {
			t.Errorf("%s: request %q, latest %q, reply %q", when, h.Request, h.Latest, h.Reply)
		}
	}
	add(Entry{Kind: KindRewind, To: 4})           // 6
	add(Entry{Kind: KindPrompt, Text: "third b"}) // 7
	check("gone back once", "third b", "after second")
	add(Entry{Kind: KindRewind, To: 2})            // 8
	add(Entry{Kind: KindPrompt, Text: "second b"}) // 9
	check("gone back twice", "second b", "after first")
	add(Entry{Kind: KindRewind, To: 8, Undo: true})
	check("undone once", "third b", "after second")
	add(Entry{Kind: KindRewind, To: 6, Undo: true})
	check("undone twice", "third", "after third")
}

// The file is written at a prompt, a plan, a rewind and a turn's end, never at each reply.
func TestTheFileIsNotWrittenAtEachReply(t *testing.T) {
	s := newSetup(t)
	s.m.mu.Lock()
	s.m.threads[id] = &thread{id: id}
	s.m.mu.Unlock()
	s.emits(id, Entry{Kind: KindPrompt, Text: "first"})
	before, _ := os.Stat(s.m.knownPath(id))
	for i := range 20 {
		s.emits(id, Entry{Kind: KindText, Text: fmt.Sprint("reply ", i)})
	}
	after, err := os.Stat(s.m.knownPath(id))
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("written during the turn: %v", err)
	}
	if h := s.handoverOf(id); h.Reply != "reply 19" {
		t.Errorf("reply %q", h.Reply)
	}
	s.emits(id, turnEntry(s.m.opts.Now(), StatusDone, ""))
	raw, _ := os.ReadFile(s.m.knownPath(id))
	if !bytes.Contains(raw, []byte("reply 19")) || bytes.Contains(raw, []byte("reply 18")) {
		t.Errorf("kept %s", raw)
	}
}

// At its bounds, and after going back: how much is kept, and how long one write takes under the manager's lock.
func TestWhatIsKeptAtItsBoundsIsSmall(t *testing.T) {
	s := newSetup(t)
	th := &thread{id: id}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.threads[id] = th
	long := strings.Repeat("x", MaxHandRequest*2)
	turns := func(n int) {
		for range n {
			s.m.emit(th, Entry{Kind: KindPrompt, Text: long})
			s.m.emit(th, Entry{Kind: KindPlan, Text: long})
			s.m.emit(th, Entry{Kind: KindText, Text: long})
			s.m.emit(th, turnEntry(s.m.opts.Now(), StatusDone, ""))
		}
	}
	size := func() int {
		raw, err := os.ReadFile(s.m.knownPath(id))
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	turns(60)
	full := size()
	s.m.emit(th, Entry{Kind: KindRewind, To: 4, Files: FilesKept})
	turns(1)
	back := size()
	var took []time.Duration
	for range 25 {
		at := time.Now()
		s.m.saveKnown(th)
		took = append(took, time.Since(at))
	}
	slices.Sort(took)
	t.Logf("kept: %d KB at the bounds, %d KB after going back; one write: %v (median of 25)", full/1024, back/1024, took[12])
	// The first message and the last two asked stay whole (MIM-269), as do those going back took away.
	if most := 200 * 1024; full > most || back > most {
		t.Errorf("%d and %d bytes kept, more than %d", full, back, most)
	}
}
