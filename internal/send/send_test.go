package send

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
)

func TestBatchPostsTheEventsWithTheMachineToken(t *testing.T) {
	var got struct{ Events []event.Event }
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/events" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	events := []event.Event{
		{V: 1, ID: "evt_1", At: "2026-12-06T00:00:00Z", Tool: "claude-code", Session: "s", Kind: "prompt-submit"},
		{V: 1, ID: "evt_2", At: "2026-12-06T00:00:01Z", Tool: "claude-code", Session: "s", Kind: "stop"},
	}
	result := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "tok"}, events, 0)
	if result != Accepted {
		t.Fatalf("result = %v", result)
	}
	if auth != "Bearer tok" {
		t.Errorf("Authorization = %q", auth)
	}
	if len(got.Events) != 2 || got.Events[0].ID != "evt_1" || got.Events[1].Kind != "stop" {
		t.Errorf("server got %+v", got)
	}
}

func TestBatchReadsTheServersAnswer(t *testing.T) {
	cases := map[int]Result{
		http.StatusAccepted:              Accepted,
		http.StatusBadRequest:            Invalid,
		http.StatusRequestEntityTooLarge: Invalid,
		http.StatusUnauthorized:          Unlinked,
		http.StatusTooManyRequests:       Retry,
		http.StatusInternalServerError:   Retry,
		http.StatusServiceUnavailable:    Retry,
	}
	for status, want := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		got := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil, 0)
		server.Close()
		if got != want {
			t.Errorf("HTTP %d: got %v, want %v", status, got, want)
		}
	}
}

func TestBatchRetriesWhenTheNetworkFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer server.Close()
	if got := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil, 0); got != Retry {
		t.Errorf("got %v, want Retry", got)
	}
}

func TestBatchReplyReadsTheTeamsScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":true,"chat":false}}`))
	}))
	defer server.Close()
	_, reply := BatchReply(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil, 0)
	if reply.Scope == nil || !reply.Scope.Activity || !reply.Scope.Usage || reply.Scope.Chat {
		t.Errorf("scope = %+v", reply.Scope)
	}

	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false}`))
	}))
	defer old.Close()
	if _, reply := BatchReply(context.Background(), old.Client(), credentials.Credentials{API: old.URL, Token: "t"}, nil, 0); reply.Scope != nil {
		t.Errorf("an answer without scope said %+v", reply.Scope)
	}
}

// MIM-38: the batch carries the count of declared folders, and nothing else about them: no path leaves the machine.
func TestBatchCarriesTheFolderCountOnly(t *testing.T) {
	var body map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil, 3)
	if len(body) != 2 || string(body["folders"]) != "3" || string(body["events"]) != "[]" {
		t.Errorf("body = %v", body)
	}
}

// Ironclad rule 5: the body flush posts matches the contract fixture packages/protocol checks (MIM-38 added folders).
func TestBatchMatchesTheContract(t *testing.T) {
	var got []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	project := "acme-api"
	events := []event.Event{{V: 1, ID: "evt_1", At: "2026-12-14T12:00:00Z", Tool: "claude-code", Session: "sess-1", Project: &project, Kind: "stop"}}
	Version = "0.1.6"
	t.Cleanup(func() { Version = "" })
	Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, events, 2)
	want, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "batch", "flush.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal(want, &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("posted %s\nwant %s", got, want)
	}
}

// MIM-51: the server's reply says the oldest mima it wants; flush reads it.
func TestBatchReplyReadsTheMinimumVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"agent":{"minVersion":"0.1.7"}}`))
	}))
	defer server.Close()
	_, reply := BatchReply(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil, 0)
	if reply.Agent == nil || reply.Agent.MinVersion != "0.1.7" {
		t.Errorf("reply = %+v", reply)
	}
}
