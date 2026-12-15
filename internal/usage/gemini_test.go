package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The contract (ironclad rule 5): what mima reads from Gemini CLI's session file fixture is the batch packages/protocol
// accepts. A message rewritten with its tokens counts once; user, info and metadata lines, and a reply with no counts,
// give nothing; no text leaves.
func TestGeminiRepliesFromTheSessionFixtureMatchTheContract(t *testing.T) {
	project := "acme-api"
	got := Batch{Tool: "gemini", Session: "8f3c2a1e-5b7d-4e9f-a0c1-2d3e4f5a6b7c", Project: &project,
		Replies: GeminiReplies(lines(t, filepath.Join(contract, "gemini.session.jsonl")))}
	raw, err := os.ReadFile(filepath.Join(contract, "gemini.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want Batch
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		t.Errorf("got %s\nwant %s", gotJSON, raw)
	}
	out, _ := json.Marshal(got)
	if bytes.Contains(out, []byte("SECRET")) {
		t.Errorf("content leaked: %s", out)
	}
}

func geminiTestLine(id string, output int) string {
	return fmt.Sprintf(`{"id":%q,"timestamp":"2026-12-15T10:00:05.000Z","type":"gemini","content":[{"text":"SECRET"}],"tokens":{"input":100,"output":%d,"cached":40,"thoughts":5,"tool":0,"total":0},"model":"gemini-3.8-flash"}`, id, output) + "\n"
}

func trackGemini(home, transcript string) {
	project := "acme-api"
	Track(home, []byte(fmt.Sprintf(`{"session_id":"g-1","transcript_path":%q,"hook_event_name":"BeforeAgent"}`, transcript)), "gemini", "g-1", &project)
}

// Usage counts from the moment the machine knew it was on, as for Claude Code; a session file Gemini rewrites shorter
// is read again from its top, and the server drops what it already has.
func TestSendReadsGeminiSessionFilesAndStartsOverWhenOneShrinks(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "chats", "session-2026-12-15T10-00-g1.jsonl")
	write(t, transcript, geminiTestLine("before-usage-on", 10))
	trackGemini(home, transcript)
	write(t, transcript, geminiTestLine("g1", 10)+geminiTestLine("g2", 20))
	s := newServer(t)
	if got := Send(context.Background(), http.DefaultClient, home, creds(s), time.Now()); got != Done {
		t.Fatalf("outcome %v", got)
	}
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"g1", "g2"}) {
		t.Errorf("sent %v", ids)
	}
	if b := s.got[0]; b.Tool != "gemini" || b.Session != "g-1" || b.Replies[0].Input != 60 || b.Replies[0].Output != 15 {
		t.Errorf("batch %+v", b)
	}
	// Gemini rewrites the file with fewer bytes: read from the top again.
	if err := os.WriteFile(transcript, []byte(geminiTestLine("g3", 30)), 0o600); err != nil {
		t.Fatal(err)
	}
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"g1", "g2", "g3"}) {
		t.Errorf("sent %v", ids)
	}
}

func TestTrackNotesAGeminiSessionOnlyWithAnAbsoluteJSONLFile(t *testing.T) {
	home := t.TempDir()
	for _, path := range []string{"", "chats/session.jsonl", "/tmp/session.json"} {
		trackGemini(home, path)
	}
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 0 {
		t.Errorf("noted %v", notes)
	}
}
