package serve

import (
	"bytes"
	"encoding/json"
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
