package drive

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Pi says a message sent into the turn was delivered by putting its words in the run, with no id (MIM-151, decision
// 0114).

func newPiImages(t *testing.T) *setup {
	t.Helper()
	s := newPiSetup(t)
	s.m.opts.Image = func(context.Context, string, string) ([]byte, error) { return []byte("pixels"), nil }
	return s
}

// The first user message Pi puts in its run is the turn's own prompt, whatever it says.
func TestPisOwnPromptIsNotAMessageDelivered(t *testing.T) {
	for name, c := range map[string]struct {
		text          string
		first, second []Image
	}{
		"the same words": {text: "same words"},
		"two images":     {first: []Image{png}, second: []Image{jpeg}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPiImages(t)
			// Pi reads the message before it shows its prompt, then settles without it.
			if err := os.WriteFile(s.record+".slow", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			s.m.StartAgent(AgentPi, id, "~/code/api", false, c.text, "default", "accept-edits", c.first...)
			s.m.At("").SteerOnce(msgA, id, c.text, "default", "ask", c.second...)
			s.waitTurns(id, 1)
			waitFor(t, s.m.Idle)
			entries := s.waitTurns(id, 1)
			want := "prompt(" + c.text + ") turn:done prompt(" + c.text + ") turn:done"
			if got := shape(entries); got != want {
				t.Fatalf("entries %s\nwant %s", got, want)
			}
			if next := entries[2]; next.Message != msgA || len(next.Images) != len(c.second) {
				t.Errorf("ran %+v", next)
			}
		})
	}
}

// Pi 1.11.0 adds a note after the words of a message whose image it resizes, and a member's extension may rewrite them:
// a message Pi delivered is never sent a second time.
func TestAMessagePiChangedIsNotSentAgain(t *testing.T) {
	for name, c := range map[string]struct {
		scenario, text, want string
	}{
		"a resized image":   {"resized", "not that", "prompt:during(not that)"},
		"an image alone":    {"resized", "", "prompt:during()"},
		"rewritten by Pi's": {"rewritten", "not that", "prompt:unsure(not that)"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPiImages(t)
			s.startPi(c.scenario, "accept-edits")
			s.waitFor(id, KindTool)
			s.m.At("").SteerOnce(msgA, id, c.text, "default", "ask", png)
			s.waitTurns(id, 1)
			waitFor(t, s.m.Idle)
			got := shape(s.waitTurns(id, 1))
			if !strings.Contains(got, c.want) || strings.Count(got, "turn:") != 1 || strings.Count(got, "prompt") != 2 {
				t.Errorf("entries %s\nwant one turn with %s", got, c.want)
			}
		})
	}
}
