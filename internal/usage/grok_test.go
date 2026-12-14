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

const grokID = "019b0a3e-7c2d-7a41-9f3e-2b8d4c6e1a57"

// The contract (ironclad rule 5): what mima builds from grok's usage.json fixture is the batch packages/protocol
// accepts.
func TestGrokRepliesFromTheUsageFixtureMatchTheContract(t *testing.T) {
	u, err := loadGrok(filepath.Join(contract, "grok.usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	project := "acme-api"
	got := Batch{Tool: "grok", Session: grokID, Project: &project, Replies: GrokReplies(u, grokID, 0)}
	raw, err := os.ReadFile(filepath.Join(contract, "grok.expected.json"))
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
}

// One reply per turn and model; an unfinished turn waits; a turn without modelUsage falls back to its primary model.
func TestGrokRepliesSplitByModelAndSkipUnfinishedTurns(t *testing.T) {
	u := grokUsage{Turns: []grokTurn{
		{TurnNumber: 1, EndedAt: "2026-12-08T12:00:00Z", ModelUsage: map[string]grokCounts{
			"grok-4.7":      {InputTokens: 10, OutputTokens: 1, ModelCalls: 1},
			"grok-4.7-mini": {InputTokens: 5, OutputTokens: 1, ModelCalls: 3},
		}},
		{TurnNumber: 2, EndedAt: "2026-12-08T12:01:00Z", PrimaryModelID: "grok-4.7",
			grokCounts: grokCounts{InputTokens: 7, OutputTokens: 2, ModelCalls: 1}},
		{TurnNumber: 3, ModelUsage: map[string]grokCounts{"grok-4.7": {InputTokens: 1, ModelCalls: 1}}},
		{TurnNumber: 4, EndedAt: "2026-12-08T12:02:00Z", ModelUsage: map[string]grokCounts{"grok-4.7": {ModelCalls: 0}}},
	}}
	var ids []string
	for _, r := range GrokReplies(u, "s1", 0) {
		ids = append(ids, r.ID)
		if r.Cost != nil {
			t.Errorf("cost without costUsdTicks: %+v", r)
		}
	}
	want := []string{"s1:1:grok-4.7", "s1:1:grok-4.7-mini", "s1:2:grok-4.7"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("got %v, want %v", ids, want)
	}
	if got := GrokReplies(u, "s1", 1); len(got) != 1 || got[0].ID != "s1:2:grok-4.7" {
		t.Errorf("after turn 1: %+v", got)
	}
}

// Counts, never words: a reply built from usage.json has only the contract's fields.
func TestAGrokReplyCarriesOnlyTheModelAndTokenCounts(t *testing.T) {
	u, _ := loadGrok(filepath.Join(contract, "grok.usage.json"))
	raw, _ := json.Marshal(GrokReplies(u, grokID, 0))
	var fields []map[string]any
	_ = json.Unmarshal(raw, &fields)
	for _, f := range fields {
		for k := range f {
			switch k {
			case "id", "at", "model", "input", "output", "cacheRead", "cacheCreation", "cacheCreation1h", "replies", "cost":
			default:
				t.Errorf("unexpected field %q", k)
			}
		}
	}
}

// grokSessionDir makes `<grok home>/sessions/<cwd>/<session>` with the given usage.json (none when empty).
func grokSessionDir(t *testing.T, grokHome, usageJSON string) string {
	dir := filepath.Join(grokHome, "sessions", "%2FUsers%2Fada%2Fcode%2Facme-api", grokID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if usageJSON != "" {
		if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(usageJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func grokTurnsJSON(n int) string {
	var turns []map[string]any
	for i := 1; i <= n; i++ {
		turns = append(turns, map[string]any{"turnNumber": i, "endedAt": "2026-12-08T12:00:0" + string(rune('0'+i)) + "Z",
			"modelUsage": map[string]any{"grok-4.7": map[string]any{"inputTokens": 100, "outputTokens": 10, "modelCalls": 1}}})
	}
	raw, _ := json.Marshal(map[string]any{"turns": turns, "updatedAt": "SECRET"})
	return string(raw)
}

func trackGrokSession(home string) {
	project := "acme-api"
	Track(home, []byte(`{"hookEventName":"stop","transcript_path":"/ignored/updates.jsonl"}`), "grok", grokID, &project)
}

// The hook notes the session's usage.json and the turns it holds: only turns ended after that are sent, each once.
func TestSendPostsGrokTurnsOnceAndOnlyThoseAfterTheNote(t *testing.T) {
	home := t.TempDir()
	grokHomeDir := filepath.Join(home, ".grok")
	dir := grokSessionDir(t, grokHomeDir, grokTurnsJSON(1))
	trackGrokSession(home)
	write(t, filepath.Join(dir, "updates.jsonl"), `{"text":"SECRET prompt"}`+"\n")
	if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(grokTurnsJSON(3)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(t)
	if got := Send(context.Background(), http.DefaultClient, home, creds(s), time.Now()); got != Done {
		t.Fatalf("outcome %v", got)
	}
	want := []string{grokID + ":2:grok-4.7", grokID + ":3:grok-4.7"}
	if ids := s.ids(); !reflect.DeepEqual(ids, want) {
		t.Errorf("sent %v, want %v", ids, want)
	}
	if b := s.got[0]; b.Tool != "grok" || b.Session != grokID || b.Project == nil || *b.Project != "acme-api" {
		t.Errorf("batch %+v", b)
	}
	raw, _ := json.Marshal(s.got)
	if bytes.Contains(raw, []byte("SECRET")) {
		t.Errorf("content leaked: %s", raw)
	}
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); len(ids) != 2 {
		t.Errorf("sent again: %v", ids)
	}
}

// A session noted before its first turn counts that turn; GROK_HOME moves grok's folder.
func TestTrackGrokBeforeTheFirstTurnAndUnderGrokHome(t *testing.T) {
	home := t.TempDir()
	custom := t.TempDir()
	t.Setenv("GROK_HOME", custom)
	dir := grokSessionDir(t, custom, "")
	trackGrokSession(home)
	if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(grokTurnsJSON(1)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{grokID + ":1:grok-4.7"}) {
		t.Errorf("sent %v", ids)
	}
}

// No session folder, or a session id that is not a plain id: nothing is noted.
func TestTrackGrokNeedsItsSessionFolder(t *testing.T) {
	home := t.TempDir()
	Track(home, []byte(`{}`), "grok", grokID, nil)
	grokSessionDir(t, filepath.Join(home, ".grok"), "")
	Track(home, []byte(`{}`), "grok", "../*", nil)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 0 {
		t.Errorf("noted %v", notes)
	}
	Track(home, []byte(`{}`), "grok", grokID, nil)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 1 {
		t.Errorf("noted %v", notes)
	}
}
