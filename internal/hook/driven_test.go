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
	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/usage"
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

// A Claude Code thread that went back runs in another session: it keeps the thread's name in the live view, its usage is
// counted from the copy on, once, and none of it is shared. An agent it starts keeps its own name (decision 0116).
func TestAThreadThatWentBackKeepsItsName(t *testing.T) {
	const copied, nested = "5d0c0f4e-6f0b-4b52-9a51-0c1d2e3f4a5b", "11111111-2222-4333-8444-555555555555"
	home := linkedHome(t)
	if err := state.Save(home, state.State{Chat: true, Scope: &state.Scope{Usage: true}}); err != nil {
		t.Fatal(err)
	}
	reply := func(id string, at time.Time) string {
		return `{"type":"assistant","timestamp":"` + at.Format(time.RFC3339Nano) + `","message":{"id":"` + id +
			`","model":"claude-haiku-5-5","usage":{"input_tokens":10,"output_tokens":1}}}`
	}
	folder := t.TempDir()
	path := func(session string) string { return filepath.ToSlash(filepath.Join(folder, session+".jsonl")) }
	put := func(session string, lines ...string) {
		if err := os.WriteFile(path(session), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(event, session, thread, own string, at time.Time) {
		var out bytes.Buffer
		Run(Options{Via: "claude-code", Stdin: strings.NewReader(`{"hook_event_name":"` + event + `","session_id":"` + session +
			`","transcript_path":"` + path(session) + `","cwd":"/x/api","tool_name":"Bash","prompt":"hi"}`), Stdout: &out, Home: home,
			Thread: thread, Own: own, Driven: drivenThread, Now: func() time.Time { return at },
			NewID: func() string { return "evt_test" }, StartSender: (&starter{}).start})
	}
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	put(drivenThread, "")
	call("SessionStart", drivenThread, "", "", start)
	put(drivenThread, "", reply("m1", start.Add(time.Minute)), reply("m2", start.Add(2*time.Minute)))
	// Back to before m2: its first hook may come before or after the copy is written.
	if err := floor.Set(home, copied, start.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	call("SessionStart", copied, drivenThread, copied, start.Add(10*time.Minute))
	put(copied, reply("m1", start.Add(time.Minute)), reply("m3", start.Add(11*time.Minute)))
	call("Stop", copied, drivenThread, copied, start.Add(12*time.Minute))
	call("SessionStart", nested, drivenThread, copied, start.Add(12*time.Minute))

	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	usage.Send(context.Background(), server.Client(), home, credentials.Credentials{API: server.URL, Token: "mima_test"}, time.Now())
	all := strings.Join(bodies, "\n")
	for _, id := range []string{"m1", "m2", "m3"} {
		if got := strings.Count(all, `"id":"`+id+`"`); got != 1 {
			t.Errorf("%s was counted %d times: %s", id, got, all)
		}
	}
	if strings.Contains(all, copied) {
		t.Errorf("the copy's own id was sent: %s", all)
	}
	if got := sent(t, home); got != "" {
		t.Errorf("shared: %s", got)
	}
	var raw []byte
	names, _ := filepath.Glob(filepath.Join(spool.Dir(home), "*"))
	for _, name := range names {
		one, _ := os.ReadFile(name)
		raw = append(raw, one...)
	}
	events := string(raw)
	if strings.Contains(events, copied) || strings.Count(events, drivenThread) != 3 || strings.Count(events, nested) != 1 {
		t.Errorf("events: %s", events)
	}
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
