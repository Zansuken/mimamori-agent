package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/floor"
)

var t0 = time.Now()

type posted struct {
	Tool     string
	Session  string
	Messages []Message
}

// server plays POST /api/chat: statuses lists the answer to each request in turn, then 202.
type server struct {
	mu       sync.Mutex
	statuses []string
	got      []posted
	http     *httptest.Server
}

func newServer(t *testing.T, statuses ...string) *server {
	s := &server{statuses: statuses}
	s.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		answer := "202"
		if len(s.statuses) > 0 {
			answer, s.statuses = s.statuses[0], s.statuses[1:]
		}
		var body posted
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch answer {
		case "chat-off":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"chat-off"}`))
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			s.got = append(s.got, body)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(s.http.Close)
	return s
}

func prompt(id, text string) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":"2026-12-08T10:00:00.000Z","message":{"content":%q}}`, id, text) + "\n"
}

func setup(t *testing.T, lines ...string) (home, transcript string) {
	home = t.TempDir()
	transcript = filepath.Join(t.TempDir(), "sess-1.jsonl")
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	Track(home, []byte(fmt.Sprintf(`{"transcript_path":%q}`, transcript)), "claude-code", "sess-1")
	return home, transcript
}

func appendTo(t *testing.T, path, text string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(text)
	_ = f.Close()
}

func creds(s *server) credentials.Credentials {
	return credentials.Credentials{API: s.http.URL, Token: "mima_test", MachineID: "m1"}
}

func ids(p posted) []string {
	var out []string
	for _, m := range p.Messages {
		out = append(out, m.ID)
	}
	return out
}

func TestSendPostsWhatIsNewOnceAndNoPath(t *testing.T) {
	s := newServer(t)
	home, transcript := setup(t, prompt("u1", "one"), prompt("u2", "two"))
	if got := Send(context.Background(), s.http.Client(), home, creds(s), t0); got != Done {
		t.Fatalf("outcome %v", got)
	}
	appendTo(t, transcript, prompt("u3", "three")+`{"type":"user","uuid":"u4","message":{"content":"half`)
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 2 {
		t.Fatalf("requests: %d", len(s.got))
	}
	if fmt.Sprint(ids(s.got[0])) != "[u1 u2]" || fmt.Sprint(ids(s.got[1])) != "[u3]" {
		t.Errorf("sent %v then %v", ids(s.got[0]), ids(s.got[1]))
	}
	if s.got[0].Tool != "claude-code" || s.got[0].Session != "sess-1" {
		t.Errorf("batch %+v", s.got[0])
	}
	raw, _ := json.Marshal(s.got)
	if strings.Contains(string(raw), transcript) {
		t.Error("the transcript's path left the machine")
	}
}

func TestTheFirstReadKeepsTheLast200Messages(t *testing.T) {
	s := newServer(t)
	var lines []string
	for i := range 250 {
		lines = append(lines, prompt(fmt.Sprintf("u%d", i), "p"))
	}
	home, _ := setup(t, lines...)
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 1 || len(s.got[0].Messages) != MaxBatch || s.got[0].Messages[0].ID != "u50" {
		t.Errorf("got %d requests", len(s.got))
	}
}

func TestARetryKeepsTheOffsetAndChatOffForgetsEveryNote(t *testing.T) {
	s := newServer(t, "500")
	home, _ := setup(t, prompt("u1", "one"))
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 1 || fmt.Sprint(ids(s.got[0])) != "[u1]" {
		t.Fatalf("after a retry: %+v", s.got)
	}

	off := newServer(t, "chat-off")
	home, _ = setup(t, prompt("u1", "one"))
	if got := Send(context.Background(), off.http.Client(), home, creds(off), t0); got != Off {
		t.Errorf("outcome %v", got)
	}
	if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
		t.Error("the notes are still there")
	}

	gone := newServer(t, "401")
	home, _ = setup(t, prompt("u1", "one"))
	if got := Send(context.Background(), gone.http.Client(), home, creds(gone), t0); got != Unlinked {
		t.Errorf("outcome %v", got)
	}
}

func TestANoteWhoseTranscriptIsOldOrGoneIsDeleted(t *testing.T) {
	s := newServer(t)
	home, transcript := setup(t, prompt("u1", "one"))
	old := t0.Add(-Kept - time.Minute)
	_ = os.Chtimes(transcript, old, old)
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 0 || len(s.got) != 0 {
		t.Errorf("notes %v, requests %d", notes, len(s.got))
	}
}

// abs is a path made absolute on Windows too, where one needs its drive.
func abs(path string) string {
	if runtime.GOOS == "windows" {
		return "C:" + path
	}
	return path
}

func TestTrackNotesOnceAndOnlyTheKnownTools(t *testing.T) {
	home := t.TempDir()
	Track(home, []byte(`{"transcript_path":"`+abs("/a/one.jsonl")+`"}`), "claude-code", "s")
	Track(home, []byte(`{"transcript_path":"`+abs("/a/two.jsonl")+`"}`), "claude-code", "s")
	Track(home, []byte(`{"transcript_path":"`+abs("/a/x.jsonl")+`"}`), "other", "o")
	Track(home, []byte(`{"transcript_path":"relative.jsonl"}`), "claude-code", "r")
	notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json"))
	if len(notes) != 1 {
		t.Fatalf("notes: %v", notes)
	}
	note, _ := load(notes[0])
	if note.Path != abs("/a/one.jsonl") || note.Offset != 0 {
		t.Errorf("note %+v", note)
	}
	Track(home, []byte(`{"transcript_path":"`+abs("/a/c.jsonl")+`"}`), "cursor", "c")
	Track(home, []byte(`{"transcript_path":"`+abs("/a/g/chat_history.jsonl")+`"}`), "grok", "g")
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 3 {
		t.Errorf("notes: %v", notes)
	}
}

func TestALineWithoutATimeIsDatedWhenRead(t *testing.T) {
	s := newServer(t)
	home, _ := setup(t, `{"type":"user","uuid":"u1","message":{"content":"no time"}}`+"\n")
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 1 || s.got[0].Messages[0].At != t0.UTC().Format(time.RFC3339Nano) {
		t.Errorf("got %+v", s.got)
	}
}

func toolUse(id string, names ...string) string {
	var blocks []string
	for _, n := range names {
		blocks = append(blocks, fmt.Sprintf(`{"type":"tool_use","name":%q,"input":{"command":"cat SECRET.txt"}}`, n))
	}
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"timestamp":"2026-12-08T10:00:01.000Z","message":{"content":[{"type":"text","text":"SECRET reply"},%s]}}`, id, strings.Join(blocks, ",")) + "\n"
}

func TestASubagentRunSendsOnlyItsToolNamesMarkedWithTheRun(t *testing.T) {
	s := newServer(t)
	home, transcript := setup(t, prompt("u1", "one"))
	TrackSubagent(home, "claude-code", "sess-1", event.Subagent{Run: "a1b2", Type: "Explore"})
	TrackSubagent(home, "claude-code", "sess-1", event.Subagent{Run: "../x", Type: "Explore"})
	dir := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "agent-a1b2.jsonl")
	if err := os.WriteFile(sub, []byte(prompt("s0", "SECRET task")+toolUse("s1", "Grep", "Read")), 0o600); err != nil {
		t.Fatal(err)
	}
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	appendTo(t, sub, toolUse("s2", "Glob"))
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 2 {
		t.Fatalf("requests: %d", len(s.got))
	}
	if fmt.Sprint(ids(s.got[0])) != "[u1 s1 s1:1]" || fmt.Sprint(ids(s.got[1])) != "[s2]" {
		t.Errorf("sent %v then %v", ids(s.got[0]), ids(s.got[1]))
	}
	for _, m := range s.got[0].Messages[1:] {
		if m.Role != RoleTool || m.Subagent == nil || m.Subagent.Run != "a1b2" || m.Subagent.Type != "Explore" {
			t.Errorf("subagent message %+v", m)
		}
	}
	raw, _ := json.Marshal(s.got)
	if strings.Contains(string(raw), "SECRET") {
		t.Error("a subagent's prompt, reply or tool input left the machine")
	}
}

func TestTrackSubagentKeepsToClaudeCode(t *testing.T) {
	home := t.TempDir()
	TrackSubagent(home, "codex", "sess-1", event.Subagent{Run: "r", Type: "worker"})
	if paths, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(paths) != 0 {
		t.Errorf("notes %v", paths)
	}
}

// Decision 0099: a copy of a terminal session holds everything said in it; only what is said after the copy is shared.
func TestACopiedSessionSharesNothingFromBeforeTheCopy(t *testing.T) {
	s := newServer(t)
	later := `{"type":"user","uuid":"new","timestamp":"2026-12-08T11:00:00.000Z","message":{"content":"after"}}` + "\n"
	undated := `{"type":"user","uuid":"undated","message":{"content":"no time"}}` + "\n"
	home, _ := setup(t, prompt("u1", "SECRET-BEFORE"), undated, later)
	if err := floor.Set(home, "sess-1", time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	Send(context.Background(), s.http.Client(), home, creds(s), t0)
	if len(s.got) != 1 || fmt.Sprint(ids(s.got[0])) != "[new]" {
		t.Errorf("sent %+v", s.got)
	}
}
