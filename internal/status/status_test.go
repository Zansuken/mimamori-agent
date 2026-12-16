package status

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func options(home string, client *http.Client, out *bytes.Buffer) Options {
	exe := filepath.Join(home, "mima-build")
	_ = os.WriteFile(exe, []byte("mima"), 0o755)
	return Options{
		Home:   home,
		Client: client,
		Now:    func() time.Time { return t0 },
		Out:    out,
		Install: install.Options{
			Home:     home,
			Exe:      exe,
			GOOS:     "darwin",
			Getenv:   func(string) string { return "" },
			LookPath: func(string) (string, error) { return "", os.ErrNotExist },
			Out:      &bytes.Buffer{},
			Confirm:  func(string) bool { return true },
			Yes:      true,
			Now:      func() time.Time { return t0 },
		},
	}
}

func TestStatusShowsTheLinkEachPluginAndTheLastSend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".cursor"), 0o755)
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1", Name: "ada-mac", Team: "Acme"})
	_ = state.Save(home, state.State{LastSend: &state.Send{At: t0.Add(-2 * time.Minute), Result: "accepted", Events: 3}})
	_ = spool.Append(spool.Dir(home), []byte(`{"id":"evt_1"}`))
	var out bytes.Buffer
	opts := options(home, server.Client(), &out)
	if err := install.Install(context.Background(), opts.Install); err != nil {
		t.Fatal(err)
	}

	if code := Run(context.Background(), opts); code != 0 {
		t.Errorf("exit code %d", code)
	}
	for _, want := range []string{
		`Machine: linked as "ada-mac" to Acme`,
		"Claude Code: not found",
		"Cursor: plugin installed",
		"Last send: 2 min ago, 3 events accepted",
		"Waiting: 1 event",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "mima_t") {
		t.Error("the machine token was printed")
	}
}

// MIM-73: whether this machine lets Mimamori drive its agents, never with the runner token.
func TestStatusSaysWhetherDrivingIsOn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	for runner, want := range map[string]string{
		"":            "Driving: off. Run mima serve enable to start and steer agents here from Mimamori.",
		"mimr_secret": "Driving: on (mima serve). Turn it off with mima serve disable.",
	} {
		home := t.TempDir()
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", Name: "ada-mac", RunnerToken: runner})
		var out bytes.Buffer
		Run(context.Background(), options(home, server.Client(), &out))
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
		if strings.Contains(out.String(), "mimr_secret") {
			t.Error("the runner token was printed")
		}
	}
}

func TestStatusOfAMachineNeverLinked(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".cursor"), 0o755)
	var out bytes.Buffer
	if code := Run(context.Background(), options(home, http.DefaultClient, &out)); code != 1 {
		t.Errorf("exit code %d", code)
	}
	for _, want := range []string{"Machine: not linked", "Cursor: plugin missing, run mima install", "Last send: never"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestStatusOfARevokedMachine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1"})
	id := "m1"
	_ = state.Save(home, state.State{LastSend: &state.Send{At: t0.Add(-30 * time.Second), Result: "unlinked", Events: 2}, UnlinkedMachine: &id})
	var out bytes.Buffer
	if code := Run(context.Background(), options(home, server.Client(), &out)); code != 1 {
		t.Errorf("exit code %d", code)
	}
	for _, want := range []string{"Machine: unlinked", "Last send: 30 s ago, refused: this machine is unlinked"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestStatusPrintsWhatTheTeamsAgentsSend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	cases := []struct {
		state state.State
		want  string
	}{
		{state.State{}, "Sends: activity. The team's choices arrive with the next send."},
		{
			state.State{Scope: &state.Scope{Activity: true, Usage: true, Chat: true}, Chat: true},
			"Sends: activity, usage, chat\n",
		},
		{
			state.State{Scope: &state.Scope{Activity: true, Usage: false, Chat: true}},
			"Sends: activity. Not sent: usage (off for the team), chat (you don't share yours)\n",
		},
		{
			state.State{Scope: &state.Scope{Activity: true, Usage: true, Chat: false}},
			"Sends: activity, usage. Not sent: chat (off for the team)\n",
		},
	}
	for _, c := range cases {
		home := t.TempDir()
		_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1", Name: "ada-mac"})
		_ = state.Save(home, c.state)
		var out bytes.Buffer
		Run(context.Background(), options(home, server.Client(), &out))
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("output lacks %q:\n%s", c.want, out.String())
		}
	}
}

// MIM-38: status says which folders send, and keeps the team's choices the server's answer carries.
func TestStatusShowsTheFolders(t *testing.T) {
	answer := `{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":false,"chat":false,"folders":"declared"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1", Name: "ada-mac", Team: "Acme"})
	var out bytes.Buffer
	Run(context.Background(), options(home, server.Client(), &out))
	if !strings.Contains(out.String(), "Folders: none declared, and your team sends only declared folders: this machine sends nothing. Add one with mima scope add <folder>.") {
		t.Errorf("no folder, declared only:\n%s", out.String())
	}
	if !state.Load(home).DeclaredOnly() {
		t.Error("the team's choice from the answer was not kept")
	}

	_, _, _ = folders.Add(home, t.TempDir())
	_, _, _ = folders.Add(home, t.TempDir())
	out.Reset()
	Run(context.Background(), options(home, server.Client(), &out))
	if !strings.Contains(out.String(), "Folders: limited to 2 folders (mima scope list).") {
		t.Errorf("two folders:\n%s", out.String())
	}

	answer = strings.Replace(answer, `"declared"`, `"all"`, 1)
	home = t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1"})
	out.Reset()
	Run(context.Background(), options(home, server.Client(), &out))
	if !strings.Contains(out.String(), "Folders: all. To send only some projects, run mima scope add <folder>.") {
		t.Errorf("no folder, everything sends:\n%s", out.String())
	}
}

// MIM-51: status says the version, whether it updates itself and how the last attempt went.
func TestVersionText(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		version string
		auto    bool
		st      state.State
		want    string
	}{
		{"dev", false, state.State{}, "dev (development build: no automatic update)"},
		{"0.1.6", false, state.State{}, "0.1.6 (automatic update off: MIMA_NO_AUTO_UPDATE). Run mima update."},
		{"0.1.6", true, state.State{}, "0.1.6, updates itself when a release comes out"},
		{"0.1.6", true, state.State{Update: &state.Update{CheckedAt: now.Add(-2 * time.Hour)}}, "0.1.6, updates itself when a release comes out. Checked 2 h ago"},
		{"0.1.7", true, state.State{Update: &state.Update{CheckedAt: now.Add(-time.Hour), From: "0.1.6", To: "0.1.7", Updated: true}}, "0.1.7, updates itself when a release comes out. Updated from 0.1.6 1 h ago"},
		{"0.1.6", true, state.State{MinVersion: "0.1.7", Update: &state.Update{CheckedAt: now.Add(-5 * time.Minute), Error: "no latest release (404)"}}, "0.1.6, below the 0.1.7 your team needs, updates itself when a release comes out. Last try 5 min ago failed: no latest release (404)"},
		// MIM-68: behind the latest release the server announced, and the team's minimum wins when both apply.
		{"0.1.8", true, state.State{MinVersion: "0.1.6", LatestVersion: "0.1.12"}, "0.1.8, behind the latest 0.1.12, updates itself when a release comes out"},
		{"0.1.6", true, state.State{MinVersion: "0.1.7", LatestVersion: "0.1.12"}, "0.1.6, below the 0.1.7 your team needs, updates itself when a release comes out"},
	}
	for _, c := range cases {
		if got := versionText(c.version, c.auto, c.st, now); got != c.want {
			t.Errorf("versionText(%q) =\n %q\nwant\n %q", c.version, got, c.want)
		}
	}
}
