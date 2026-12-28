package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/gitfolders"
	"github.com/Zansuken/mimamori-agent/internal/update"
	"github.com/coder/websocket"
)

// fakeConn is one connection: what the daemon wrote, and what the test makes it read.
type fakeConn struct {
	mu      sync.Mutex
	written []string
	reads   chan readResult
	closed  chan struct{}
	once    sync.Once
}

func newFakeConn() *fakeConn {
	return &fakeConn{reads: make(chan readResult, 16), closed: make(chan struct{})}
}

func (c *fakeConn) Read(ctx context.Context) (string, error) {
	select {
	case r := <-c.reads:
		return r.text, r.err
	case <-c.closed:
		return "", errors.New("closed")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *fakeConn) Write(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.written = append(c.written, text)
	if text == ping {
		// An answering server, unless the test says otherwise.
		select {
		case c.reads <- readResult{text: pong}:
		default:
		}
	}
	return nil
}

func (c *fakeConn) Close(int, string) error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *fakeConn) wrote() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.written...)
}

// silentConn never answers its pings.
type silentConn struct{ *fakeConn }

func (c silentConn) Write(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.written = append(c.written, text)
	return nil
}

type dial struct {
	url, token string
}

// harness runs the daemon with a fake dialer and clock.
type harness struct {
	t      *testing.T
	home   string
	mu     sync.Mutex
	dials  []dial
	sleeps []time.Duration
	next   func(n int) (Conn, int, error)
	now    func() time.Time
	cancel context.CancelFunc
	// stopAfter cancels the run after that many sleeps.
	stopAfter int
	// scan stands for the Git folders scan; nil scans the test's empty home.
	scan func() gitfolders.Report
	// claude and replaced stand for the options of the same name.
	claude   func() (string, error)
	agents   func(ctx context.Context) []drive.MachineAgent
	replaced func() bool
	// update stands for the option of the same name; version is the daemon's own, "0.1.6" when empty.
	update  func(ctx context.Context) (update.Result, error)
	after   func(d time.Duration, fn func())
	version string
	// log takes what the daemon says.
	log func(line string)
	// gh too; nil finds none, never the machine's own.
	gh func() (string, error)
	// pi and progressEvery too.
	pi            func() (string, error)
	progressEvery time.Duration
	// ping is how often the daemon pings; zero is 20 ms. pong is how long it waits for the answer; zero is waitLimit.
	ping, pong time.Duration
	// sleep stands for a wait that lasts; nil lasts no time.
	sleep func(ctx context.Context, d time.Duration) bool

	// waits are what the test's goroutines wait for now; over, that the test ended.
	waiting sync.Mutex
	waits   []func() bool
	over    bool
}

// waitLimit is for a loaded machine: only what never comes takes that long.
const waitLimit = time.Minute

func newHarness(t *testing.T, runner string) *harness {
	t.Helper()
	home := t.TempDir()
	if err := credentials.Save(home, credentials.Credentials{API: "https://mimamori.test", Token: "mima_machine", RunnerToken: runner}); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, home: home, now: time.Now, stopAfter: 1000}
	t.Cleanup(h.end)
	return h
}

// waitFor waits until ok, in the goroutine that plays the server. Failing a test that already ended would panic, and take
// the whole package with it: a goroutine left behind ends here, and end fails the test in its place.
func (h *harness) waitFor(ok func() bool) {
	h.t.Helper()
	h.waiting.Lock()
	defer h.waiting.Unlock()
	at := len(h.waits)
	h.waits = append(h.waits, ok)
	for deadline := time.Now().Add(waitLimit); !h.over && !ok(); {
		if time.Now().After(deadline) {
			h.t.Error("timed out")
			break
		}
		h.waiting.Unlock()
		time.Sleep(5 * time.Millisecond)
		h.waiting.Lock()
	}
	if h.over {
		runtime.Goexit()
	}
	h.waits[at] = nil
}

// end fails a test that ended before what one of its goroutines waited for.
func (h *harness) end() {
	h.waiting.Lock()
	defer h.waiting.Unlock()
	h.over = true
	for _, ok := range h.waits {
		if ok != nil && !ok() {
			h.t.Error("the test ended before what it waited for")
		}
	}
}

func (h *harness) run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*waitLimit)
	h.cancel = cancel
	defer cancel()
	claude := h.claude
	if claude == nil {
		// Never the machine's own claude.
		claude = func() (string, error) { return "", errors.New("no claude in the tests") }
	}
	agents := h.agents
	if agents == nil {
		// Nor any of its agents.
		agents = func(context.Context) []drive.MachineAgent { return nil }
	}
	gh := h.gh
	if gh == nil {
		gh = func() (string, error) { return "", errors.New("no gh in the tests") }
	}
	ping := h.ping
	if ping == 0 {
		ping = 20 * time.Millisecond
	}
	pong := h.pong
	if pong == 0 {
		pong = waitLimit
	}
	version := h.version
	if version == "" {
		version = "0.1.6"
	}
	return Run(ctx, Options{
		Home:    h.home,
		Version: version,
		Update:  h.update,
		After:   h.after,
		OS:      "linux",
		Pi:      h.pi,
		Gh:      gh,
		Log: func(format string, args ...any) {
			if h.log != nil {
				h.log(fmt.Sprintf(format, args...))
			}
		},

		ProgressEvery: h.progressEvery,
		Dial: func(_ context.Context, url, token string) (Conn, int, error) {
			h.mu.Lock()
			h.dials = append(h.dials, dial{url, token})
			n := len(h.dials)
			h.mu.Unlock()
			return h.next(n)
		},
		Sleep: func(ctx context.Context, d time.Duration) bool {
			h.mu.Lock()
			h.sleeps = append(h.sleeps, d)
			stop := len(h.sleeps) >= h.stopAfter
			h.mu.Unlock()
			if stop {
				cancel()
				return false
			}
			if h.sleep != nil {
				return h.sleep(ctx, d)
			}
			return ctx.Err() == nil
		},
		Now:         func() time.Time { return h.now() },
		Jitter:      func(d time.Duration) time.Duration { return d },
		PingEvery:   ping,
		PongWait:    pong,
		Scan:        h.scan,
		Claude:      claude,
		Antigravity: claude,
		Agents:      agents,
		Replaced:    h.replaced,
	})
}

func (h *harness) runner() string {
	creds, err := credentials.Load(h.home)
	if err != nil {
		h.t.Fatal(err)
	}
	return creds.RunnerToken
}

func TestRunExitsWithoutARunnerToken(t *testing.T) {
	h := newHarness(t, "")
	h.next = func(int) (Conn, int, error) { t.Fatal("dialed without a runner token"); return nil, 0, nil }
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}

func TestRunExitsOnAMachineNeverLinked(t *testing.T) {
	h := newHarness(t, "")
	h.home = t.TempDir()
	h.next = func(int) (Conn, int, error) { t.Fatal("dialed an unlinked machine"); return nil, 0, nil }
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
}

// The upgrade goes to the API's /api/runner, wss for https, with the runner token; the first message is the hello.
func TestRunSaysHelloThenPings(t *testing.T) {
	h := newHarness(t, "mimr_one")
	conn := newFakeConn()
	h.stopAfter = 1
	h.next = func(n int) (Conn, int, error) {
		if n == 1 {
			go func() {
				time.Sleep(100 * time.Millisecond)
				conn.reads <- readResult{err: errors.New("network gone")}
			}()
			return conn, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if h.dials[0] != (dial{"wss://mimamori.test/api/runner", "mimr_one"}) {
		t.Errorf("dial = %+v", h.dials[0])
	}
	wrote := conn.wrote()
	var hello Hello
	if len(wrote) == 0 || json.Unmarshal([]byte(wrote[0]), &hello) != nil || hello != NewHello("0.1.6", "linux") {
		t.Fatalf("first message %q", wrote)
	}
	pings := 0
	for _, w := range wrote[1:] {
		if w == ping {
			pings++
		}
	}
	if pings < 2 {
		t.Errorf("pings = %d, want a few: %q", pings, wrote)
	}
}

func TestWebSocketURL(t *testing.T) {
	for api, want := range map[string]string{
		"https://mimamori.dev":   "wss://mimamori.dev/api/runner",
		"https://mimamori.dev/":  "wss://mimamori.dev/api/runner",
		"http://localhost:5173":  "ws://localhost:5173/api/runner",
		"https://staging.x.dev/": "wss://staging.x.dev/api/runner",
	} {
		if got := channelURL(api); got != want {
			t.Errorf("%s: %s, want %s", api, got, want)
		}
	}
}

// With Mimamori unreachable the delays double from a second to five minutes, and stay there.
func TestUnreachableBacksOffToACap(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 12
	h.next = func(int) (Conn, int, error) { return nil, 0, errors.New("connection refused") }
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300, 300}
	for i, d := range want {
		if h.sleeps[i] != d*time.Second {
			t.Fatalf("sleeps = %v", h.sleeps)
		}
	}
	if h.runner() != "mimr_one" {
		t.Error("an outage must keep the runner token")
	}
}

// A 5xx on the upgrade is an outage too.
func TestAServerErrorIsAnOutage(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 2
	h.next = func(int) (Conn, int, error) { return nil, http.StatusBadGateway, errors.New("502") }
	_ = h.run()
	if len(h.sleeps) != 2 || h.sleeps[1] != 2*time.Second || h.runner() != "mimr_one" {
		t.Errorf("sleeps = %v, runner %q", h.sleeps, h.runner())
	}
}

// After a connection that lasted a minute, the next delay starts again from a second.
func TestALongConnectionResetsTheBackoff(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 4
	start := time.Now()
	var clock time.Duration
	var mu sync.Mutex
	h.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return start.Add(clock)
	}
	h.next = func(n int) (Conn, int, error) {
		if n == 3 {
			conn := newFakeConn()
			mu.Lock()
			clock += 2 * time.Minute
			mu.Unlock()
			conn.reads <- readResult{err: errors.New("reset")}
			return conn, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	_ = h.run()
	want := []time.Duration{time.Second, 2 * time.Second, time.Second, 2 * time.Second}
	for i := range want {
		if h.sleeps[i] != want[i] {
			t.Fatalf("sleeps = %v, want %v", h.sleeps, want)
		}
	}
}

// Turning driving off on the Machines page closes the socket with 4003: the daemon deletes its token and stops.
func TestRevokedSocketDeletesTheTokenAndStops(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			t.Fatal("reconnected after a revocation")
		}
		conn := newFakeConn()
		conn.reads <- readResult{err: CloseError{Code: CloseRevoked}}
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if h.runner() != "" || len(h.sleeps) != 0 {
		t.Errorf("runner %q, sleeps %v", h.runner(), h.sleeps)
	}
	creds, _ := credentials.Load(h.home)
	if creds.Token != "mima_machine" {
		t.Error("the machine token must stay: the machine still sends its activity")
	}
}

// A daemon that was off when driving was turned off learns it from a 401 on its next upgrade.
func TestUnauthorizedUpgradeDeletesTheTokenAndStops(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			t.Fatal("retried a revoked token")
		}
		return nil, http.StatusUnauthorized, errors.New("401")
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if h.runner() != "" {
		t.Errorf("runner %q", h.runner())
	}
}

// `mima serve enable` again replaced the token while this daemon ran: the old one's revocation must not delete the new.
func TestRevokedWhileANewTokenWaitsReconnectsWithIt(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.next = func(n int) (Conn, int, error) {
		if n == 1 {
			creds, _ := credentials.Load(h.home)
			creds.RunnerToken = "mimr_two"
			_ = credentials.Save(h.home, *creds)
			conn := newFakeConn()
			conn.reads <- readResult{err: CloseError{Code: CloseRevoked}}
			return conn, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	_ = h.run()
	if len(h.dials) < 2 || h.dials[1].token != "mimr_two" || h.runner() != "mimr_two" {
		t.Errorf("dials %+v, runner %q", h.dials, h.runner())
	}
	if h.sleeps[0] != time.Second {
		t.Errorf("the reconnect with the new token waits nothing: sleeps %v", h.sleeps)
	}
}

// A locked team (unpaid subscription) waits the longest delay, keeping its token.
func TestLockedTeamWaitsTheLongest(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 2
	h.next = func(int) (Conn, int, error) { return nil, http.StatusForbidden, errors.New("403") }
	_ = h.run()
	if h.sleeps[0] != MaxDelay || h.sleeps[1] != MaxDelay || h.runner() != "mimr_one" {
		t.Errorf("sleeps %v, runner %q", h.sleeps, h.runner())
	}
}

// A connection whose pings get no pong is dead: the daemon drops it and reconnects.
func TestNoPongReconnects(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.pong = 20 * time.Millisecond
	h.next = func(n int) (Conn, int, error) {
		if n == 1 {
			return silentConn{newFakeConn()}, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	_ = h.run()
	if len(h.dials) < 1 || len(h.sleeps) != 1 || h.sleeps[0] != time.Second {
		t.Errorf("dials %d, sleeps %v", len(h.dials), h.sleeps)
	}
}

// `mima serve disable` deleted the token while the daemon ran (its process survived the service's stop): it stops.
func TestTokenDeletedLocallyStops(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.next = func(n int) (Conn, int, error) {
		if n > 1 {
			t.Fatal("reconnected after disable")
		}
		creds, _ := credentials.Load(h.home)
		creds.RunnerToken = ""
		_ = credentials.Save(h.home, *creds)
		return newFakeConn(), 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if len(h.sleeps) != 0 {
		t.Errorf("sleeps %v", h.sleeps)
	}
}

// Against a real WebSocket server: the bearer token, the hello, a pong, then a 4003 close.
func TestAgainstAWebSocketServer(t *testing.T) {
	var auth string
	hello := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/runner" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_, first, err := conn.Read(ctx)
		if err != nil {
			return
		}
		hello <- string(first)
		_, next, err := conn.Read(ctx)
		if err == nil && string(next) == ping {
			_ = conn.Write(ctx, websocket.MessageText, []byte(pong))
		}
		_ = conn.Close(CloseRevoked, "revoked")
	}))
	defer server.Close()
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_machine", RunnerToken: "mimr_real"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The real ones would look for this computer's agents, and still write in home once Run is over.
	agents := func(context.Context) []drive.MachineAgent { return nil }
	scan := func() gitfolders.Report { return gitfolders.Report{} }
	err := Run(ctx, Options{Home: home, Version: "dev", OS: "darwin", Dial: Dial, PingEvery: 50 * time.Millisecond, Agents: agents, Scan: scan})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer mimr_real" {
		t.Errorf("Authorization %q", auth)
	}
	if got := <-hello; !strings.Contains(got, `"type":"hello"`) || !strings.Contains(got, `"os":"darwin"`) {
		t.Errorf("hello %s", got)
	}
	creds, _ := credentials.Load(home)
	if creds.RunnerToken != "" {
		t.Error("the revoked token is still there")
	}
}
