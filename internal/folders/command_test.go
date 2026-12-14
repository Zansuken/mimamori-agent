package folders

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

func TestScopeAddReportsTheCountAndListsTheFolders(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":0,"ignored":0,"chat":false,"scope":{"activity":true,"usage":true,"chat":false,"folders":"declared"}}`))
	}))
	defer server.Close()
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: server.URL, Token: "mima_t", MachineID: "m1", Team: "Acme"})
	acme := mkdir(t, filepath.Join(home, "code", "acme"))

	var out bytes.Buffer
	code := Command(context.Background(), Options{Home: home, Args: []string{"add", "~/code/acme"}, Out: &out, Client: server.Client()})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	want := "Agents in these folders and below send to Acme:\n  " + acme + "\nAgents anywhere else send nothing."
	if !strings.Contains(out.String(), want) {
		t.Errorf("output:\n%s", out.String())
	}
	if len(bodies) != 1 || bodies[0]["folders"] != float64(1) {
		t.Fatalf("bodies = %v", bodies)
	}
	// The count only: no path in what was sent.
	raw, _ := json.Marshal(bodies)
	if strings.Contains(string(raw), "acme") || strings.Contains(string(raw), home) {
		t.Errorf("a path left the machine: %s", raw)
	}
	if !state.Load(home).DeclaredOnly() {
		t.Error("the team's choices from the answer were not kept")
	}

	out.Reset()
	code = Command(context.Background(), Options{Home: home, Args: []string{"remove", acme}, Out: &out, Client: server.Client()})
	if code != 0 || !strings.Contains(out.String(), "No folder declared, and Acme sends only declared folders: this machine sends nothing.\nAdd one: mima scope add <folder>") {
		t.Errorf("exit %d:\n%s", code, out.String())
	}
	if len(bodies) != 2 || bodies[1]["folders"] != float64(0) {
		t.Errorf("bodies = %v", bodies)
	}
}

func TestScopeWorksOffline(t *testing.T) {
	home := t.TempDir()
	_ = credentials.Save(home, credentials.Credentials{API: "http://127.0.0.1:1", Token: "mima_t", MachineID: "m1"})
	dir := mkdir(t, filepath.Join(home, "acme"))
	var out bytes.Buffer
	if code := Command(context.Background(), Options{Home: home, Args: []string{"add", dir}, Out: &out, Client: &http.Client{}}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "learns the new count with the next send") || len(Load(home)) != 1 {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestScopeListAndErrors(t *testing.T) {
	home := t.TempDir()
	var out bytes.Buffer
	if code := Command(context.Background(), Options{Home: home, Out: &out}); code != 0 ||
		!strings.Contains(out.String(), "No folder declared: agents in every folder send to your team.") {
		t.Errorf("list, exit %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := Command(context.Background(), Options{Home: home, Args: []string{"add", filepath.Join(home, "nope")}, Out: &out}); code != 1 ||
		!strings.Contains(out.String(), "no such folder") {
		t.Errorf("missing folder, exit %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := Command(context.Background(), Options{Home: home, Args: []string{"remove", home}, Out: &out}); code != 1 ||
		!strings.Contains(out.String(), "was not declared") {
		t.Errorf("remove undeclared, exit %d:\n%s", code, out.String())
	}
	out.Reset()
	if code := Command(context.Background(), Options{Home: home, Args: []string{"add"}, Out: &out}); code != 2 {
		t.Errorf("add without a folder: exit %d", code)
	}
}
