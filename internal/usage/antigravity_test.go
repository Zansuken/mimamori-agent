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
	"slices"
	"strings"
	"testing"
	"time"
)

const agyConversation = "3b6f1d2e-9a4c-4f7e-8b1d-5c2e7a9f0d41"

// A driven thread that went back goes on in a copy whose steps take the same numbers again: each is counted, and agy's
// own id is not sent (decision 0116).
func TestAntigravityStepsOfACopyAreCounted(t *testing.T) {
	home := t.TempDir()
	const thread, first, copied = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "agy-first", "agy-copy"
	step := func(n int) string {
		return fmt.Sprintf(`{"step_index":%d,"type":"PLANNER_RESPONSE","created_at":"2026-12-25T10:00:00Z","model":"g","input_tokens":5,"output_tokens":1}`+"\n", n)
	}
	folder := t.TempDir()
	for _, own := range []string{first, copied} {
		path := filepath.Join(folder, own+".jsonl")
		write(t, path, "")
		TrackOwn(home, []byte(fmt.Sprintf(`{"transcriptPath":%q}`, path)), "antigravity", thread, own, nil)
		write(t, path, step(3)+step(4))
	}
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	ids := s.ids()
	slices.Sort(ids)
	if len(slices.Compact(ids)) != 4 || strings.Contains(strings.Join(ids, " "), "agy-") {
		t.Errorf("sent %v", ids)
	}
	for _, batch := range s.got {
		if batch.Session != thread {
			t.Errorf("counted under %s", batch.Session)
		}
	}
	UntrackOwn(home, "antigravity", thread, copied)
	if left, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(left) != 0 {
		t.Errorf("notes left: %v", left)
	}
}

// The contract (ironclad rule 5): what mima reads from Antigravity's transcript fixture is the batch packages/protocol
// accepts. Only PLANNER_RESPONSE lines with counts give a reply; prompts, tool results and a step still running give
// nothing; no text leaves.
func TestAntigravityRepliesFromTheTranscriptFixtureMatchTheContract(t *testing.T) {
	project := "acme-api"
	got := Batch{Tool: "antigravity", Session: agyConversation, Project: &project,
		Replies: AntigravityReplies(agyConversation, lines(t, filepath.Join(contract, "antigravity.transcript.jsonl")))}
	raw, err := os.ReadFile(filepath.Join(contract, "antigravity.expected.json"))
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

func agyTestLine(step, output int) string {
	return fmt.Sprintf(`{"step_index":%d,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T17:23:19Z","model":"gemini-4-hydrogen-high","input_tokens":100,"output_tokens":%d,"cache_read_tokens":40,"content":"SECRET"}`, step, output) + "\n"
}

// Usage counts from the moment the machine knew it was on: the transcript's earlier steps are not sent.
func TestSendReadsAntigravityTranscriptsFromWhereUsageWasKnownOn(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "brain", agyConversation, ".system_generated", "logs", "transcript.jsonl")
	write(t, transcript, agyTestLine(1, 10))
	project := "acme-api"
	Track(home, []byte(fmt.Sprintf(`{"conversationId":%q,"transcriptPath":%q,"hookEventName":"PreInvocation"}`, agyConversation, transcript)), "antigravity", agyConversation, &project)
	file, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.WriteString(agyTestLine(3, 20))
	_ = file.Close()
	s := newServer(t)
	if got := Send(context.Background(), http.DefaultClient, home, creds(s), time.Now()); got != Done {
		t.Fatalf("outcome %v", got)
	}
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{agyConversation + ":3"}) {
		t.Errorf("sent %v", ids)
	}
	if b := s.got[0]; b.Tool != "antigravity" || b.Replies[0].Input != 100 || b.Replies[0].CacheRead != 40 || b.Replies[0].Output != 20 {
		t.Errorf("batch %+v", b)
	}
}
