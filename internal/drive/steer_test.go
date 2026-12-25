package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	msgA = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"
	msgB = "9a2d7c1e-3b8f-4a26-9e57-1c0d5b8a4f23"
	cmdN = "1b7e5c2a-9d34-4f81-a6c0-3e5d8f2b9a14"
)

// playSteer is the fake Claude Code of a message sent into the running turn (MIM-151): it calls a tool, reads the
// message from stdin, and does with it what the prompt's first word says.
func playSteer(prompt string, stdin *bufio.Reader) int {
	say := func(v string) { fmt.Println(v) }
	say(`{"type":"system","subtype":"init"}`)
	say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_s","name":"Bash","input":{"command":"sleep 6"}}]}}`)
	line, _ := stdin.ReadString('\n')
	var sent struct {
		UUID    string `json:"uuid"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	_ = json.Unmarshal([]byte(line), &sent)
	var text, kinds string
	for _, block := range sent.Message.Content {
		text += block.Text
		kinds += block.Type + " "
	}
	replay := `{"type":"user","isReplay":true,"uuid":` + quote(sent.UUID) + `,"message":{"role":"user","content":[{"type":"text","text":` + quote(text) + `}]}}`
	reply := func(v string) {
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":` + quote(v) + `}]}}`)
	}
	done := `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`
	say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_s","content":"slept"}]}}`)
	switch strings.Fields(prompt)[0] {
	case "steered":
		say(`{"type":"command_lifecycle","command_uuid":` + quote(sent.UUID) + `,"state":"queued"}`)
		say(replay)
		say(`{"type":"command_lifecycle","command_uuid":` + quote(sent.UUID) + `,"state":"started"}`)
		reply("Got " + text + " with " + strings.TrimSpace(kinds))
		say(done)
	case "lastwords":
		reply("All done.")
		say(done)
		time.Sleep(200 * time.Millisecond)
		say(replay)
		reply("And " + text)
		say(done)
	case "limited-steered":
		// The limit ends the turn, then the message, taken as a turn of its own, meets it again.
		playLimit("limit")
		time.Sleep(200 * time.Millisecond)
		say(replay)
		return playLimit("limit")
	case "deaf":
		say(done)
		os.Exit(0)
	case "drop":
		os.Exit(3)
	case "waits":
		reply("Read.")
		time.Sleep(30 * time.Second)
	}
	_, _ = io.Copy(io.Discard, stdin)
	return 0
}

// waitFor waits until the thread's journal holds an entry of this kind.
func (s *setup) waitFor(thread, kind string) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		for _, e := range s.m.Pending() {
			if e.Thread == thread && e.Entry.Kind == kind {
				return
			}
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("no %s entry: %+v", kind, s.m.Pending())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// shape is the entries in a few words each: what a test of the order reads.
func shape(entries []Entry) string {
	var all []string
	for _, e := range entries {
		word := e.Kind
		switch e.Kind {
		case KindPrompt:
			if e.Sent != "" {
				word += ":" + e.Sent
			}
			word += "(" + e.Text + ")"
		case KindTurn:
			word += ":" + e.Status
		}
		all = append(all, word)
	}
	return strings.Join(all, " ")
}

func (s *setup) steering(prompt string) string {
	s.t.Helper()
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, prompt, "sonnet", "ask")
	s.waitFor(thread, KindTool)
	return thread
}

func (s *setup) steer(command, thread, text string) {
	s.m.At("high").SteerOnce(command, thread, text, "opus", "accept-all")
}

func TestAMessageSentNowJoinsTheRunningTurn(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("steered first")
	s.steer(msgA, thread, "not that file")
	entries := s.waitTurns(thread, 1)
	if got, want := shape(entries), "prompt(steered first) tool tool-result prompt:during(not that file) text turn:done"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	// It takes the running turn's model and mode, not the ones the composer showed (decision 0114).
	sent := entries[3]
	if sent.Message != msgA || sent.Model != "sonnet" || sent.Mode != "ask" {
		t.Errorf("sent %+v", sent)
	}
	if entries[4].Text != "Got not that file with text" {
		t.Errorf("the agent read %q", entries[4].Text)
	}
	if calls := s.calls(); len(calls) != 1 {
		t.Errorf("%d processes", len(calls))
	}
}

// The same command twice runs once (decision 0086), while it goes in and after.
func TestAMessageSentNowRunsOnce(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("steered first")
	s.steer(msgA, thread, "once")
	s.steer(msgA, thread, "once")
	s.waitTurns(thread, 1)
	s.steer(msgA, thread, "once")
	time.Sleep(300 * time.Millisecond)
	if got, want := shape(s.waitTurns(thread, 1)), "prompt(steered first) tool tool-result prompt:during(once) text turn:done"; got != want {
		t.Errorf("entries %s\nwant %s", got, want)
	}
	if calls := s.calls(); len(calls) != 1 {
		t.Errorf("%d processes", len(calls))
	}
}

// Given in the agent's last words, it is taken as a turn of its own in the same process.
func TestAMessageSentDuringTheLastReplyBeginsTheNextTurn(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("lastwords")
	s.steer(msgA, thread, "one more thing")
	entries := s.waitTurns(thread, 2)
	if got, want := shape(entries), "prompt(lastwords) tool tool-result text turn:done prompt(one more thing) text turn:done"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	if entries[5].Message != msgA {
		t.Errorf("sent %+v", entries[5])
	}
	if calls := s.calls(); len(calls) != 1 {
		t.Errorf("%d processes", len(calls))
	}
}

// Known not to be taken: they go first, in the order they were sent, with the running turn's settings.
func TestAMessageTheAgentNeverTookRunsNext(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("deaf")
	s.m.Send(thread, "queued before", "sonnet", "ask")
	s.steer(msgA, thread, "first")
	s.steer(msgB, thread, "second")
	entries := s.waitTurns(thread, 4)
	want := "prompt(deaf) tool tool-result turn:done prompt(first) "
	if got := shape(entries); !strings.HasPrefix(got, want) {
		t.Fatalf("entries %s\nwant %s…", got, want)
	}
	var prompts []string
	for _, e := range entries {
		if e.Kind == KindPrompt {
			prompts = append(prompts, e.Text)
			if e.Sent != "" || e.Model != "sonnet" || e.Mode != "ask" {
				t.Errorf("prompt %+v", e)
			}
		}
	}
	if got := strings.Join(prompts, ", "); got != "deaf, first, second, queued before" {
		t.Errorf("prompts %s", got)
	}
}

// The agent ended without saying: the message is not sent again, and the thread says so.
func TestAMessageNobodyCanTellAboutIsNotSentAgain(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("drop")
	s.steer(msgA, thread, "did you get this")
	entries := s.waitTurns(thread, 1)
	time.Sleep(300 * time.Millisecond)
	if got, want := shape(s.waitTurns(thread, 1)), "prompt(drop) tool tool-result prompt:unsure(did you get this) turn:failed"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	if entries[3].Message != msgA {
		t.Errorf("sent %+v", entries[3])
	}
	if calls := s.calls(); len(calls) != 1 {
		t.Errorf("%d processes", len(calls))
	}
}

func TestAStopLeavesAGivenMessageUnsure(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("waits")
	s.steer(msgA, thread, "too late")
	s.waitFor(thread, KindText)
	s.m.Stop(thread)
	entries := s.waitTurns(thread, 1)
	if got, want := shape(entries), "prompt(waits) tool tool-result text prompt:unsure(too late) turn:stopped"; got != want {
		t.Errorf("entries %s\nwant %s", got, want)
	}
}

// A restart of `mima serve` leaves what was given unsure, and takes its command no more.
func TestARestartLeavesAGivenMessageUnsure(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("waits")
	s.steer(msgA, thread, "are you there")
	s.waitFor(thread, KindText)
	s.m.Close()
	s.open()
	entries := s.waitTurns(thread, 1)
	if got, want := shape(entries), "prompt(waits) tool tool-result text prompt:unsure(are you there) turn:failed"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	s.steer(msgA, thread, "are you there")
	time.Sleep(300 * time.Millisecond)
	if got := len(s.waitTurns(thread, 1)); got != len(entries) {
		t.Errorf("%d entries after the command came again", got)
	}
}

// While an approval waits, nothing goes in: the message waits for the end of the turn (decision 0076).
func TestAMessageSentWhileARequestWaitsIsQueued(t *testing.T) {
	s := newSetup(t)
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, "ask", "sonnet", "ask")
	approval := s.waitEntry(KindApproval, 1)
	s.steer(msgA, thread, "after that")
	s.m.Answer(thread, approval.ID, false, false)
	entries := s.waitTurns(thread, 2)
	for _, e := range entries {
		if e.Kind == KindPrompt && e.Sent != "" {
			t.Errorf("went in: %+v", e)
		}
	}
	if calls := s.calls(); len(calls) != 2 || calls[1].Text != "after that" {
		t.Errorf("calls %+v", calls)
	}
}

// Claude Code would read a command as one: it waits, and starts its own turn.
func TestACommandSentNowWaits(t *testing.T) {
	s := newSetup(t)
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, "slow", "sonnet", "ask")
	s.steer(msgA, thread, "/review this")
	entries := s.waitTurns(thread, 2)
	if got, want := shape(entries), "prompt(slow) turn:done prompt(/review this) "; !strings.HasPrefix(got, want) {
		t.Errorf("entries %s\nwant %s…", got, want)
	}
}

func TestAWaitingMessageCanBeSentNow(t *testing.T) {
	s := newSetup(t)
	thread := s.steering("steered first")
	s.m.SendOnce(msgA, thread, "was waiting", "opus", "plan")
	s.m.NowOnce(cmdN, thread, msgA)
	entries := s.waitTurns(thread, 1)
	s.m.NowOnce(cmdN, thread, msgA)
	s.m.NowOnce(msgB, thread, msgA)
	time.Sleep(300 * time.Millisecond)
	if got, want := shape(s.waitTurns(thread, 1)), "prompt(steered first) tool tool-result prompt:during(was waiting) text turn:done"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	if entries[3].Message != msgA || entries[3].Mode != "ask" || entries[3].Model != "sonnet" {
		t.Errorf("sent %+v", entries[3])
	}
	if calls := s.calls(); len(calls) != 1 {
		t.Errorf("%d processes", len(calls))
	}
}

// With nothing running, it is an ordinary message, with its own settings.
func TestAMessageSentNowToAResumedThreadBeginsATurn(t *testing.T) {
	s := newSetup(t)
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, "reply", "sonnet", "ask")
	s.waitTurns(thread, 1)
	s.steer(msgA, thread, "reply again")
	entries := s.waitTurns(thread, 2)
	for _, e := range entries {
		if e.Kind == KindPrompt && e.Text == "reply again" && (e.Sent != "" || e.Model != "opus" || e.Mode != "accept-all") {
			t.Errorf("prompt %+v", e)
		}
	}
	if calls := s.calls(); len(calls) != 2 {
		t.Errorf("%d processes", len(calls))
	}
}

// Sent before the agent listens, it is held, then given; its image goes with it.
func TestAMessageSentWhileTheTurnIsSetUpGoesInWithItsImage(t *testing.T) {
	release := make(chan struct{})
	s := withImages(t, func(_ context.Context, _, image string) ([]byte, error) {
		if image == png.ID {
			<-release
		}
		return []byte("pixels"), nil
	})
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, "steered first", "sonnet", "ask", png)
	s.waitFor(thread, KindPrompt)
	s.m.At("").SteerOnce(msgA, thread, "look", "sonnet", "ask", jpeg)
	close(release)
	entries := s.waitTurns(thread, 1)
	if got, want := shape(entries), "prompt(steered first) tool tool-result prompt:during(look) text turn:done"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	if len(entries[3].Images) != 1 || entries[4].Text != "Got look with image text" {
		t.Errorf("sent %+v, read %q", entries[3], entries[4].Text)
	}
}

// Stop drops what waits to go in, as it drops the queue.
func TestAStopDropsAMessageNotYetGiven(t *testing.T) {
	s := withImages(t, func(ctx context.Context, _, _ string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	s.m.Start(thread, "~/code/api", false, "steered first", "sonnet", "ask", png)
	s.waitFor(thread, KindPrompt)
	s.steer(msgA, thread, "never mind")
	s.m.Stop(thread)
	s.waitTurns(thread, 1)
	s.steer(msgA, thread, "never mind")
	time.Sleep(300 * time.Millisecond)
	if got, want := shape(s.waitTurns(thread, 1)), "prompt(steered first) turn:stopped"; got != want {
		t.Errorf("entries %s\nwant %s", got, want)
	}
}
