package hook

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

const drivenThread = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"

// hooked runs one hook call at at, as the daemon's turn (thread, claude) or a terminal's (both empty).
func hooked(home, via, input, thread, claude string, at time.Time) {
	var out bytes.Buffer
	Run(Options{Via: via, Stdin: strings.NewReader(input), Stdout: &out, Home: home, Thread: thread, Driven: claude,
		Now: func() time.Time { return at }, NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start})
}

// sharing is a linked home of a member who shares their chat.
func sharing(t *testing.T) string {
	t.Helper()
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true}); err != nil {
		t.Fatal(err)
	}
	return home
}

// sent is what flush posts to /api/chat.
func sent(t *testing.T, home string) string {
	t.Helper()
	var bodies strings.Builder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(&bodies, r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	chat.Send(context.Background(), server.Client(), home,
		credentials.Credentials{API: server.URL, Token: "mima_test"}, time.Now())
	return bodies.String()
}

func transcript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(path)
}

func claudeLine(id, text string, at time.Time) string {
	return `{"type":"user","uuid":"` + id + `","timestamp":"` + at.Format(time.RFC3339Nano) +
		`","message":{"role":"user","content":"` + text + `"}}`
}

// A driven thread's content never goes through the shared chat (decisions 0027 and 0065), whatever the agent.
func TestADrivenTurnNotesNoChat(t *testing.T) {
	path := transcript(t, claudeLine("u1", "SECRET", t0))
	in := func(fields string) string {
		return `{` + fields + `,"cwd":"/Users/ada/code/acme-api","prompt":"SECRET"}`
	}
	for _, tc := range []struct{ name, via, input, thread, claude string }{
		{"claude", event.ViaClaude, in(`"session_id":"` + drivenThread + `","hook_event_name":"UserPromptSubmit","transcript_path":"` + path + `"`), "", drivenThread},
		{"codex", event.ViaCodex, in(`"session_id":"own-1","hook_event_name":"UserPromptSubmit"`), drivenThread, ""},
		{"gemini", event.ViaGemini, in(`"session_id":"own-1","hook_event_name":"BeforeAgent"`), drivenThread, ""},
		{"antigravity", event.ViaAntigravity, `{"conversationId":"own-1","hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"SECRET","workspacePaths":["/Users/ada/code/acme-api"],"transcriptPath":"` + path + `"}`, drivenThread, ""},
		{"grok", event.ViaClaude, in(`"session_id":"own-1","sessionId":"own-1","hook_event_name":"UserPromptSubmit","hookEventName":"user_prompt_submit","transcript_path":"` + path + `"`), drivenThread, ""},
	} {
		home := sharing(t)
		hooked(home, tc.via, tc.input, tc.thread, tc.claude, t0)
		if notes, _ := filepath.Glob(filepath.Join(chat.Dir(home), "*")); len(notes) != 0 {
			t.Errorf("%s: noted %v", tc.name, notes)
		}
		if events := queued(t, home); len(events) != 1 {
			t.Errorf("%s: queued %+v", tc.name, events)
		}
	}
}

// A note an older mima took of a driven thread is dropped at its next hook.
func TestAnEarlierNoteOfADrivenThreadIsNeverSent(t *testing.T) {
	home := sharing(t)
	input := `{"session_id":"` + drivenThread + `","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop","transcript_path":"` +
		transcript(t, claudeLine("u1", "SECRET", t0)) + `"}`
	hooked(home, event.ViaClaude, input, "", "", t0)
	hooked(home, event.ViaClaude, input, "", drivenThread, t0)
	if body := sent(t, home); body != "" {
		t.Errorf("sent %s", body)
	}
}

// Its session continued in a terminal shares only what is said there, under the agent's own id too (Grok's).
func TestATerminalResumeSendsNothingSaidInTheThread(t *testing.T) {
	grokLine := func(text string, at time.Time) string {
		return `{"timestamp_us":` + strconv.FormatInt(at.UnixMicro(), 10) + `,"method":"session/update","params":{"update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"` +
			text + `"}},"_meta":{"eventId":"` + text + `","promptId":"` + text + `"}}}`
	}
	before, after := t0.Add(-time.Minute), t0.Add(time.Hour)
	for _, tc := range []struct{ name, thread, claude, own, extra, path string }{
		{"claude", "", drivenThread, drivenThread, "",
			transcript(t, claudeLine("u1", "SECRET", before), claudeLine("u2", "in the terminal", after))},
		{"grok", drivenThread, "", "own-1", `,"sessionId":"own-1","hookEventName":"stop"`,
			transcript(t, grokLine("SECRET", before), grokLine("in the terminal", after))},
	} {
		home := sharing(t)
		input := `{"session_id":"` + tc.own + `","cwd":"/Users/ada/code/acme-api","hook_event_name":"Stop","transcript_path":"` +
			tc.path + `"` + tc.extra + `}`
		hooked(home, event.ViaClaude, input, tc.thread, tc.claude, t0)
		hooked(home, event.ViaClaude, input, "", "", after)
		body := sent(t, home)
		if strings.Contains(body, "SECRET") || !strings.Contains(body, "in the terminal") {
			t.Errorf("%s: sent %q", tc.name, body)
		}
	}
}
