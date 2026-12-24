package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
			agents := Probe(context.Background(), t.TempDir(), none, c.find, none, none, none, none)
			if len(agents) != 6 || agents[0].Agent != AgentClaude || agents[0].Installed || agents[1].Agent != AgentAntigravity {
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

func TestProbeOpenCode(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	for _, c := range []struct {
		name, broken string
		find         func() (string, error)
		installed    bool
		signedIn     string
		models       []string
	}{
		{"not installed", "", none, false, "null", []string{}},
		{"signed out", "signed-out", os.Executable, true, "false", []string{"opencode/big-pickle"}},
		// The member's own model first, then their providers' newest, then OpenCode's own; never a fast or flex one.
		{"signed in", "", os.Executable, true, "true",
			[]string{"openai/gpt-6-luna", "openai/gpt-6-astra", "openai/gpt-5.4", "opencode/big-pickle"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			record := filepath.Join(t.TempDir(), "opencode.jsonl")
			t.Setenv("MIMA_FAKE_OPENCODE", record)
			t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", c.broken)
			agents := Probe(context.Background(), t.TempDir(), none, none, none, none, c.find, none)
			found := agents[4]
			signedIn, _ := json.Marshal(found.SignedIn)
			ids := []string{}
			for _, m := range found.Models {
				ids = append(ids, m.ID)
			}
			if found.Agent != AgentOpenCode || found.Installed != c.installed || string(signedIn) != c.signedIn || !slices.Equal(ids, c.models) {
				t.Errorf("opencode %+v, signed in %s, models %v", found, signedIn, ids)
			}
			raw, _ := json.Marshal(agents)
			if strings.Contains(string(raw), "SECRET") {
				t.Errorf("message %s", raw)
			}
			if told, _ := os.ReadFile(record); len(told) != 0 {
				t.Errorf("a probe opened a session: %s", told)
			}
			if c.installed && (found.Version == nil || *found.Version != "1.19.6") {
				t.Errorf("version %v", found.Version)
			}
		})
	}
}

func TestOpenCodeModelsAreTwentyAtMost(t *testing.T) {
	var listed []openCodeModel
	for i := range 300 {
		listed = append(listed, openCodeModel{fmt.Sprintf("openai/m-%03d", i), "", "2026-01-01", nil})
		// A variant for another use is never offered.
		listed = append(listed, openCodeModel{fmt.Sprintf("openai/m-%03d-healthcare", i), "", "2026-12-01", nil})
	}
	models := openCodeModels(listed, "openai/m-250")
	if len(models) != MaxAgentModels || models[0].ID != "openai/m-250" || strings.HasSuffix(models[1].ID, "-healthcare") {
		t.Errorf("%d models, first %+v", len(models), models[:1])
	}
}
