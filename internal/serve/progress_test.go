package serve

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The test binary stands for `pi` when MIMA_SLOW_PI is set: it writes one reply, a piece at a time.
func init() {
	if os.Getenv("MIMA_SLOW_PI") == "" {
		return
	}
	in := bufio.NewReader(os.Stdin)
	_, _ = in.ReadString('\n')
	fmt.Println(`{"type":"turn_start"}`)
	fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":0}}`)
	for range 100 {
		time.Sleep(10 * time.Millisecond)
		fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"word "}}`)
	}
	fmt.Println(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"words"}],"stopReason":"stop"}}`)
	fmt.Println(`{"type":"agent_settled","aborted":false}`)
	_, _ = in.ReadString('\n')
	os.Exit(0)
}

// Ironclad rule 5: the progress the daemon sends is byte for byte the fixtures packages/protocol checks.
func TestThreadProgressMatchesTheContract(t *testing.T) {
	for name, p := range map[string]drive.Progress{
		"reading": {Thread: threadID, Seq: 4, Doing: drive.DoingReading},
		"reply":   {Thread: threadID, Seq: 4, Doing: drive.DoingReply, Chars: 1240},
		"tool":    {Thread: threadID, Seq: 4, Doing: drive.DoingTool, Tool: "edit", Summary: "src/chat-view.ts", Chars: 1240},
	} {
		got, _ := json.Marshal(NewThreadProgress(p))
		raw, err := os.ReadFile(filepath.Join(contract, "runner", "thread-progress-"+name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Join(strings.Fields(string(raw)), ""); string(got) != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

// A step's progress goes now and then, not with each piece, and stops with the step's entry.
func TestProgressIsSentNowAndThen(t *testing.T) {
	t.Setenv("MIMA_SLOW_PI", "1")
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.pi = os.Executable
	h.progressEvery = 200 * time.Millisecond
	h.ping = 2 * time.Second
	if err := os.MkdirAll(filepath.Join(h.home, "code", "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	conn := newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"p1","path":"~/code/api"}]}`}
			conn.reads <- readResult{text: `{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","worktree":false,"prompt":"Go","model":"default","mode":"ask","agent":"pi"}`}
			// The prompt, the reply and the turn.
			waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"thread-entry"`) == 3 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	var chars []int
	over := false
	for _, text := range conn.wrote() {
		if strings.Contains(text, `"kind":"text"`) {
			over = true
		}
		var p ThreadProgress
		if !strings.HasPrefix(text, `{"type":"thread-progress"`) || json.Unmarshal([]byte(text), &p) != nil {
			continue
		}
		if over {
			t.Errorf("after the reply's entry: %s", text)
		}
		if p.Doing == drive.DoingReply {
			chars = append(chars, p.Chars)
		}
	}
	// The reply takes a second or more, in 100 pieces: some updates, far fewer than the pieces.
	if len(chars) < 2 || len(chars) > 30 {
		t.Fatalf("%d updates: %v\n%s", len(chars), chars, strings.Join(conn.wrote(), "\n"))
	}
	for i := 1; i < len(chars); i++ {
		if chars[i] <= chars[i-1] {
			t.Errorf("the count does not grow: %v", chars)
		}
	}
}
