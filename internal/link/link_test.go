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

	state, _ := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: server.URL, Token: "mima_t"}, 2)
	if state != Linked {
		t.Errorf("state %v, want Linked", state)
	}
	if auth != "Bearer mima_t" {
		t.Errorf("auth %q", auth)
	}
	if events, ok := got["events"].([]any); !ok || len(events) != 0 || got["folders"] != float64(2) || len(got) != 2 {
		t.Errorf("body %v, want {events: [], folders: 2}", got)
	}
}

func TestCheckReadsTheAnswer(t *testing.T) {
	for status, want := range map[int]State{401: Unlinked, 500: Unreachable, 202: Linked} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		got, _ := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: server.URL, Token: "mima_t"}, 0)
		server.Close()
		if got != want {
			t.Errorf("HTTP %d: %v, want %v", status, got, want)
		}
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if got, _ := Check(context.Background(), &http.Client{Timeout: time.Second}, credentials.Credentials{API: closed.URL, Token: "mima_t"}, 0); got != Unreachable {
		t.Errorf("no server: %v, want Unreachable", got)
	}
}

func TestCheckReadsTheTeamsScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":true,"chat":false,"folders":"declared"}}`))
	}))
	defer server.Close()
	_, scope := Check(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "mima_t"}, 0)
	if scope == nil || scope.Folders != "declared" || !scope.Usage {
		t.Errorf("scope = %+v", scope)
	}
}
