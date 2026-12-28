package flush

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/Zansuken/mimamori-agent/internal/update"
	"github.com/Zansuken/mimamori-agent/internal/usage"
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
	chat.Track(home, []byte(fmt.Sprintf(`{"transcript_path":%q}`, transcript)), "claude-code", "s")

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

// usageAPI plays POST /api/events with the team's Usage on or off, and POST /api/usage, which refuses while it is off.
func usageAPI(t *testing.T, on bool) (*httptest.Server, *[]string) {
	var sent []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/api/usage" {
			if !on {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"usage-off"}`))
				return
			}
			var body usage.Batch
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, reply := range body.Replies {
				sent = append(sent, reply.ID)
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"accepted":1,"ignored":0,"chat":false,"scope":{"activity":true,"usage":%v,"chat":false}}`, on)
	}))
	t.Cleanup(server.Close)
	return server, &sent
}

const usageLine = `{"type":"assistant","timestamp":"2026-12-07T12:00:00.000Z","message":{"id":"msg_1","model":"claude-opus-4-5","usage":{"input_tokens":1,"output_tokens":2}}}` + "\n"

func TestFlushSendsUsageOnlyWhileTheTeamAllowsIt(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	usage.Track(home, []byte(fmt.Sprintf(`{"transcript_path":%q}`, transcript)), "claude-code", "s", nil)
	_ = os.WriteFile(transcript, []byte(usageLine), 0o600)
	flush := func(server *httptest.Server, id string) {
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		queue(t, home, t0, id)
		if err := Run(context.Background(), Options{Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}}); err != nil {
			t.Fatal(err)
		}
	}

	// The server never said Usage is on: nothing is read or sent, even with a note on disk.
	never, neverSent := usageAPI(t, true)
	_ = state.Save(home, state.State{})
	_ = credentials.Save(home, credentials.Credentials{API: never.URL, Token: "mima_test", MachineID: "m1"})
	sendUsage(context.Background(), Options{Home: home, Client: never.Client(), Clock: &fakeClock{now: t0}})
	if len(*neverSent) != 0 {
		t.Errorf("sent before the server said Usage is on: %v", *neverSent)
	}

	on, sent := usageAPI(t, true)
	flush(on, "evt_1")
	if !reflect.DeepEqual(*sent, []string{"msg_1"}) {
		t.Errorf("usage sent: %v", *sent)
	}

	// The owner turns Usage off: the events' reply closes the gate and the notes go, before any usage is read.
	off, offSent := usageAPI(t, false)
	flush(off, "evt_2")
	if state.Load(home).UsageAllowed() {
		t.Error("usage still allowed")
	}
	if _, err := os.Stat(usage.Dir(home)); !os.IsNotExist(err) {
		t.Error("the usage notes were kept")
	}
	if len(*offSent) != 0 {
		t.Errorf("sent while off: %v", *offSent)
	}
}

func TestFlushClosesTheGateWhenTheServerRefusesUsage(t *testing.T) {
	home := t.TempDir()
	server, _ := usageAPI(t, false)
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	// The cache still says on: the server changed its mind since the last events.
	_ = state.Save(home, state.State{Scope: &state.Scope{Activity: true, Usage: true}})
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	usage.Track(home, []byte(fmt.Sprintf(`{"transcript_path":%q}`, transcript)), "claude-code", "s", nil)
	_ = os.WriteFile(transcript, []byte(usageLine), 0o600)
	sendUsage(context.Background(), Options{Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}})
	if state.Load(home).UsageAllowed() {
		t.Error("usage still allowed after usage-off")
	}
	if _, err := os.Stat(usage.Dir(home)); !os.IsNotExist(err) {
		t.Error("the usage notes were kept")
	}
}

// MIM-38: with nothing queued, flush asks the server for the team's choices once RefreshAfter has passed since its last
// answer, and reports how many folders the machine declared (a count, never a path).
func TestFlushRefreshesTheScopeOfAMachineThatQueuesNothing(t *testing.T) {
	var bodies []map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":false,"chat":false,"folders":"all"}}`))
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	recent := &state.Send{At: t0.Add(-time.Minute), Result: "accepted"}
	_ = state.Save(home, state.State{LastSend: recent, Scope: &state.Scope{Activity: true, Folders: "declared"}})
	clock := &fakeClock{now: t0}
	if err := Run(context.Background(), Options{Home: home, Client: server.Client(), Clock: clock}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 0 {
		t.Fatalf("asked again a minute after the last answer: %v", bodies)
	}
	clock.now = t0.Add(RefreshAfter)
	if err := Run(context.Background(), Options{Home: home, Client: server.Client(), Clock: clock}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || string(bodies[0]["events"]) != "[]" || string(bodies[0]["folders"]) != "0" {
		t.Fatalf("bodies = %v", bodies)
	}
	if st := state.Load(home); st.DeclaredOnly() || !st.LastSend.At.Equal(clock.now) {
		t.Errorf("state = %+v, scope %+v", st, st.Scope)
	}
}

// MIM-51: flush updates mima once a day, and at once when the server's minimum is above the running version.
func TestFlushUpdatesMimaDailyAndAtOnceBelowTheServersMinimum(t *testing.T) {
	home := t.TempDir()
	calls := 0
	opts := func(body string, now time.Time) Options {
		server := scopeAPI(t, body)
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		return Options{
			Home: home, Client: server.Client(), Clock: &fakeClock{now: now}, Current: "0.1.6",
			Update: func(context.Context) (update.Result, error) {
				calls++
				return update.Result{From: "0.1.6", To: "0.1.6"}, nil
			},
		}
	}
	step := func(body string, now time.Time, id string) {
		t.Helper()
		queue(t, home, now, id)
		if err := Run(context.Background(), opts(body, now)); err != nil {
			t.Fatal(err)
		}
	}

	step(`{"accepted":1}`, t0, "evt_1")
	if calls != 1 {
		t.Fatalf("first flush: %d update checks, want 1", calls)
	}
	step(`{"accepted":1}`, t0.Add(time.Hour), "evt_2")
	if calls != 1 {
		t.Fatalf("an hour later: %d update checks, want still 1", calls)
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.7"}}`, t0.Add(2*time.Hour), "evt_3")
	if calls != 2 {
		t.Fatalf("below the minimum: %d update checks, want 2", calls)
	}
	if st := state.Load(home); st.MinVersion != "0.1.7" || st.Update == nil || !st.Update.CheckedAt.Equal(t0.Add(2*time.Hour)) {
		t.Errorf("state = %+v", st)
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6"}}`, t0.Add(25*time.Hour), "evt_4")
	if calls != 2 {
		t.Fatalf("a day after the last check was not reached yet: %d", calls)
	}
	step(`{"accepted":1}`, t0.Add(26*time.Hour+time.Minute), "evt_5")
	if calls != 3 {
		t.Fatalf("a day later: %d update checks, want 3", calls)
	}
}

// MIM-219: another process holds the update lock: flush notes no check and no failure, and looks again at its next send.
func TestFlushLeavesNoTraceWhenAnotherUpdateHoldsTheLock(t *testing.T) {
	home := t.TempDir()
	calls := 0
	server := scopeAPI(t, `{"accepted":1}`)
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	opts := Options{
		Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}, Current: "0.1.6",
		Update: func(context.Context) (update.Result, error) {
			calls++
			if calls == 1 {
				return update.Result{From: "0.1.6"}, update.ErrBusy
			}
			return update.Result{From: "0.1.6", To: "0.1.6"}, nil
		},
	}
	queue(t, home, t0, "evt_1")
	if err := Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if st := state.Load(home); st.Update != nil {
		t.Fatalf("a busy update left a note: %+v", st.Update)
	}
	queue(t, home, t0, "evt_2")
	if err := Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("it did not look again at the next send: %d", calls)
	}
}

// MIM-68: the server announces the latest release; flush updates at once below it, and then no more than every
// update.RetryForced while still behind (GitHub may lag the announcement).
func TestFlushUpdatesMimaAtOnceBelowTheLatestRelease(t *testing.T) {
	home := t.TempDir()
	calls := 0
	step := func(body string, now time.Time, id string) {
		t.Helper()
		server := scopeAPI(t, body)
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		queue(t, home, now, id)
		err := Run(context.Background(), Options{
			Home: home, Client: server.Client(), Clock: &fakeClock{now: now}, Current: "0.1.8",
			Update: func(context.Context) (update.Result, error) {
				calls++
				return update.Result{From: "0.1.8", To: "0.1.8"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6","latestVersion":"0.1.8"}}`, t0, "evt_1")
	if calls != 1 {
		t.Fatalf("first flush: %d checks, want 1", calls)
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6","latestVersion":"0.1.12"}}`, t0.Add(time.Hour), "evt_2")
	if calls != 2 {
		t.Fatalf("a release came out: %d checks, want 2", calls)
	}
	if st := state.Load(home); st.LatestVersion != "0.1.12" {
		t.Errorf("latest = %q", st.LatestVersion)
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6","latestVersion":"0.1.12"}}`, t0.Add(time.Hour+time.Minute), "evt_3")
	if calls != 2 {
		t.Fatalf("still behind a minute later: %d checks, want 2", calls)
	}
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6","latestVersion":"0.1.12"}}`, t0.Add(time.Hour+update.RetryForced), "evt_4")
	if calls != 3 {
		t.Fatalf("still behind after the retry delay: %d checks, want 3", calls)
	}
	// The server could not reach GitHub: it says no latest, and flush falls back to its daily check.
	step(`{"accepted":1,"agent":{"minVersion":"0.1.6"}}`, t0.Add(2*time.Hour), "evt_5")
	if calls != 3 {
		t.Fatalf("no latest announced: %d checks, want 3", calls)
	}
	if st := state.Load(home); st.LatestVersion != "" {
		t.Errorf("latest kept after the server stopped saying it: %q", st.LatestVersion)
	}
}

// MIM-68: below the server's minimum, a check that finds no newer release yet (the server raised its minimum before the
// release was published) counts as failed, so it waits update.RetryForced instead of running on every flush.
func TestFlushWaitsWhenTheMinimumIsNotPublishedYet(t *testing.T) {
	home := t.TempDir()
	calls := 0
	step := func(now time.Time, id string) {
		t.Helper()
		server := scopeAPI(t, `{"accepted":1,"agent":{"minVersion":"0.1.15","latestVersion":"0.1.14"}}`)
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		queue(t, home, now, id)
		err := Run(context.Background(), Options{
			Home: home, Client: server.Client(), Clock: &fakeClock{now: now}, Current: "0.1.14",
			Update: func(context.Context) (update.Result, error) {
				calls++
				return update.Result{From: "0.1.14", To: "0.1.14"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	step(t0, "evt_1")
	if st := state.Load(home); st.Update == nil || st.Update.Error != "0.1.15 is not published yet" {
		t.Fatalf("update = %+v", st.Update)
	}
	step(t0.Add(time.Minute), "evt_2")
	if calls != 1 {
		t.Fatalf("a minute later: %d checks, want 1", calls)
	}
	step(t0.Add(update.RetryForced), "evt_3")
	if calls != 2 {
		t.Fatalf("after the retry delay: %d checks, want 2", calls)
	}
}

func TestFlushInAClaudeCloudSessionChecksForAnUpdateHourly(t *testing.T) {
	home := t.TempDir()
	calls := 0
	step := func(now time.Time, id string) {
		t.Helper()
		server := scopeAPI(t, `{"accepted":1}`)
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
		queue(t, home, now, id)
		err := Run(context.Background(), Options{
			Home: home, Client: server.Client(), Clock: &fakeClock{now: now}, Current: "0.1.6",
			UpdateEvery: update.CloudCheckEvery,
			Update: func(context.Context) (update.Result, error) {
				calls++
				return update.Result{From: "0.1.6", To: "0.1.6"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	step(t0, "evt_1")
	step(t0.Add(30*time.Minute), "evt_2")
	if calls != 1 {
		t.Fatalf("half an hour later: %d checks, want 1", calls)
	}
	step(t0.Add(time.Hour), "evt_3")
	if calls != 2 {
		t.Fatalf("an hour later: %d checks, want 2", calls)
	}
}

func TestFlushNotesAFailedUpdate(t *testing.T) {
	home := t.TempDir()
	server := scopeAPI(t, `{"accepted":1}`)
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	queue(t, home, t0, "evt_1")
	err := Run(context.Background(), Options{
		Home: home, Client: server.Client(), Clock: &fakeClock{now: t0}, Current: "0.1.6",
		Update: func(context.Context) (update.Result, error) {
			return update.Result{From: "0.1.6"}, errors.New("checksums.txt is not signed by Mimamori")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if st := state.Load(home); st.Update == nil || st.Update.Error == "" || st.Update.Updated {
		t.Errorf("update = %+v", st.Update)
	}
}

// MIM-52: flush brings the installed plugins up to date once per mima version, and retries a failure an hour later.
func TestFlushRefreshesThePluginsOncePerVersion(t *testing.T) {
	home := t.TempDir()
	server := scopeAPI(t, `{"accepted":1}`)
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_test", MachineID: "m1"})
	calls := 0
	var fail error
	step := func(version string, now time.Time, id string) {
		t.Helper()
		queue(t, home, now, id)
		err := Run(context.Background(), Options{
			Home: home, Client: server.Client(), Clock: &fakeClock{now: now}, Current: version,
			Refresh: func(context.Context) ([]string, error) {
				calls++
				// The spool lock is released: a slow refresh never holds back the next sender.
				if spool.Held(spool.Dir(home), now) {
					t.Error("refresh ran under the spool lock")
				}
				return []string{"Claude Code"}, fail
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	step("0.1.7", t0, "evt_1")
	step("0.1.7", t0.Add(time.Minute), "evt_2")
	if calls != 1 {
		t.Fatalf("same version twice: %d refreshes, want 1", calls)
	}
	if p := state.Load(home).Plugins; p == nil || p.Version != "0.1.7" || p.Error != "" || len(p.Refreshed) != 1 {
		t.Errorf("plugins = %+v", p)
	}
	fail = errors.New("claude plugin update failed")
	step("0.1.8", t0.Add(2*time.Minute), "evt_3")
	step("0.1.8", t0.Add(3*time.Minute), "evt_4")
	if calls != 2 {
		t.Fatalf("after a failure: %d refreshes, want 2", calls)
	}
	fail = nil
	step("0.1.8", t0.Add(2*time.Minute+RefreshRetry), "evt_5")
	if calls != 3 || state.Load(home).Plugins.Error != "" {
		t.Fatalf("an hour after the failure: %d refreshes, plugins %+v", calls, state.Load(home).Plugins)
	}
}
