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

func TestEventPostsABatchWithTheMachineToken(t *testing.T) {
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

	ev := event.Event{V: 1, ID: "evt_1", At: "2026-12-06T00:00:00Z", Tool: "claude-code", Session: "s", Kind: "stop"}
	err := Event(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "tok"}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok" {
		t.Errorf("Authorization = %q", auth)
	}
	if len(got.Events) != 1 || got.Events[0].ID != "evt_1" || got.Events[0].Kind != "stop" {
		t.Errorf("server got %+v", got)
	}
}

func TestEventReportsARefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	err := Event(context.Background(), server.Client(), credentials.Credentials{API: server.URL, Token: "bad"}, event.Event{})
	if err == nil {
		t.Fatal("want an error on 401")
	}
}
