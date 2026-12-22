package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/login"
	"github.com/Zansuken/mimamori-agent/internal/serve"
)

const (
	testCode     = "K7QF-2M9D-X4TB"
	machineToken = "mima_SECRETmachinetokenSECRET"
	runnerToken  = "mimr_SECRETrunnertokenSECRET"
	revokedToken = "mima_SECRETrevokedtokenSECRET"
	attributesNo = "\x1b[?1;2c" // a terminal without Sixel
	questionLine = "Connect this computer to Acme?"
	plainPrompt  = "Type 1, 2 or 3, then press Enter: "
)

// fakeTerm is a person at a terminal: input holds what was typed and not read yet, and react answers what shows.
type fakeTerm struct {
	mu       sync.Mutex
	out      bytes.Buffer
	input    chan []byte
	plain    bool // a terminal that cannot go raw
	restored bool
	react    func(t *fakeTerm, shown string)
}

func newTerm(react func(*fakeTerm, string)) *fakeTerm {
	return &fakeTerm{input: make(chan []byte, 64), react: react}
}

func (t *fakeTerm) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.out.Write(p)
	t.mu.Unlock()
	if t.react != nil {
		t.react(t, string(p))
	}
	return len(p), nil
}

func (t *fakeTerm) Input() <-chan []byte { return t.input }

func (t *fakeTerm) Size() (int, int, error) { return 80, 30, nil }

func (t *fakeTerm) Raw() (func(), error) {
	if t.plain {
		return nil, errors.New("no raw mode here")
	}
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.restored = true
	}, nil
}

func (t *fakeTerm) Flush() {
	for {
		select {
		case _, open := <-t.input:
			if !open {
				return
			}
		default:
			return
		}
	}
}

func (t *fakeTerm) shown() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.out.String()
}

// types sends keys a moment later, as a person does once they have read the question.
func (t *fakeTerm) types(keys ...string) {
	go func() {
		time.Sleep(3 * testTiming.Guard)
		for _, key := range keys {
			t.input <- []byte(key)
		}
	}()
}

// person answers the terminal's own query, then types keys once the question shows.
func person(keys ...string) *fakeTerm {
	var asked sync.Once
	return newTerm(func(t *fakeTerm, shown string) {
		if strings.Contains(shown, "\x1b[c") {
			t.input <- []byte(attributesNo)
		}
		if strings.Contains(shown, questionLine) {
			asked.Do(func() { t.types(keys...) })
		}
	})
}

var testTiming = Timing{
	Probe:    500 * time.Millisecond,
	Quiet:    5 * time.Millisecond,
	Guard:    20 * time.Millisecond,
	Answer:   5 * time.Second,
	Frame:    5 * time.Millisecond,
	Step:     time.Millisecond,
	Done:     time.Millisecond,
	Declined: time.Millisecond,
}

type call struct {
	path, bearer, agent string
	body                map[string]any
}

// fakeAPI plays the server's three routes, and keeps what it was sent.
type fakeAPI struct {
	mu    sync.Mutex
	calls []call
	// refuse is the error code /api/setup/run answers with, "" for none.
	refuse string
	// runner is the status of /api/machines/runner, 0 for 201.
	runner int
	// denied: the person says no on the browser's approval page.
	denied bool
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{
		path: r.URL.RequestURI(), bearer: r.Header.Get("Authorization"), agent: r.UserAgent(), body: body,
	})
	reply := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	switch r.URL.Path {
	case "/api/events":
		if r.Header.Get("Authorization") == "Bearer "+revokedToken {
			reply(401, map[string]string{"error": "unlinked"})
			return
		}
		reply(202, map[string]any{})
	case "/api/auth/device/code":
		reply(200, map[string]any{
			"device_code": "dev-123", "user_code": "ABCD1234", "interval": 1, "expires_in": 600,
			"verification_uri_complete": "http://" + r.Host + "/device?user_code=ABCD1234",
		})
	case "/api/auth/device/token":
		if f.denied {
			reply(400, map[string]string{"error": "access_denied"})
			return
		}
		reply(200, map[string]any{"access_token": "device-access-token"})
	case "/api/machines":
		reply(201, map[string]any{
			"token": machineToken, "machine": map[string]string{"id": "m-1", "name": "maya-mbp"}, "team": "Acme",
		})
	case "/api/machines/runner":
		if f.runner != 0 {
			reply(f.runner, map[string]string{"error": "no"})
			return
		}
		reply(201, map[string]string{"token": runnerToken})
	case "/api/setup/run":
		switch {
		case f.refuse != "":
			reply(410, map[string]string{"error": f.refuse})
		case body["step"] == "asking":
			reply(200, map[string]any{
				"team": "Acme", "account": "lea@acme.dev", "tint": "violet", "teammates": []any{"teal", nil},
			})
		case body["step"] == "yes" || body["step"] == "only":
			reply(201, map[string]any{
				"token": machineToken, "machine": map[string]string{"id": "m-1", "name": "maya-mbp"}, "team": "Acme",
			})
		default:
			w.WriteHeader(204)
		}
	default:
		w.WriteHeader(404)
	}
}

// reports are the bodies sent to /api/setup/run.
func (f *fakeAPI) reports() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.path == "/api/setup/run" {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAPI) steps() []string {
	var out []string
	for _, c := range f.reports() {
		step, _ := c.body["step"].(string)
		out = append(out, step)
	}
	return out
}

type world struct {
	api     *fakeAPI
	home    string
	out     bytes.Buffer
	browser int
	opts    Options
}

// newWorld is a computer with Codex alone, not linked, and its person at term (nil: no terminal).
func newWorld(t *testing.T, term *fakeTerm) *world {
	t.Helper()
	w := &world{api: &fakeAPI{}, home: t.TempDir()}
	server := httptest.NewServer(w.api)
	t.Cleanup(server.Close)
	if err := os.MkdirAll(filepath.Join(w.home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "mima")
	if err := os.WriteFile(exe, []byte("mima"), 0o755); err != nil {
		t.Fatal(err)
	}
	nothing := func(string) string { return "" }
	run := func(context.Context, string, string, ...string) ([]byte, error) { return nil, nil }
	w.opts = Options{
		API:      server.URL,
		Code:     testCode,
		Home:     w.home,
		OS:       "linux",
		Hostname: func() (string, error) { return "maya-mbp.local", nil },
		Getenv: func(name string) string {
			if name == "TERM" {
				return "xterm-256color"
			}
			return ""
		},
		Out:    &w.out,
		Client: server.Client(),
		Open: func() (Terminal, error) {
			if term == nil {
				return nil, errors.New("no terminal")
			}
			return term, nil
		},
		Browser: func(context.Context) error {
			w.browser++
			return nil
		},
		Install: install.Options{
			Home: w.home, Exe: exe, GOOS: "linux", Getenv: nothing,
			LookPath: func(string) (string, error) { return "", errors.New("not found") },
			Run:      run,
			Out:      io.Discard,
			Confirm:  func(string) bool { return false },
			Now:      time.Now,
		},
		Serve: serve.EnableOptions{
			Home:   w.home,
			Client: server.Client(),
			Out:    io.Discard,
			Service: serve.Service{
				GOOS: "linux", Home: w.home, Exe: exe,
				Run: func(context.Context, string, ...string) ([]byte, error) { return nil, nil },
			},
		},
		Timing: testTiming,
	}
	return w
}

func (w *world) hooksAdded() bool {
	_, err := os.Stat(filepath.Join(w.home, ".codex", "hooks.json"))
	return err == nil
}

func (w *world) linked() bool {
	_, err := os.Stat(credentials.Path(w.home))
	return err == nil
}

func givenBack(t *testing.T, term *fakeTerm) {
	t.Helper()
	term.mu.Lock()
	defer term.mu.Unlock()
	if !term.restored || !strings.HasSuffix(term.out.String(), leaveScreen) {
		t.Errorf("the terminal was not given back (restored %v)", term.restored)
	}
}

// noSecret: neither a token nor the code is ever shown.
func noSecret(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, secret := range []string{testCode, machineToken, runnerToken} {
			if strings.Contains(text, secret) {
				t.Errorf("a secret is shown: %s", secret[:4])
			}
		}
	}
}

func TestYesLinksAddsTheHooksAndTurnsDrivingOn(t *testing.T) {
	term := person("\r")
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatalf("Run: %v\n%s", err, w.out.String())
	}
	if want := []string{"asking", "yes", "tools", "connected"}; !reflect.DeepEqual(w.api.steps(), want) {
		t.Errorf("steps = %v, want %v", w.api.steps(), want)
	}
	creds, err := credentials.Load(w.home)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != machineToken || creds.RunnerToken != runnerToken || creds.Team != "Acme" {
		t.Error("the link or the driving token was not saved")
	}
	if !w.hooksAdded() || !w.opts.Serve.Service.Installed() {
		t.Error("the hooks or the background service are missing")
	}
	out := w.out.String()
	if !strings.Contains(out, "Connected to Acme as lea@acme.dev on maya-mbp.") {
		t.Errorf("no summary:\n%s", out)
	}
	if !strings.HasSuffix(out, codexTrust+"\n") {
		t.Errorf("the last line does not say how to trust Codex's hook:\n%s", out)
	}
	if w.browser != 0 {
		t.Error("the browser was asked")
	}
	reports := w.api.reports()
	if reports[1].bearer != "" || reports[2].bearer != "Bearer "+machineToken {
		t.Error("the machine token goes with the steps after the link, and only those")
	}
	noSecret(t, out, term.shown())
	givenBack(t, term)
}

func TestTheSecondAnswerLinksWithoutDriving(t *testing.T) {
	term := person("2", "\r")
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatalf("Run: %v\n%s", err, w.out.String())
	}
	if want := []string{"asking", "only", "tools", "connected"}; !reflect.DeepEqual(w.api.steps(), want) {
		t.Errorf("steps = %v, want %v", w.api.steps(), want)
	}
	creds, err := credentials.Load(w.home)
	if err != nil {
		t.Fatal(err)
	}
	if creds.RunnerToken != "" || w.opts.Serve.Service.Installed() || !w.hooksAdded() {
		t.Error("the second answer adds the hooks and leaves driving off")
	}
	givenBack(t, term)
}

func TestNoLinksNothing(t *testing.T) {
	for name, keys := range map[string][]string{
		"the third answer": {"3", "\r"},
		"Ctrl+C":           {"\x03"},
		"Ctrl+D":           {"\x04"},
	} {
		t.Run(name, func(t *testing.T) {
			term := person(keys...)
			w := newWorld(t, term)
			if err := Run(context.Background(), w.opts); err != nil {
				t.Fatal(err)
			}
			if want := []string{"asking", "no"}; !reflect.DeepEqual(w.api.steps(), want) {
				t.Errorf("steps = %v, want %v", w.api.steps(), want)
			}
			if w.linked() || w.hooksAdded() {
				t.Error("something was set up without a yes")
			}
			if !strings.Contains(w.out.String(), "Nothing was connected.") {
				t.Errorf("not said:\n%s", w.out.String())
			}
			givenBack(t, term)
		})
	}
}

func TestAClosedTerminalIsANo(t *testing.T) {
	var closing sync.Once
	term := newTerm(func(term *fakeTerm, shown string) {
		if strings.Contains(shown, "\x1b[c") {
			term.input <- []byte(attributesNo)
		}
		if strings.Contains(shown, questionLine) {
			closing.Do(func() { close(term.input) })
		}
	})
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	if w.linked() || w.hooksAdded() {
		t.Error("something was set up without a yes")
	}
	givenBack(t, term)
}

func TestBeforeTheAnswerOnlyTheCodeAndTheStepLeave(t *testing.T) {
	term := person("3", "\r")
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	w.api.mu.Lock()
	defer w.api.mu.Unlock()
	if len(w.api.calls) != 2 {
		t.Fatalf("%d requests, want 2", len(w.api.calls))
	}
	for i, step := range []string{"asking", "no"} {
		c := w.api.calls[i]
		if want := map[string]any{"code": testCode, "step": step}; !reflect.DeepEqual(c.body, want) {
			t.Errorf("body = %v, want %v", c.body, want)
		}
		if c.path != "/api/setup/run" || c.bearer != "" || c.agent != "mima" {
			t.Errorf("request = %q %q %q", c.path, c.bearer, c.agent)
		}
	}
}

func TestAReturnTypedBeforeTheQuestionIsNotAnAnswer(t *testing.T) {
	var asked sync.Once
	term := newTerm(func(term *fakeTerm, shown string) {
		if strings.Contains(shown, "\x1b[c") {
			term.input <- []byte("\r")
			term.input <- []byte(attributesNo)
			term.input <- []byte("\r")
		}
		if strings.Contains(shown, questionLine) {
			asked.Do(func() { term.types("2", "\r") })
		}
	})
	term.input <- []byte("\r")
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	if steps := w.api.steps(); len(steps) < 2 || steps[1] != "only" {
		t.Errorf("steps = %v: an early Return answered", steps)
	}
}

func TestThePlainQuestion(t *testing.T) {
	var asked sync.Once
	term := newTerm(func(term *fakeTerm, shown string) {
		if strings.Contains(shown, plainPrompt) {
			asked.Do(func() { term.types("1\n") })
		}
	})
	term.plain = true
	// Typed before the question: an empty line would be a no if it counted.
	term.input <- []byte("\n")
	w := newWorld(t, term)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatalf("Run: %v\n%s", err, w.out.String())
	}
	if steps := w.api.steps(); len(steps) < 2 || steps[1] != "yes" {
		t.Errorf("steps = %v, want a yes", steps)
	}
	shown := term.shown()
	for _, want := range []string{questionLine, "lea@acme.dev on maya-mbp", "1. Yes, and let Mimamori start agents here"} {
		if !strings.Contains(shown, want) {
			t.Errorf("%q is not asked:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "\x1b") {
		t.Error("the plain question uses escape sequences")
	}
}

func TestASpentCodeAsksForANewCommand(t *testing.T) {
	for _, code := range []string{"code-used", "code-expired"} {
		t.Run(code, func(t *testing.T) {
			term := person("\r")
			w := newWorld(t, term)
			w.api.refuse = code
			if err := Run(context.Background(), w.opts); !errors.Is(err, ErrFailed) {
				t.Fatalf("err = %v", err)
			}
			if !strings.Contains(w.out.String(), newCommand) {
				t.Errorf("not said:\n%s", w.out.String())
			}
			if w.linked() || w.hooksAdded() || term.shown() != "" {
				t.Error("a refused code asks and sets up nothing")
			}
		})
	}
}

func TestRunAgainChangesNothing(t *testing.T) {
	w := newWorld(t, person("\r"))
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(credentials.Path(w.home))
	if err != nil {
		t.Fatal(err)
	}
	w.out.Reset()
	w.api.mu.Lock()
	w.api.calls = nil
	w.api.mu.Unlock()
	w.opts.Open = func() (Terminal, error) {
		t.Error("asked again")
		return nil, errors.New("no terminal")
	}
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(credentials.Path(w.home))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the link changed")
	}
	reports := w.api.reports()
	if len(reports) != 1 || reports[0].body["step"] != "connected" || reports[0].bearer != "Bearer "+machineToken {
		t.Errorf("steps = %v", w.api.steps())
	}
	out := w.out.String()
	for _, want := range []string{"already linked", "Hooks in place: Codex.", "Starting agents from the app: on.", codexTrust} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not said:\n%s", want, out)
		}
	}
	noSecret(t, out)
}

func TestAFailedStepSaysWhichOneAndWhatToRun(t *testing.T) {
	term := person("\r")
	w := newWorld(t, term)
	w.api.runner = 500
	if err := Run(context.Background(), w.opts); !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v", err)
	}
	out := w.out.String()
	for _, want := range []string{"Could not turn on starting agents from the app:", "Run: mima serve enable"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not said:\n%s", want, out)
		}
	}
	reports := w.api.reports()
	last := reports[len(reports)-1].body
	if last["step"] != "failed" || last["failed"] != "driving" {
		t.Errorf("last report = %v", last)
	}
	noSecret(t, out, term.shown())
	givenBack(t, term)
}

func TestWithoutATerminalTheBrowserAsks(t *testing.T) {
	w := newWorld(t, nil)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatal(err)
	}
	if w.browser != 1 || len(w.api.reports()) != 0 {
		t.Errorf("browser asked %d times, %d reports", w.browser, len(w.api.reports()))
	}
	if w.opts.Serve.Service.Installed() {
		t.Error("driving was turned on without the question")
	}
}

// revoked leaves a link on disk that the server no longer knows, on a computer with no terminal, whose browser
// fallback is the real one.
func revoked(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, nil)
	old := credentials.Credentials{API: w.opts.API, Token: revokedToken, Name: "maya-mbp", Team: "Acme"}
	if err := credentials.Save(w.home, old); err != nil {
		t.Fatal(err)
	}
	w.opts.Browser = BrowserLogin(login.Options{
		API: w.opts.API, Home: w.home, Hostname: w.opts.Hostname, OS: "linux", Out: &w.out,
		Open:   func(string) error { w.browser++; return nil },
		Sleep:  func(time.Duration) {},
		Client: w.opts.Client,
	})
	return w
}

func TestARevokedLinkWithoutATerminalIsApprovedAgain(t *testing.T) {
	w := revoked(t)
	if err := Run(context.Background(), w.opts); err != nil {
		t.Fatalf("Run: %v\n%s", err, w.out.String())
	}
	creds, err := credentials.Load(w.home)
	if err != nil {
		t.Fatal(err)
	}
	if w.browser != 1 || creds.Token != machineToken {
		t.Errorf("browser asked %d times, new link = %v", w.browser, creds.Token == machineToken)
	}
	if !w.hooksAdded() {
		t.Error("the hooks are missing")
	}
}

func TestARefusedApprovalIsNoSuccess(t *testing.T) {
	w := revoked(t)
	w.api.denied = true
	if err := Run(context.Background(), w.opts); !errors.Is(err, ErrFailed) {
		t.Fatalf("err = %v", err)
	}
	if w.hooksAdded() {
		t.Error("the hooks were added though nothing is linked")
	}
}

func TestNoCodeIsRefused(t *testing.T) {
	w := newWorld(t, nil)
	w.opts.Code = " "
	if err := Run(context.Background(), w.opts); err == nil {
		t.Fatal("no error")
	}
	if w.browser != 0 || len(w.api.reports()) != 0 {
		t.Error("something ran without a code")
	}
}

func TestATerminalReplyIsNeverAKey(t *testing.T) {
	var k keys
	var got []string
	for _, chunk := range []string{"\x1b", "[?1", ";2;4c", "\x1b[A", "\r"} {
		got = append(got, k.feed([]byte(chunk))...)
	}
	if want := []string{"\x1b[?1;2;4c", "\x1b[A", "\r"}; !reflect.DeepEqual(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
}

// TestReportsMatchTheContract holds what mima sends to the fixtures packages/protocol reads.
func TestReportsMatchTheContract(t *testing.T) {
	tools := []string{"claude-code", "codex"}
	for name, sent := range map[string]report{
		"asking":    {Code: testCode, Step: "asking"},
		"no":        {Code: testCode, Step: "no"},
		"yes":       {Code: testCode, Step: "yes", Machine: &machine{Name: "maya-mbp", OS: "darwin"}},
		"only":      {Code: testCode, Step: "only", Machine: &machine{Name: "tom-pc", OS: "windows"}},
		"tools":     {Code: testCode, Step: "tools", Tools: &tools},
		"connected": {Code: testCode, Step: "connected"},
		"failed":    {Code: testCode, Step: "failed", Failed: "driving"},
	} {
		raw, err := json.Marshal(sent)
		if err != nil {
			t.Fatal(err)
		}
		fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", "setup", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(fixture, &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sends %s, the contract has %s", name, raw, fixture)
		}
	}
}
