package link

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

func TestCheckSendsAnEmptyBatch(t *testing.T) {
	var got map[string]any
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/events" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	state := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: server.URL, Token: "mima_t"})
	if state != Linked {
		t.Errorf("state %v, want Linked", state)
	}
	if auth != "Bearer mima_t" {
		t.Errorf("auth %q", auth)
	}
	if events, ok := got["events"].([]any); !ok || len(events) != 0 || len(got) != 1 {
		t.Errorf("body %v, want {events: []}", got)
	}
}

func TestCheckReadsTheAnswer(t *testing.T) {
	for status, want := range map[int]State{401: Unlinked, 500: Unreachable, 202: Linked} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		got := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: server.URL, Token: "mima_t"})
		server.Close()
		if got != want {
			t.Errorf("HTTP %d: %v, want %v", status, got, want)
		}
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if got := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: closed.URL, Token: "mima_t"}); got != Unreachable {
		t.Errorf("no server: %v, want Unreachable", got)
	}
}
