package hook

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/usage"
)

const openCodePrompt = `{"hook_event_name":"UserPromptSubmit","session_id":"ses_1","cwd":"/Users/ada/code/acme-api","prompt":"SECRET prompt","transcript_path":"/Users/ada/SECRET.jsonl"}`

// OpenCode has no usage and no shared chat (decision 0106), and a driven thread is known by its id, as for Codex.
func TestOpenCodeSharesNoChatNoUsageAndKnowsADrivenThread(t *testing.T) {
	const thread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	for _, tc := range []struct{ thread, want string }{{"", "ses_1"}, {thread, thread}, {"not an id", "ses_1"}} {
		home := linkedHome(t)
		if err := state.Save(home, state.State{Chat: true, Scope: &state.Scope{Activity: true, Usage: true, Chat: true}}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		Run(Options{Via: event.ViaOpenCode, Stdin: strings.NewReader(openCodePrompt), Stdout: &out, Home: home,
			Now: func() time.Time { return t0 }, NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start,
			Thread: tc.thread})
		events := queued(t, home)
		if len(events) != 1 || events[0].Session != tc.want || events[0].Tool != "opencode" {
			t.Errorf("%q: queued %+v", tc.thread, events)
		}
		if out.Len() != 0 {
			t.Errorf("printed %q", out.String())
		}
		for _, dir := range []string{chat.Dir(home), usage.Dir(home)} {
			if notes, _ := filepath.Glob(filepath.Join(dir, "*")); len(notes) != 0 {
				t.Errorf("notes %v", notes)
			}
		}
	}
}
