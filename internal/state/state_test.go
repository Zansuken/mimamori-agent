package state

import (
	"os"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

func TestSaveThenLoad(t *testing.T) {
	home := t.TempDir()
	if s := Load(home); s.LastSend != nil || s.UnlinkedMachine != nil {
		t.Fatalf("a machine that never sent has an empty state, got %+v", s)
	}
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	id := "m1"
	if err := Save(home, State{LastSend: &Send{At: at, Result: "accepted", Events: 3}, UnlinkedMachine: &id}); err != nil {
		t.Fatal(err)
	}
	got := Load(home)
	if got.LastSend == nil || !got.LastSend.At.Equal(at) || got.LastSend.Result != "accepted" || got.LastSend.Events != 3 {
		t.Errorf("LastSend = %+v", got.LastSend)
	}
	if !got.Unlinked(credentials.Credentials{MachineID: "m1"}) {
		t.Error("machine m1 should read as unlinked")
	}
	if got.Unlinked(credentials.Credentials{MachineID: "m2"}) {
		t.Error("a new link (machine m2) should not read as unlinked")
	}
}

func TestLoadIgnoresABrokenFile(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(credentials.Dir(home), 0o700)
	_ = os.WriteFile(Path(home), []byte("{not json"), 0o600)
	if s := Load(home); s.LastSend != nil {
		t.Errorf("got %+v", s)
	}
}

func TestUsageStaysOffUntilTheServerSaysSo(t *testing.T) {
	if (State{}).UsageAllowed() {
		t.Error("a machine that never heard the team's scope must not send usage")
	}
	if (State{Scope: &Scope{Activity: true, Usage: false, Chat: true}}).UsageAllowed() {
		t.Error("usage is off for the team")
	}
	if !(State{Scope: &Scope{Activity: true, Usage: true}}).UsageAllowed() {
		t.Error("usage is on for the team")
	}
	home := t.TempDir()
	_ = Save(home, State{Scope: &Scope{Activity: true, Usage: true}})
	if got := Load(home); got.Scope == nil || !got.Scope.Usage || !got.Scope.Activity {
		t.Errorf("scope not kept: %+v", got.Scope)
	}
}
