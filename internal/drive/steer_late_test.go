package drive

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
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

// playLate is the fake Claude Code whose result comes while a message's image downloads.
func playLate(prompt string, stdin *bufio.Reader) int {
	record := os.Getenv("MIMA_FAKE_CLAUDE")
	say := func(v string) { fmt.Println(v) }
	done := `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`
	say(`{"type":"system","subtype":"init"}`)
	say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_l","name":"Bash","input":{"command":"sleep 6"}}]}}`)
	switch prompt {
	case "lingers":
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1"}]}`)
		until(record + ".downloading")
		say(done)
		say(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	case "two-late":
		_, _ = stdin.ReadString('\n')
		until(record + ".downloading")
		say(done)
		say(`{"type":"user","isReplay":true,"uuid":"` + msgB + `","message":{"role":"user","content":[]}}`)
		until(record + ".end")
		say(askLine("req-1", "Bash", `{"command":"git push"}`, "", false))
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":` + quote(heard(stdin)) + `}]}}`)
		say(done)
	}
	_, _ = io.Copy(io.Discard, stdin)
	return 0
}

func (s *setup) startClaude(prompt, mode string) {
	s.m.Start(id, "~/code/api", false, prompt, "sonnet", mode)
}

// The wait after the last background task ends while the message holds stdin open: once it is known not to go in, stdin
// closes.
func TestADownloadThatFailsAfterTheLingerEndsTheTurn(t *testing.T) {
	s := newSetup(t)
	s.m.linger = 20 * time.Millisecond
	release := s.slowImage()
	s.lateSend(s.startClaude, "lingers")
	s.waitTurns(id, 1)
	time.Sleep(300 * time.Millisecond)
	release(errors.New("gone"))
	ranNext(t, s.waitTurns(id, 2))
}

// A message taken after the result begins a turn: another one that does not go in leaves it its stdin.
func TestADownloadThatFailsLeavesTheNextTurnItsAnswers(t *testing.T) {
	s := newSetup(t)
	release := s.slowImage()
	s.startClaude("two-late", "ask")
	s.waitFor(id, KindTool)
	s.m.SteerOnce(msgB, id, "one more thing", "sonnet", "ask")
	s.m.SteerOnce(msgA, id, "reply later", "sonnet", "ask", png)
	s.waitEntry(KindPrompt, 2)
	release(errors.New("gone"))
	s.off()
	_ = os.WriteFile(s.record+".end", nil, 0o600)
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, "req-1", true, false)
	if got := texts(s.waitTurns(id, 3)); !strings.Contains(got, "req-1 allow") {
		t.Errorf("claude heard %q", got)
	}
}
