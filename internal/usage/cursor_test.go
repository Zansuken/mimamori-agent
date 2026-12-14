package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

var stopAt = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// The contract (ironclad rule 5): what mima builds from the editor's stop fixture is the batch packages/protocol
// accepts, and none of the payload's other fields.
func TestCursorReplyFromTheStopFixtureMatchesTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "cursor.stop.input.json"))
	if err != nil {
		t.Fatal(err)
	}
	reply, ok := CursorReply(raw, stopAt)
	if !ok {
		t.Fatal("no reply")
	}
	project := "acme-web"
	got := Batch{Tool: "cursor", Session: "conv-9", Project: &project, Replies: []Reply{reply}}
	wantRaw, err := os.ReadFile(filepath.Join(contract, "cursor.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want Batch
	if err := json.Unmarshal(wantRaw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		t.Errorf("got %s\nwant %s", gotJSON, wantRaw)
	}
	out, _ := json.Marshal(got)
	if bytes.Contains(out, []byte("SECRET")) || bytes.Contains(out, []byte("/Users")) {
		t.Errorf("content leaked: %s", out)
	}
}

// No counts, another hook, or no ids: nothing, never a row of zeros. model_id wins over the legacy slug.
func TestCursorReplyNeedsTheFourCountsOfAStop(t *testing.T) {
	cases := map[string]string{
		"no counts":     `{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","model":"m"}`,
		"one missing":   `{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","model":"m","input_tokens":1,"output_tokens":1,"cache_read_tokens":0}`,
		"another hook":  `{"hook_event_name":"afterAgentResponse","text":"SECRET","conversation_id":"c","generation_id":"g","model":"m","input_tokens":1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`,
		"no generation": `{"hook_event_name":"stop","conversation_id":"c","model":"m","input_tokens":1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`,
		"no model":      `{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","input_tokens":1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`,
		"negative":      `{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","model":"m","input_tokens":-1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`,
	}
	for name, raw := range cases {
		if reply, ok := CursorReply([]byte(raw), stopAt); ok {
			t.Errorf("%s: got %+v", name, reply)
		}
	}
	reply, ok := CursorReply([]byte(`{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","model":"default","model_id":"grok-4.7","input_tokens":10,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`), stopAt)
	if !ok || reply.Model != "grok-4.7" || reply.ID != "c:g" || reply.Cost != nil {
		t.Errorf("got %+v, %v", reply, ok)
	}
}

func holdStop(home, generation string) {
	project := "acme-web"
	raw := `{"hook_event_name":"stop","conversation_id":"conv-9","generation_id":"` + generation +
		`","model":"grok-4.7-medium","input_tokens":10,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`
	Hold(home, []byte(raw), "cursor", "conv-9", &project, stopAt)
}

// Held turns are sent by flush, each once; a turn the server could not take waits for the next flush.
func TestSendPostsHeldEditorTurnsOnce(t *testing.T) {
	home := t.TempDir()
	holdStop(home, "gen-1")
	holdStop(home, "gen-1")
	Hold(home, []byte(`{"hook_event_name":"stop"}`), "cursor", "conv-9", nil, stopAt)
	Hold(home, []byte(`{"hook_event_name":"stop","conversation_id":"c","generation_id":"g","model":"m","input_tokens":1,"output_tokens":1,"cache_read_tokens":0,"cache_write_tokens":0}`), "claude-code", "s", nil, stopAt)

	failing := newServer(t, "500")
	Send(context.Background(), http.DefaultClient, home, creds(failing), stopAt)
	s := newServer(t)
	if got := Send(context.Background(), http.DefaultClient, home, creds(s), stopAt); got != Done {
		t.Fatalf("outcome %v", got)
	}
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"conv-9:gen-1"}) {
		t.Errorf("sent %v", ids)
	}
	if b := s.got[0]; b.Tool != "cursor" || b.Session != "conv-9" || b.Project == nil || *b.Project != "acme-web" {
		t.Errorf("batch %+v", b)
	}
	Send(context.Background(), http.DefaultClient, home, creds(s), stopAt)
	if ids := s.ids(); len(ids) != 1 {
		t.Errorf("sent again: %v", ids)
	}
}

// Usage off drops what was held; a held turn too old to matter is dropped.
func TestHeldEditorTurnsGoWhenUsageIsOffOrTheyAreStale(t *testing.T) {
	home := t.TempDir()
	holdStop(home, "gen-1")
	if got := Send(context.Background(), http.DefaultClient, home, creds(newServer(t, "usage-off")), stopAt); got != Off {
		t.Errorf("outcome %v", got)
	}
	if files, _ := filepath.Glob(filepath.Join(pendingDir(home), "*.json")); len(files) != 0 {
		t.Errorf("kept %v", files)
	}
	holdStop(home, "gen-2")
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), stopAt.Add(PendingKept+time.Hour))
	if ids := s.ids(); len(ids) != 0 {
		t.Errorf("sent a stale turn: %v", ids)
	}
}

// The editor's own rule for an input that may or may not count the cache.
func TestCursorFreshInputFollowsTheEditorsRule(t *testing.T) {
	for _, c := range []struct{ input, read, write, want int64 }{
		{1000, 600, 100, 300}, // input includes the cache
		{300, 600, 100, 300},  // input is already the fresh part
		{500, 0, 0, 500},      // no cache
		{700, 600, 100, 0},    // all from the cache
	} {
		if got := cursorFreshInput(c.input, c.read, c.write); got != c.want {
			t.Errorf("%+v: got %d", c, got)
		}
	}
}
