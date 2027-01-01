package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A change of agent cuts no long message (MIM-269, decision 0131 as amended): the whole of it is in a file the new agent
// alone is told of.

// wordy is n characters of text that begins with lead and ends with END, in lines of several lengths.
func wordy(lead string, n int) string {
	var b strings.Builder
	b.WriteString(lead)
	for i := 0; b.Len() < n; i++ {
		b.WriteString("\n" + strings.Repeat("-", i%7+1) + " point " + string(rune('a'+i%26)))
	}
	return b.String()[:n-4] + " END"
}

var wholePath = regexp.MustCompile(`(?m)^- (The request|The latest message before this change): "([^"]+)" \(`)

// wholes are the files a handover names, read, by what they hold.
func wholes(t *testing.T, text string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, found := range wholePath.FindAllStringSubmatch(text, -1) {
		raw, err := os.ReadFile(found[2])
		if err != nil {
			t.Fatal(err)
		}
		got[found[1]] = string(raw)
	}
	return got
}

// hands changes a thread's agent at rest and returns what the new one is given, with the thread's entry.
func (s *setup) hands(to string) (string, Entry) {
	s.t.Helper()
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	th := s.m.threads[id]
	s.m.changeAgent(th, to, "ask")
	return th.state.Handover, th.journal[len(th.journal)-1].Entry
}

// bare is a thread of no turn: its entries are the test's.
func bare(t *testing.T, entries ...Entry) *setup {
	t.Helper()
	s := newSetup(t)
	s.m.mu.Lock()
	s.m.threads[id] = &thread{id: id}
	s.m.mu.Unlock()
	s.emits(id, entries...)
	return s
}

func TestALongMessageIsHandedOverWhole(t *testing.T) {
	first, latest := wordy("first", 20_000), wordy("latest", 9_000)
	s := bare(t, Entry{Kind: KindPrompt, Text: first}, Entry{Kind: KindText, Text: "done"}, Entry{Kind: KindPrompt, Text: latest})
	text, entry := s.hands(AgentCodex)

	got := wholes(t, text)
	if got["The request"] != first || got["The latest message before this change"] != latest {
		t.Errorf("the files hold %d and %d characters", len(got["The request"]), len(got["The latest message before this change"]))
	}
	if part := section(text, "The request"); !strings.HasPrefix(part, "first") || !strings.HasSuffix(part, cutForAgent) || Length(part) > MaxHandRequest {
		t.Errorf("the request's part: %d characters, %q", Length(part), part[max(0, len(part)-90):])
	}
	for _, name := range []string{wholeRequest, wholeLatest} {
		if info, err := os.Lstat(filepath.Join(s.m.filesDir(id), name)); err != nil || info.Mode().Perm()&0o222 != 0 || !info.Mode().IsRegular() {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
	if entry.Hand.Passed != 0 || entry.Hand.Files != 0 || strings.Contains(text, "## Files") {
		t.Errorf("counted as attachments: %+v", entry.Hand)
	}

	// The thread's entry: no longer than before, says so, and names no place.
	if n := Length(entry.Hand.Request); n > MaxHandRequest || !strings.HasSuffix(entry.Hand.Request, cutPassed) {
		t.Errorf("the entry's request: %d characters", n)
	}
	if n := Length(entry.Hand.Latest); n > MaxHandLatest || !strings.HasSuffix(entry.Hand.Latest, cutPassed) {
		t.Errorf("the entry's latest: %d characters", n)
	}
	sent, _ := json.Marshal(entry)
	for _, never := range []string{s.home, filepath.Base(filepath.Dir(s.m.filesRoot())), "whole-", "20 KB", " END"} {
		if strings.Contains(string(sent), never) {
			t.Errorf("%q is in the entry", never)
		}
	}
}

// At their bounds both messages are in the text whole: no file, and the one of an earlier change goes.
func TestAShortMessageNeedsNoFile(t *testing.T) {
	s := bare(t, Entry{Kind: KindPrompt, Text: wordy("first", MaxHandRequest)}, Entry{Kind: KindPrompt, Text: wordy("long", MaxHandLatest+1)})
	if text, _ := s.hands(AgentCodex); len(wholes(t, text)) != 1 {
		t.Fatalf("files %v", wholes(t, text))
	}
	s.emits(id, Entry{Kind: KindPrompt, Text: wordy("latest", MaxHandLatest)})
	text, entry := s.hands(AgentClaude)
	if len(wholes(t, text)) != 0 || strings.Contains(text, "[Cut here") || strings.Contains(entry.Text, "[Cut here") {
		t.Errorf("said to be cut: %q", text[len(text)-300:])
	}
	if !strings.HasSuffix(section(text, "The request"), " END") || !strings.HasSuffix(section(text, "The latest message before this change"), " END") {
		t.Error("a message at its bound is cut")
	}
	if exists(filepath.Join(s.m.filesDir(id), wholeLatest)) {
		t.Error("the earlier change's file is still there")
	}
}

// A message an older mima cut, and a file that can't be written: said to be cut, with no file named.
func TestALostRestIsSaidToBeLost(t *testing.T) {
	check := func(t *testing.T, s *setup) {
		t.Helper()
		text, entry := s.hands(AgentCodex)
		if !strings.HasSuffix(section(text, "The request"), cutNotKept) || strings.Contains(text, "## Whole messages") {
			t.Errorf("text %q", text)
		}
		if !strings.HasSuffix(entry.Hand.Request, cutLost) || Length(entry.Hand.Request) > MaxHandRequest {
			t.Errorf("entry %q", entry.Hand.Request)
		}
	}
	t.Run("an older mima's", func(t *testing.T) {
		s := bare(t, Entry{Kind: KindPrompt, Text: wordy("first", 20_000)})
		one := &s.m.threads[id].known.Entries[0]
		one.Entry.Text, one.Whole = cut(one.Entry.Text, MaxHandRequest), false
		check(t, s)
	})
	t.Run("through a link", func(t *testing.T) {
		s := bare(t, Entry{Kind: KindPrompt, Text: wordy("first", 20_000)})
		if err := os.MkdirAll(s.m.filesRoot(), 0o700); err != nil {
			t.Fatal(err)
		}
		elsewhere := t.TempDir()
		if err := os.Symlink(elsewhere, s.m.filesDir(id)); err != nil {
			t.Skip("no links here")
		}
		check(t, s)
		if left, _ := os.ReadDir(elsewhere); len(left) != 0 {
			t.Errorf("written through the link: %v", left)
		}
	})
}

// Going back leaves the message before whole, and undoing it brings back the one it took away, whole.
func TestTheWholeMessagesFollowGoingBack(t *testing.T) {
	second, third := wordy("second", 9_000), wordy("third", 8_000)
	s := bare(t, Entry{Kind: KindPrompt, Text: "first"}, Entry{Kind: KindPrompt, Text: second}, Entry{Kind: KindPrompt, Text: third})
	latest := func(when, want string) {
		t.Helper()
		if h := s.handoverOf(id); h.LongLatest.text != want {
			t.Errorf("%s: %d characters, want %d", when, len(h.LongLatest.text), len(want))
		}
	}
	latest("before", third)
	s.emits(id, Entry{Kind: KindRewind, To: 2, Files: FilesKept})
	latest("gone back", second)
	s.emits(id, Entry{Kind: KindPrompt, Text: "other"}, Entry{Kind: KindRewind, To: 3, Undo: true})
	latest("undone", third)
}

// The files go with the thread.
func TestTheWholeMessagesGoWithTheThread(t *testing.T) {
	s := newSetup(t)
	withCodex(t, s)
	s.m.Start(id, "~/code/api", false, "reply"+strings.Repeat(" x", 10_000), "default", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.m.At("").To(AgentCodex).SendOnce(cmdN, id, "reply", "gpt-6.2-sol", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	if !exists(filepath.Join(s.m.filesDir(id), wholeRequest)) {
		t.Fatal("no file")
	}
	s.m.Rest(id, true)
	s.until("gone", func() bool { return !exists(s.m.filesDir(id)) })
}
