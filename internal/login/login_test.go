package login

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

const machineToken = "mima_SECRETmachinetokenSECRET"

// fakeAPI plays Mimamori's device flow: the code, a few pending polls, then the token and the exchange.
type fakeAPI struct {
	mu         sync.Mutex
	pending    int
	tokenError string
	exchange   int
	clientID   string
	machine    map[string]string
	bearer     string
	// folders is the team's choice for machines with no folder declared, as POST /api/events answers it ("" = no
	// answer).
	folders string
}

func (f *fakeAPI) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/device/code", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.clientID = body["client_id"]
		f.mu.Unlock()
		writeJSON(w, 200, map[string]any{
			"device_code": "dev-123", "user_code": "ABCD1234", "interval": 5, "expires_in": 600,
			"verification_uri":          "http://" + r.Host + "/device",
			"verification_uri_complete": "http://" + r.Host + "/device?user_code=ABCD1234",
		})
	})
	mux.HandleFunc("POST /api/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.pending > 0 {
			f.pending--
			writeJSON(w, 400, map[string]string{"error": "authorization_pending"})
			return
		}
		if f.tokenError != "" {
			writeJSON(w, 400, map[string]string{"error": f.tokenError})
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": "device-access-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("POST /api/machines", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.machine = body
		f.bearer = r.Header.Get("Authorization")
		if f.exchange != 0 {
			writeJSON(w, f.exchange, map[string]string{"error": "no-team"})
			return
		}
		writeJSON(w, 201, map[string]any{
			"token":   machineToken,
			"machine": map[string]string{"id": "m-1", "name": body["name"], "os": body["os"]},
			"team":    "Acme",
		})
	})
	mux.HandleFunc("POST /api/events", func(w http.ResponseWriter, _ *http.Request) {
		if f.folders == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSON(w, 202, map[string]any{"accepted": 0, "ignored": 0, "chat": false,
			"scope": map[string]any{"activity": true, "usage": false, "chat": false, "folders": f.folders}})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type run struct {
	out     bytes.Buffer
	opened  []string
	sleeps  []time.Duration
	asked   []string
	answers []bool
}

func (r *run) options(api, home string) Options {
	return Options{
		API:      api,
		Home:     home,
		Hostname: func() (string, error) { return "studio.local", nil },
		OS:       "darwin",
		Out:      &r.out,
		Open:     func(url string) error { r.opened = append(r.opened, url); return nil },
		Sleep:    func(d time.Duration) { r.sleeps = append(r.sleeps, d) },
		Confirm: func(question string) bool {
			r.asked = append(r.asked, question)
			if len(r.answers) == 0 {
				return false
			}
			answer := r.answers[0]
			r.answers = r.answers[1:]
			return answer
		},
		Client: &http.Client{Timeout: 5 * time.Second},
	}
}

func TestLoginLinksTheMachine(t *testing.T) {
	api := &fakeAPI{pending: 2}
	server := httptest.NewServer(api.handler(t))
	defer server.Close()
	home := t.TempDir()
	r := &run{}

	if err := Run(context.Background(), r.options(server.URL, home)); err != nil {
		t.Fatal(err)
	}
	if api.clientID != "mima" {
		t.Errorf("client id %q, want mima", api.clientID)
	}
	if len(r.opened) != 1 || !strings.Contains(r.opened[0], "user_code=ABCD1234") {
		t.Errorf("opened %v", r.opened)
	}
	if !strings.Contains(r.out.String(), "ABCD1234") {
		t.Errorf("the code is not printed:\n%s", r.out.String())
	}
	if len(r.sleeps) != 3 || r.sleeps[0] != 5*time.Second {
		t.Errorf("polled with sleeps %v, want three of 5s", r.sleeps)
	}
	if api.bearer != "Bearer device-access-token" {
		t.Errorf("exchange bearer %q", api.bearer)
	}
	if api.machine["name"] != "studio" || api.machine["os"] != "darwin" || len(api.machine) != 2 {
		t.Errorf("sent %v, want the short hostname and the OS only", api.machine)
	}
	creds, err := credentials.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != machineToken || creds.API != server.URL || creds.MachineID != "m-1" || creds.Team != "Acme" {
		t.Errorf("saved %+v", creds)
	}
	if strings.Contains(r.out.String(), machineToken) {
		t.Error("the machine token was printed")
	}
	if !strings.Contains(r.out.String(), `Linked as "studio" to Acme`) {
		t.Errorf("output:\n%s", r.out.String())
	}
}

func TestLoginUsesTheGivenName(t *testing.T) {
	api := &fakeAPI{}
	server := httptest.NewServer(api.handler(t))
	defer server.Close()
	r := &run{}
	opts := r.options(server.URL, t.TempDir())
	opts.Name = "  work laptop  "
	if err := Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if api.machine["name"] != "work laptop" {
		t.Errorf("name %q", api.machine["name"])
	}
}

func TestLoginSlowsDownWhenAsked(t *testing.T) {
	api := &fakeAPI{}
	mux := http.NewServeMux()
	first := true
	mux.HandleFunc("POST /api/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		if first {
			first = false
			writeJSON(w, 400, map[string]string{"error": "slow_down"})
			return
		}
		api.handler(t).ServeHTTP(w, r)
	})
	mux.Handle("/", api.handler(t))
	server := httptest.NewServer(mux)
	defer server.Close()
	r := &run{}
	if err := Run(context.Background(), r.options(server.URL, t.TempDir())); err != nil {
		t.Fatal(err)
	}
	if len(r.sleeps) != 2 || r.sleeps[1] != 10*time.Second {
		t.Errorf("sleeps %v, want 5s then 10s", r.sleeps)
	}
}

func TestLoginStopsOnDenialOrExpiry(t *testing.T) {
	for code, message := range map[string]string{"access_denied": "cancelled", "expired_token": "expired"} {
		t.Run(code, func(t *testing.T) {
			api := &fakeAPI{tokenError: code}
			server := httptest.NewServer(api.handler(t))
			defer server.Close()
			home := t.TempDir()
			r := &run{}
			err := Run(context.Background(), r.options(server.URL, home))
			if err == nil || !strings.Contains(err.Error(), message) {
				t.Errorf("err %v, want one saying %q", err, message)
			}
			if _, err := credentials.Load(home); err == nil {
				t.Error("credentials written anyway")
			}
		})
	}
}

func TestLoginExplainsAMissingTeam(t *testing.T) {
	api := &fakeAPI{exchange: 403}
	server := httptest.NewServer(api.handler(t))
	defer server.Close()
	r := &run{}
	err := Run(context.Background(), r.options(server.URL, t.TempDir()))
	if err == nil || !strings.Contains(err.Error(), "team") {
		t.Errorf("err %v", err)
	}
}

func TestLoginAsksBeforeReplacingALink(t *testing.T) {
	api := &fakeAPI{}
	server := httptest.NewServer(api.handler(t))
	defer server.Close()
	home := t.TempDir()
	old := credentials.Credentials{API: server.URL, Token: "mima_old", Name: "studio", Team: "Acme"}
	if err := credentials.Save(home, old); err != nil {
		t.Fatal(err)
	}

	r := &run{answers: []bool{false}}
	if err := Run(context.Background(), r.options(server.URL, home)); err != nil {
		t.Fatal(err)
	}
	if len(r.asked) != 1 || api.clientID != "" {
		t.Fatalf("asked %v, device flow started: %v", r.asked, api.clientID != "")
	}
	if creds, _ := credentials.Load(home); creds.Token != "mima_old" {
		t.Error("the link was replaced after a no")
	}

	r = &run{answers: []bool{true}}
	if err := Run(context.Background(), r.options(server.URL, home)); err != nil {
		t.Fatal(err)
	}
	if creds, _ := credentials.Load(home); creds.Token != machineToken {
		t.Error("the link was not replaced after a yes")
	}
	if !strings.Contains(r.out.String(), "Machines page") {
		t.Errorf("no word about the old machine:\n%s", r.out.String())
	}
}

func TestMachineName(t *testing.T) {
	for host, want := range map[string]string{
		"studio.local":                   "studio",
		"build-01":                       "build-01",
		"":                               "computer",
		strings.Repeat("a", 80) + ".lan": strings.Repeat("a", 64),
	} {
		if got := MachineName("", host); got != want {
			t.Errorf("machineName(%q) = %q, want %q", host, got, want)
		}
	}
	if got := MachineName("Mine", "studio.local"); got != "Mine" {
		t.Errorf("a given name: %q", got)
	}
}

// MIM-38: when the team sends only declared folders, login says how to declare one.
func TestLoginMentionsScopeWhenTheTeamWantsDeclaredFolders(t *testing.T) {
	for mode, want := range map[string]bool{"declared": true, "all": false} {
		api := &fakeAPI{folders: mode}
		server := httptest.NewServer(api.handler(t))
		r := &run{}
		if err := Run(context.Background(), r.options(server.URL, t.TempDir())); err != nil {
			t.Fatal(err)
		}
		server.Close()
		if got := strings.Contains(r.out.String(), "mima scope add <folder>"); got != want {
			t.Errorf("%s: mentions scope %v, want %v:\n%s", mode, got, want, r.out.String())
		}
	}
}
