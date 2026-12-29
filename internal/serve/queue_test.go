package serve

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const (
	queueThread  = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	queueCommand = "9a2d7c1e-3b8f-4a26-9e57-1c0d5b8a4f23"
	queueMessage = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"
)

func TestParseWhatWaitsCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"thread-queue":             {Type: "thread-queue", ID: queueCommand, Thread: queueThread},
		"thread-unsent-send":       {Type: "thread-unsent-send", ID: queueCommand, Thread: queueThread, Waiting: queueMessage},
		"thread-unsent-send-rules": {Type: "thread-unsent-send", ID: queueCommand, Thread: queueThread, Waiting: queueMessage, Rules: &drive.Rules{Mode: "plan"}},
		"thread-unsent-remove":     {Type: "thread-unsent-remove", ID: queueCommand, Thread: queueThread, Waiting: queueMessage},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseCommand(string(raw))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{"thread-queue-no-thread", "thread-queue-a-path", "thread-unsent-send-no-command", "thread-unsent-remove-rules"} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands-invalid", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ParseCommand(string(raw)); err == nil {
			t.Errorf("%s is taken: %+v", name, got)
		}
	}
}

func TestWhatWaitsAnswerMatchesTheContract(t *testing.T) {
	for name, message := range map[string]any{
		"queue": QueueTold{Type: "queue", Command: queueCommand,
			Waiting: []drive.QueueEntry{{ID: queueMessage, Text: "Then write the tests", Attachments: 2},
				{ID: "9a2d7c1e-3b8f-4a26-9e57-1c0d5b8a4f24", Text: "And the docs", Now: true}},
			Unsent: []drive.QueueEntry{{ID: "9a2d7c1e-3b8f-4a26-9e57-1c0d5b8a4f25", Text: "Left by a restart", Held: true}}},
		"queue-empty": queueTold(Command{ID: queueCommand, Thread: queueThread}, drive.QueueReport{}),
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(raw, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// The answer is written by the loop that reads the question: handed to a channel only that loop empties, it froze the
// daemon for good, its pings and its commands with it (0.1.37).
func TestWhatWaitsIsToldAndTheChannelGoesOn(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	conn := newFakeConn()
	told := `{"type":"queue","command":"` + queueCommand + `","waiting":[],"unsent":[]}`
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			for asked := 1; asked <= 2; asked++ {
				conn.reads <- readResult{text: `{"type":"thread-queue","command":"` + queueCommand + `","thread":"` + queueThread + `"}`}
				h.waitFor(func() bool { return countPrefix(conn.wrote(), told) == asked })
			}
			pings := countPrefix(conn.wrote(), ping)
			h.waitFor(func() bool { return countPrefix(conn.wrote(), ping) > pings })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}
