package usage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The contract (ironclad rule 5): what mima builds from Codex's PostModelRequest fixture is the batch packages/protocol
// accepts, and none of the payload's other fields.
func TestCodexReplyFromTheRequestFixtureMatchesTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "codex.request.input.json"))
	if err != nil {
		t.Fatal(err)
	}
	reply, ok := CodexReply(raw, stopAt)
	if !ok {
		t.Fatal("no reply")
	}
	project := "acme-api"
	got := Batch{Tool: "codex", Session: "019b1d2e-7c4a-7f10-9a1b-3c5d7e9f0a12", Project: &project, Replies: []Reply{reply}}
	wantRaw, err := os.ReadFile(filepath.Join(contract, "codex.expected.json"))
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

// No counts, another hook, or no ids: nothing, never a row of zeros. Without a response id, the request and attempt.
func TestCodexReplyNeedsARequestsCounts(t *testing.T) {
	const counts = `"token_usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":2,"reasoning_output_tokens":0,"total_tokens":12}`
	none := map[string]string{
		"null usage":   `{"hook_event_name":"PostModelRequest","model":"m","request_id":"r","attempt_number":1,"response_id":"x","token_usage":null}`,
		"another hook": `{"hook_event_name":"PreModelRequest","model":"m","request_id":"r","attempt_number":1,"response_id":"x",` + counts + `}`,
		"no model":     `{"hook_event_name":"PostModelRequest","request_id":"r","attempt_number":1,"response_id":"x",` + counts + `}`,
		"no ids":       `{"hook_event_name":"PostModelRequest","model":"m","response_id":null,` + counts + `}`,
		"zeros":        `{"hook_event_name":"PostModelRequest","model":"m","request_id":"r","attempt_number":1,"response_id":"x","token_usage":{"input_tokens":0,"cached_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0,"total_tokens":0}}`,
	}
	for name, raw := range none {
		if _, ok := CodexReply([]byte(raw), stopAt); ok {
			t.Errorf("%s: got a reply", name)
		}
	}
	r, ok := CodexReply([]byte(`{"hook_event_name":"PostModelRequest","model":"m","request_id":"req","attempt_number":2,"response_id":null,`+counts+`}`), stopAt)
	if !ok || r.ID != "req:2" || r.Input != 6 || r.CacheRead != 4 {
		t.Errorf("reply %+v ok=%v", r, ok)
	}
}

// MIM-66: a request a Codex subagent made says so, for the share on Stats.
func TestCodexReplyMarksASubagentsRequest(t *testing.T) {
	raw := []byte(`{"hook_event_name":"PostModelRequest","model":"gpt-5.3-codex","request_id":"r1","attempt_number":1,"agent_id":"a1","agent_type":"worker","token_usage":{"input_tokens":10,"cached_input_tokens":0,"output_tokens":5}}`)
	reply, ok := CodexReply(raw, time.Now())
	if !ok || !reply.Subagent {
		t.Fatalf("want a subagent reply, got %+v ok=%v", reply, ok)
	}
}
