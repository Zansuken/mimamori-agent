package drive

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// What can happen while a message's image downloads, once it is given to its agent and not yet sent (MIM-151, decision
// 0114). The fake agents learn from the files beside their record when the download began and when to end their turn.

// until waits for this file, written by the test or for it.
func until(path string) {
	for range 1500 {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// slowImage makes the first download of an image wait for release, which says how it went.
func (s *setup) slowImage() (release func(error)) {
	said := make(chan error)
	var asked atomic.Int32
	s.m.opts.Image = func(ctx context.Context, _, _ string) ([]byte, error) {
		if asked.Add(1) > 1 {
			return []byte("pixels"), nil
		}
		_ = os.WriteFile(s.record+".downloading", nil, 0o600)
		select {
		case err := <-said:
			return []byte("pixels"), err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return func(err error) { said <- err }
}

// see waits until the thread is as `is` wants it.
func (s *setup) see(want string, is func(*thread) bool) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		s.m.mu.Lock()
		done := is(s.m.threads[id])
		s.m.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("never seen: %s", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// off waits until nothing is on its way into the turn: sent and answered, or put back.
func (s *setup) off() {
	s.t.Helper()
	s.see("the message off its way", func(t *thread) bool { return len(t.sending) == 0 })
}

// lateSend starts a turn that plays `scenario`, then sends a message with an image into it.
func (s *setup) lateSend(start func(prompt, mode string), scenario string) {
	s.t.Helper()
	start(scenario, "accept-edits")
	s.waitFor(id, KindTool)
	s.m.At("").SteerOnce(msgA, id, "reply later", "default", "ask", png)
	until(s.record + ".downloading")
}

// ranNext checks that the message never went into the turn, then ran as one of its own.
func ranNext(t *testing.T, entries []Entry) {
	t.Helper()
	var at []int
	for i, e := range entries {
		if e.Kind == KindPrompt {
			at = append(at, i)
		}
	}
	if len(at) != 2 {
		t.Fatalf("entries %s", shape(entries))
	}
	next := entries[at[1]]
	if next.Text != "reply later" || next.Message != msgA || next.Sent != "" || entries[at[1]-1].Kind != KindTurn {
		t.Errorf("entries %s\nran %+v", shape(entries), next)
	}
}

// A direct port and an ACP one.
func lateAgents() map[string]func(t *testing.T) (*setup, func(prompt, mode string)) {
	return map[string]func(t *testing.T) (*setup, func(prompt, mode string)){
		"codex": func(t *testing.T) (*setup, func(prompt, mode string)) {
			s := newCodexSetup(t)
			return s, s.startCodex
		},
		"opencode": func(t *testing.T) (*setup, func(prompt, mode string)) {
			s := newOpenCodeSetup(t)
			return s, s.startOpenCode
		},
	}
}

func TestAQuestionAskedDuringADownloadHoldsTheMessageBack(t *testing.T) {
	for name, make := range lateAgents() {
		t.Run(name, func(t *testing.T) {
			s, start := make(t)
			release := s.slowImage()
			s.lateSend(start, "ask-later")
			asked := s.waitEntry(KindApproval, 1)
			release(nil)
			s.off()
			s.m.Answer(id, asked.ID, true, false)
			ranNext(t, s.waitTurns(id, 2))
		})
	}
}

func TestRulesTightenedDuringADownloadHoldTheMessageBack(t *testing.T) {
	for name, make := range lateAgents() {
		t.Run(name, func(t *testing.T) {
			s, start := make(t)
			release := s.slowImage()
			s.lateSend(start, "paused")
			s.m.Rule(id, &Rules{Mode: "ask"})
			release(nil)
			s.off()
			_ = os.WriteFile(s.record+".end", nil, 0o600)
			ranNext(t, s.waitTurns(id, 2))
		})
	}
}

// Claude Code's process ends, or an ACP turn's only prompt is answered.
func TestATurnThatEndsDuringADownloadIsSentNothing(t *testing.T) {
	agents := lateAgents()
	delete(agents, "codex")
	agents["claude"] = func(t *testing.T) (*setup, func(prompt, mode string)) {
		s := newSetup(t)
		return s, func(prompt, mode string) { s.m.Start(id, "~/code/api", false, prompt, "sonnet", mode) }
	}
	for name, make := range agents {
		t.Run(name, func(t *testing.T) {
			s, start := make(t)
			release := s.slowImage()
			s.lateSend(start, "paused")
			_ = os.WriteFile(s.record+".end", nil, 0o600)
			s.see("the turn takes no more", func(thread *thread) bool { return thread.port == nil })
			release(nil)
			ranNext(t, s.waitTurns(id, 2))
		})
	}
}

// OpenCode says nothing of a message: what it starts next must not show one it was never sent.
func TestAMessageWhoseDownloadFailsIsNotShownAsSent(t *testing.T) {
	s := newOpenCodeSetup(t)
	release := s.slowImage()
	s.lateSend(s.startOpenCode, "goes-on")
	s.waitEntry(KindTool, 2)
	release(errors.New("gone"))
	s.off()
	_ = os.WriteFile(s.record+".end", nil, 0o600)
	ranNext(t, s.waitTurns(id, 2))
}
