package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/usage"
)

// A driven Grok thread is one line in the live view, under the thread's id; its usage is noted under Grok's own session,
// where Grok writes it (decisions 0046 and 0108).
func TestADrivenGrokThreadIsKnownByItsID(t *testing.T) {
	const thread, own = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "019b0a3e-7c2d-7a41-9f3e-2b8d4c6e1a57"
	prompt := `{"hook_event_name":"UserPromptSubmit","hookEventName":"user_prompt_submit","session_id":"` + own +
		`","sessionId":"` + own + `","cwd":"/Users/ada/code/acme-api","prompt":"SECRET prompt"}`
	for _, tc := range []struct{ thread, want string }{{"", own}, {thread, thread}, {"not an id", own}} {
		grokHome := t.TempDir()
		if err := os.MkdirAll(filepath.Join(grokHome, "sessions", "acme", own), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GROK_HOME", grokHome)
		home := linkedHome(t)
		if err := state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		Run(Options{Via: event.ViaClaude, Stdin: strings.NewReader(prompt), Stdout: &out, Home: home,
			Now: func() time.Time { return t0 }, NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start,
			Thread: tc.thread})
		events := queued(t, home)
		if len(events) != 1 || events[0].Session != tc.want || events[0].Tool != "grok" {
			t.Errorf("%q: queued %+v", tc.thread, events)
		}
		notes, _ := filepath.Glob(filepath.Join(usage.Dir(home), "*"))
		if len(notes) != 1 {
			t.Fatalf("%q: usage notes %v", tc.thread, notes)
		}
		if raw, _ := os.ReadFile(notes[0]); !strings.Contains(string(raw), own) || strings.Contains(string(raw), thread) {
			t.Errorf("%q: noted %s", tc.thread, raw)
		}
	}
}
