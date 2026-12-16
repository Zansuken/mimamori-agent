package serve

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

func runnerServer(t *testing.T, status int, body string) (*httptest.Server, *[]string) {
	t.Helper()
	var auths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/machines/runner" {
			http.NotFound(w, r)
			return
		}
		auths = append(auths, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, &auths
}

func enableOptions(t *testing.T, api string, r *ran) (EnableOptions, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	if api != "" {
		_ = credentials.Save(home, credentials.Credentials{API: api, Token: "mima_machine", Name: "laptop"})
	}
	out := &bytes.Buffer{}
	return EnableOptions{
		Home:    home,
		Client:  &http.Client{},
		Service: Service{GOOS: "linux", Home: home, Exe: "/usr/local/bin/mima", Run: r.run(nil)},
		Out:     out,
	}, out
}

func TestEnableGetsARunnerTokenAndStartsTheService(t *testing.T) {
	server, auths := runnerServer(t, http.StatusCreated, `{"token":"mimr_secret"}`)
	r := &ran{}
	opts, out := enableOptions(t, server.URL, r)
	if err := Enable(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if len(*auths) != 1 || (*auths)[0] != "Bearer mima_machine" {
		t.Errorf("auth %v", *auths)
	}
	creds, _ := credentials.Load(opts.Home)
	if creds.RunnerToken != "mimr_secret" || creds.Token != "mima_machine" {
		t.Errorf("creds %+v", creds)
	}
	if !opts.Service.Installed() || len(r.calls) == 0 {
		t.Error("the service is not installed")
	}
	if strings.Contains(out.String(), "mimr_secret") {
		t.Error("the runner token was printed")
	}
	if !strings.Contains(out.String(), "Driving is on for laptop") {
		t.Errorf("out: %s", out)
	}
}

func TestEnableNeedsALinkedMachine(t *testing.T) {
	opts, _ := enableOptions(t, "", &ran{})
	err := Enable(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "mima login") {
		t.Errorf("err = %v", err)
	}
}

func TestEnableSaysWhyTheServerRefused(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{http.StatusUnauthorized, `{"error":"unlinked"}`, "mima login"},
		{http.StatusBadRequest, `{"error":"cloud-machine"}`, "cloud"},
		{http.StatusForbidden, `{"error":"team-locked"}`, "subscription"},
		{http.StatusBadGateway, ``, "try again"},
	}
	for _, c := range cases {
		server, _ := runnerServer(t, c.status, c.body)
		r := &ran{}
		opts, _ := enableOptions(t, server.URL, r)
		err := Enable(context.Background(), opts)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d: err = %v, want %q", c.status, err, c.want)
		}
		if opts.Service.Installed() {
			t.Errorf("%d: installed anyway", c.status)
		}
		creds, _ := credentials.Load(opts.Home)
		if creds.RunnerToken != "" {
			t.Errorf("%d: kept a token", c.status)
		}
	}
}

func TestDisableRemovesTheServiceAndTheToken(t *testing.T) {
	server, _ := runnerServer(t, http.StatusCreated, `{"token":"mimr_secret"}`)
	r := &ran{}
	opts, out := enableOptions(t, server.URL, r)
	_ = Enable(context.Background(), opts)
	out.Reset()
	if err := Disable(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if opts.Service.Installed() {
		t.Error("still installed")
	}
	creds, _ := credentials.Load(opts.Home)
	if creds.RunnerToken != "" || creds.Token != "mima_machine" {
		t.Errorf("creds %+v", creds)
	}
	if !strings.Contains(out.String(), "Driving is off") {
		t.Errorf("out: %s", out)
	}
}

func TestDisableWhenNeverEnabled(t *testing.T) {
	opts, out := enableOptions(t, "https://mimamori.test", &ran{})
	if err := Disable(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "was not on") {
		t.Errorf("out: %s", out)
	}
}
