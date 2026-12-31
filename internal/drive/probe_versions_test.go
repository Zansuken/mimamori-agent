package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The exact model behind each of Claude Code's aliases (MIM-263, decision 0079 as amended).

// versionsOf is each model's, as "id=resolved".
func versionsOf(models []AgentModel) string {
	var all []string
	for _, m := range models {
		all = append(all, m.ID+"="+m.Resolved)
	}
	return strings.Join(all, " ")
}

func TestAProbeSaysWhichModelsClaudeCodesAliasesStandFor(t *testing.T) {
	record := filepath.Join(t.TempDir(), "claude.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", record)
	claude := probeClaude(t.Context(), t.TempDir(), os.Executable)
	// A longer context is not another version; what is not a model id is left out; no Fable is offered.
	want := "default=claude-opus-5-6 opus=claude-opus-5-6 sonnet=claude-sonnet-5-6 haiku="
	if got := versionsOf(claude.Models); got != want {
		t.Errorf("versions %q", got)
	}
	if raw, _ := json.Marshal(claude); strings.Contains(string(raw), "SECRET") {
		t.Errorf("the account leaked: %s", raw)
	}
}

func TestAProbeListsFableOnlyWhenClaudeCodeOffersIt(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE", filepath.Join(t.TempDir(), "claude.jsonl"))
	t.Setenv("MIMA_FAKE_CLAUDE_FABLE", "1")
	claude := probeClaude(t.Context(), t.TempDir(), os.Executable)
	want := "default=claude-opus-5-6 opus=claude-opus-5-6 fable=claude-fable-5-2 sonnet=claude-sonnet-5-6 haiku="
	if got := versionsOf(claude.Models); got != want {
		t.Errorf("versions %q", got)
	}
	if claude.Models[2].Name != "Fable" || len(claudeModels) != 4 {
		t.Errorf("models %+v, the fixed list %+v", claude.Models, claudeModels)
	}
}

// A list kept from an earlier answer says a version only while Claude Code is the one that said it.
func TestAKeptVersionIsNotSaidForAnotherClaudeCode(t *testing.T) {
	home := t.TempDir()
	at := time.Now()
	old, next := "2.1.352", "2.1.358"
	answered := MachineAgent{Agent: AgentClaude, Installed: true, Version: &old,
		Models: []AgentModel{{ID: "opus", Name: "Opus", Resolved: "claude-opus-5-5"}}}
	lastModels(home, []MachineAgent{answered}, at)
	for _, c := range []struct {
		version *string
		want    string
	}{{&old, "opus=claude-opus-5-5"}, {&next, "opus="}, {nil, "opus="}} {
		agents := []MachineAgent{{Agent: AgentClaude, Installed: true, Version: c.version, Models: []AgentModel{}, unsaid: true}}
		lastModels(home, agents, at)
		if got := versionsOf(agents[0].Models); got != c.want {
			t.Errorf("%v: %q, want %q", c.version, got, c.want)
		}
	}
}
