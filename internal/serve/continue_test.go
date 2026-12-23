package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Ironclad rule 5: the answer to a fetch is the fixture packages/protocol checks, a code and nothing git said.
func TestThreadFetchedMatchesTheContract(t *testing.T) {
	for name, failure := range map[string]string{"thread-fetched": "", "thread-fetched-failed": "branch-gone"} {
		got, err := json.Marshal(NewThreadFetched(threadID, commandID, failure))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, raw); err != nil || string(got) != want.String() {
			t.Errorf("%s: got %s\nwant %s", name, got, want.String())
		}
	}
}

// A fetch is answered by what it brought, not confirmed: the answer says it was taken.
func TestAFetchIsAnsweredOverTheChannel(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	answer := `{"type":"thread-fetched","thread":"` + threadID + `","command":"` + commandID + `","failure":"not-linked"}`
	conn := newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"thread-fetch","thread":"` + threadID + `","command":"` + commandID + `","path":"~/code/api","branch":"main"}`}
			waitFor(t, func() bool { return countPrefix(conn.wrote(), answer) == 1 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if countPrefix(conn.wrote(), answer) != 1 || countPrefix(conn.wrote(), `{"type":"thread-confirm"`) != 0 {
		t.Errorf("wrote %q", conn.wrote())
	}
}

// Decision 0098: a fetch, a push and a start from a branch, as the room writes them.
func TestParseContinueCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"thread-fetch": {Type: "thread-fetch", Thread: threadID, ID: commandID, Path: "~/code/api", Branch: "mimamori/1c2d3e4f", Base: "dev"},
		"thread-push-confirmed": {Type: "thread-push", Thread: threadID, ID: commandID, Branch: "mimamori/1c2d3e4f",
			Message: "Work in progress from Fix the flaky login test"},
		"thread-start-from": {Type: "thread-start", Thread: threadID, ID: commandID, Agent: "claude-code", Path: "~/code/api", Worktree: true,
			Text: "Continue: Fix the flaky login test", Model: "sonnet", Mode: "ask", From: "mimamori/1c2d3e4f", Base: "dev"},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if cmd, err := ParseCommand(string(raw)); err != nil || !reflect.DeepEqual(cmd, want) {
			t.Errorf("%s: %+v %v", name, cmd, err)
		}
	}
}
