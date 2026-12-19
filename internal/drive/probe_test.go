package drive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbe(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	for _, c := range []struct {
		name, broken string
		find         func() (string, error)
		installed    bool
		signedIn     string
		models       int
	}{
		{"not installed", "", none, false, "null", 0},
		{"signed out", "signed-out", os.Executable, true, "false", 0},
		{"signed in", "", os.Executable, true, "true", MaxAgentModels},
	} {
		t.Run(c.name, func(t *testing.T) {
			record := filepath.Join(t.TempDir(), "agy.jsonl")
			t.Setenv("MIMA_FAKE_AGY", record)
			t.Setenv("MIMA_FAKE_AGY_BROKEN", c.broken)
			agents := Probe(context.Background(), t.TempDir(), none, c.find, none, none)
			if len(agents) != 4 || agents[0].Agent != AgentClaude || agents[0].Installed || agents[1].Agent != AgentAntigravity {
				t.Fatalf("agents %+v", agents)
			}
			agy := agents[1]
			signedIn, _ := json.Marshal(agy.SignedIn)
			if agy.Installed != c.installed || string(signedIn) != c.signedIn || len(agy.Models) != c.models {
				t.Errorf("antigravity %+v, signed in %s", agy, signedIn)
			}
			raw, _ := json.Marshal(agents)
			if strings.Contains(string(raw), "SECRET") || !strings.Contains(string(raw), `"models":[`) {
				t.Errorf("message %s", raw)
			}
			if !c.installed {
				return
			}
			if agy.Version == nil || *agy.Version != "1.6.0" {
				t.Errorf("version %v", agy.Version)
			}
			told, _ := os.ReadFile(record)
			if strings.Contains(string(told), "session/prompt") {
				t.Error("a probe sent a prompt")
			}
			if c.models > 0 {
				if agy.Models[0].ID != "model-3" || !strings.Contains(string(told), "session/close") {
					t.Errorf("the model agy starts with comes first, and the session is closed: %+v", agy.Models)
				}
			}
		})
	}
}

func TestVersion(t *testing.T) {
	for text, ok := range map[string]bool{"2.1.50": true, "1.6.0-beta+1": true, "": false, "/usr/bin/agy": false, "a b": false} {
		if got := version(text); (got != nil) != ok {
			t.Errorf("%q: %v", text, got)
		}
	}
}
