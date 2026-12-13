package send

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	result := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "tok"}, events)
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
		got := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil)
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
	if got := Batch(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil); got != Retry {
		t.Errorf("got %v, want Retry", got)
	}
}

func TestBatchReplyReadsTheTeamsScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":true,"chat":false}}`))
	}))
	defer server.Close()
	_, reply := BatchReply(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "t"}, nil)
	if reply.Scope == nil || !reply.Scope.Activity || !reply.Scope.Usage || reply.Scope.Chat {
		t.Errorf("scope = %+v", reply.Scope)
	}

	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false}`))
	}))
	defer old.Close()
	if _, reply := BatchReply(context.Background(), old.Client(), credentials.Credentials{API: old.URL, Token: "t"}, nil); reply.Scope != nil {
		t.Errorf("an answer without scope said %+v", reply.Scope)
	}
}
