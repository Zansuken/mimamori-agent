package flush

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/send"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// fakeClock advances only when flush sleeps, and records each wait.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

// api plays POST /api/events: statuses lists the answer to each request in turn, then 202 for every other one.
type api struct {
	mu       sync.Mutex
	statuses []int
	batches  [][]event.Event
	server   *httptest.Server
}

func newAPI(t *testing.T, statuses ...int) *api {
	a := &api{statuses: statuses}
	a.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		status := http.StatusAccepted
		if len(a.statuses) > 0 {
			status, a.statuses = a.statuses[0], a.statuses[1:]
		}
		if status == 0 {
			panic(http.ErrAbortHandler) // the network drops the request
		}
		var body struct{ Events []event.Event }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if status == http.StatusAccepted {
			a.batches = append(a.batches, body.Events)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(a.server.Close)
	return a
}

func (a *api) ids() []string {
	var ids []string
	for _, batch := range a.batches {
		for _, ev := range batch {
			ids = append(ids, ev.ID)
		}
	}
	return ids
}

func linkedHome(t *testing.T, a *api) string {
	home := t.TempDir()
	err := credentials.Save(home, credentials.Credentials{API: a.server.URL, Token: "mima_test", MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func queue(t *testing.T, home string, at time.Time, ids ...string) {
	t.Helper()
	for _, id := range ids {
		ev := event.Event{V: 1, ID: id, At: at.Format(time.RFC3339Nano), Tool: "claude-code", Session: "s", Kind: "stop"}
		line, _ := json.Marshal(ev)
		if err := spool.Append(spool.Dir(home), line); err != nil {
			t.Fatal(err)
		}
	}
}

func idRange(from, to int) []string {
	var ids []string
	for i := from; i < to; i++ {
		ids = append(ids, fmt.Sprintf("evt_%03d", i))
	}
	return ids
}

func run(t *testing.T, home string, a *api, clock *fakeClock) {
	t.Helper()
	err := Run(context.Background(), Options{Home: home, Client: a.server.Client(), Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFlushSendsInOrderInBatchesOfAHundred(t *testing.T) {
	a := newAPI(t)
	home := linkedHome(t, a)
	queue(t, home, t0, idRange(0, 250)...)
	clock := &fakeClock{now: t0}
	run(t, home, a, clock)

	if len(a.batches) != 3 || len(a.batches[0]) != 100 || len(a.batches[2]) != 50 {
		t.Fatalf("batch sizes: %d batches", len(a.batches))
	}
	if !reflect.DeepEqual(a.ids(), idRange(0, 250)) {
		t.Error("events not sent once each, in order")
	}
	if n := spool.Count(spool.Dir(home)); n != 0 {
		t.Errorf("%d events still waiting", n)
	}
	if spool.Held(spool.Dir(home), clock.now) {
		t.Error("lock still held after the spool emptied")
	}
	last := state.Load(home).LastSend
	if last == nil || last.Result != "accepted" || last.Events != 50 || !last.At.Equal(t0) {
		t.Errorf("state.json lastSend = %+v", last)
	}
}

func TestFlushDropsEventsOlderThanTenMinutes(t *testing.T) {
	a := newAPI(t)
	home := linkedHome(t, a)
	queue(t, home, t0.Add(-11*time.Minute), "evt_old")
	queue(t, home, t0.Add(-9*time.Minute), "evt_recent")
	run(t, home, a, &fakeClock{now: t0})
	if !reflect.DeepEqual(a.ids(), []string{"evt_recent"}) {
		t.Errorf("sent %v", a.ids())
	}
}

// The API is down, then back: every event is sent once, and the waits double up to 30 seconds.
func TestFlushWaitsForTheServerToComeBack(t *testing.T) {
	a := newAPI(t, 503, 0, 503, 503, 503, 503, 503)
	home := linkedHome(t, a)
	queue(t, home, t0, "evt_1", "evt_2")
	clock := &fakeClock{now: t0}
	run(t, home, a, clock)

	want := []time.Duration{1, 2, 4, 8, 16, 30, 30}
	for i := range want {
		want[i] *= time.Second
	}
	if !reflect.DeepEqual(clock.sleeps, want) {
		t.Errorf("waits = %v, want %v", clock.sleeps, want)
	}
	if !reflect.DeepEqual(a.ids(), []string{"evt_1", "evt_2"}) {
		t.Errorf("sent %v", a.ids())
	}
}

// Events queued during a cut are sent when it ends, except those that turned ten minutes old meanwhile.
func TestFlushDropsWhatAgedDuringACut(t *testing.T) {
	a := newAPI(t, 0, 0, 0, 0, 0, 0, 0) // 1+2+4+8+16+30+30 = 91 seconds without network
	home := linkedHome(t, a)
	queue(t, home, t0.Add(-9*time.Minute), "evt_aged")
	queue(t, home, t0, "evt_fresh")
	run(t, home, a, &fakeClock{now: t0})
	if !reflect.DeepEqual(a.ids(), []string{"evt_fresh"}) {
		t.Errorf("sent %v", a.ids())
	}
}

func TestFlushDropsABatchTheServerRefuses(t *testing.T) {
	a := newAPI(t, http.StatusBadRequest)
	home := linkedHome(t, a)
	queue(t, home, t0, idRange(0, 150)...)
	run(t, home, a, &fakeClock{now: t0})
	if !reflect.DeepEqual(a.ids(), idRange(100, 150)) {
		t.Errorf("sent %d events, want the second batch only", len(a.ids()))
	}
	if n := spool.Count(spool.Dir(home)); n != 0 {
		t.Errorf("%d events still waiting", n)
	}
}

func TestFlushStopsOnceTheMachineIsUnlinked(t *testing.T) {
	a := newAPI(t, http.StatusUnauthorized)
	home := linkedHome(t, a)
	queue(t, home, t0, idRange(0, 150)...)
	run(t, home, a, &fakeClock{now: t0})
	if len(a.batches) != 0 {
		t.Errorf("sent %d batches after a 401", len(a.batches))
	}
	if n := spool.Count(spool.Dir(home)); n != 0 {
		t.Errorf("%d events kept for an unlinked machine", n)
	}
	st := state.Load(home)
	if !st.Unlinked(credentials.Credentials{MachineID: "m1"}) || st.LastSend.Result != send.Unlinked.Code() {
		t.Errorf("state = %+v", st)
	}

	// Queued anyway (by a hook that ran before the 401): dropped without asking the server again.
	queue(t, home, t0, "evt_late")
	run(t, home, a, &fakeClock{now: t0})
	if len(a.batches) != 0 || spool.Count(spool.Dir(home)) != 0 {
		t.Error("an unlinked machine's events were sent or kept")
	}
}

func TestFlushLeavesTheSpoolToARunningSender(t *testing.T) {
	a := newAPI(t)
	home := linkedHome(t, a)
	queue(t, home, t0, "evt_1")
	if _, ok, _ := spool.TryLock(spool.Dir(home), t0); !ok {
		t.Fatal("could not take the lock")
	}
	run(t, home, a, &fakeClock{now: t0.Add(10 * time.Second)})
	if len(a.batches) != 0 {
		t.Error("a second sender sent while the first held the lock")
	}
}

func TestFlushDropsTheSpoolOfAMachineNeverLinked(t *testing.T) {
	a := newAPI(t)
	home := t.TempDir()
	queue(t, home, t0, "evt_1")
	run(t, home, a, &fakeClock{now: t0})
	if len(a.batches) != 0 || spool.Count(spool.Dir(home)) != 0 {
		t.Error("events of an unlinked machine were sent or kept")
	}
}

// chatAPI plays /api/events answering `chat` as told, and /api/chat, recording the chat's message ids.
func chatAPI(t *testing.T, shared bool) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/api/chat" {
			var body struct{ Messages []struct{ ID string } }
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, m := range body.Messages {
				sent = append(sent, m.ID)
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"accepted":1,"ignored":0,"chat":%v}`, shared)
	}))
	t.Cleanup(server.Close)
	return server, &sent
}

func TestFlushFollowsTheServersChatSwitchAndSendsTheChatAfterTheEvents(t *testing.T) {
	server, sent := chatAPI(t, true)
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	_ = os.WriteFile(transcript, []byte(`{"type":"user","uuid":"u1","timestamp":"t","message":{"content":"hi"}}`+"\n"), 0o600)
	chat.Track(home, []byte(`{"transcript_path":"`+transcript+`"}`), "claude-code", "s")

	queue(t, home, t0, "evt_1")
	opts := Options{Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}}
	if err := Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !state.Load(home).Chat {
		t.Error("the server's chat: true was not kept")
	}
	if !reflect.DeepEqual(*sent, []string{"u1"}) {
		t.Errorf("chat sent: %v", *sent)
	}

	off, _ := chatAPI(t, false)
	_ = credentials.Save(home, credentials.Credentials{API: off.URL, Token: "mima_test", MachineID: "m1"})
	queue(t, home, t0, "evt_2")
	if err := Run(context.Background(), Options{Home: home, Client: off.Client(), Clock: &fakeClock{now: t0}}); err != nil {
		t.Fatal(err)
	}
	if state.Load(home).Chat {
		t.Error("chat still on")
	}
	if _, err := os.Stat(chat.Dir(home)); !os.IsNotExist(err) {
		t.Error("the notes were kept")
	}
}

func scopeAPI(t *testing.T, body string) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestFlushCachesTheTeamsScope(t *testing.T) {
	home := t.TempDir()
	run := func(body, id string) {
		server := scopeAPI(t, body)
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		queue(t, home, t0, id)
		if err := Run(context.Background(), Options{Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}}); err != nil {
			t.Fatal(err)
		}
	}

	run(`{"accepted":1,"ignored":0,"chat":false,"scope":{"activity":true,"usage":true,"chat":false}}`, "evt_1")
	if !state.Load(home).UsageAllowed() {
		t.Error("the team's usage: true was not kept")
	}
	run(`{"accepted":1,"ignored":0,"chat":false,"scope":{"activity":true,"usage":false,"chat":true}}`, "evt_2")
	st := state.Load(home)
	if st.UsageAllowed() || st.Scope == nil || !st.Scope.Chat {
		t.Errorf("scope after the owner's change: %+v", st.Scope)
	}
	// An older server says nothing of the scope: what was last heard stays.
	run(`{"accepted":1,"ignored":0,"chat":false}`, "evt_3")
	if st := state.Load(home); st.Scope == nil || st.UsageAllowed() || !st.Scope.Chat {
		t.Errorf("scope after a reply without one: %+v", st.Scope)
	}
}
