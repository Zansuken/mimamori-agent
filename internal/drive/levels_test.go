package drive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// How hard the agent thinks (MIM-153, decision 0109): what each probe reads, and what each driver asks for.

var none = func() (string, error) { return "", os.ErrNotExist }

// levelsOf is each model's levels, as "id=low,high".
func levelsOf(models []AgentModel) string {
	var all []string
	for _, m := range models {
		all = append(all, m.ID+"="+strings.Join(m.Levels, ","))
	}
	return strings.Join(all, " ")
}

func TestAProbeSaysClaudeCodesLevels(t *testing.T) {
	record := filepath.Join(t.TempDir(), "claude.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", record)
	home := t.TempDir()
	claude := Probe(t.Context(), home, os.Executable, none, none, none, none, none)[0]
	if claude.Version == nil || *claude.Version != "2.1.358" {
		t.Errorf("version %+v", claude.Version)
	}
	// The aliases only, a model that takes none with none, and no name of a level that is not one.
	want := "default=low,medium,high,xhigh,max opus=low,high sonnet=low,medium haiku="
	if got := levelsOf(claude.Models); got != want {
		t.Errorf("levels %q", got)
	}
	if raw, _ := json.Marshal(claude); strings.Contains(string(raw), "SECRET") {
		t.Errorf("the account leaked: %s", raw)
	}
	// No prompt, no hook and no session left behind.
	raw, _ := os.ReadFile(record)
	var run invocation
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	for _, flag := range []string{"--print", "--no-session-persistence", "--strict-mcp-config"} {
		if !slices.Contains(run.Args, flag) {
			t.Errorf("no %s in %v", flag, run.Args)
		}
	}
	i := slices.Index(run.Args, "--settings")
	if i < 0 {
		t.Fatalf("no settings: %v", run.Args)
	}
	if settings, _ := os.ReadFile(run.Args[i+1]); !strings.Contains(string(settings), `"disableAllHooks":true`) {
		t.Errorf("settings %s", settings)
	}
	if !strings.Contains(run.Prompt, `"initialize"`) || strings.Contains(run.Prompt, `"user"`) {
		t.Errorf("asked %s", run.Prompt)
	}
}

// An agent that names no level, as an older one, keeps its models.
func TestAProbeOfAClaudeThatNamesNoLevelKeepsItsModels(t *testing.T) {
	t.Setenv("MIMA_FAKE_CLAUDE", filepath.Join(t.TempDir(), "claude.jsonl"))
	t.Setenv("MIMA_FAKE_CLAUDE_OLD", "1")
	claude := probeClaude(t.Context(), t.TempDir(), os.Executable)
	if got := levelsOf(claude.Models); got != "default= opus= sonnet= haiku=" {
		t.Errorf("levels %q", got)
	}
}

func TestAProbeSaysCodexsLevels(t *testing.T) {
	t.Setenv("MIMA_FAKE_CODEX", filepath.Join(t.TempDir(), "codex.jsonl"))
	codex := probeCodex(t.Context(), t.TempDir(), os.Executable)
	// `ultra` and `persistent` change how Codex works, and are left out (decision 0109).
	if got := levelsOf(codex.Models); got != "gpt-6.3-astra=low,medium,high,xhigh,max gpt-6.2-sol=" {
		t.Errorf("levels %q", got)
	}
}

func TestAProbeSaysOpenCodesLevels(t *testing.T) {
	t.Setenv("MIMA_FAKE_OPENCODE", filepath.Join(t.TempDir(), "opencode.jsonl"))
	openCode := probeOpenCode(t.Context(), t.TempDir(), os.Executable)
	levels := map[string]string{}
	for _, m := range openCode.Models {
		levels[m.ID] = strings.Join(m.Levels, ",")
	}
	// In OpenCode's own order, and none where a model has no variant.
	if levels["openai/gpt-6-luna"] != "low,high,max" || levels["opencode/big-pickle"] != "" {
		t.Errorf("levels %v", levels)
	}
}

func TestLevelsAreBoundedWordsOnce(t *testing.T) {
	got := levelsNamed("low", "low", "default", "Very High", "--effort", "high")
	if strings.Join(got, ",") != "low,high" {
		t.Errorf("%v", got)
	}
	var many []string
	for i := range 20 {
		many = append(many, fmt.Sprintf("l%d", i))
	}
	if n := len(levelsNamed(many...)); n != MaxLevels {
		t.Errorf("%d levels", n)
	}
}

// claudeRuns are the runs of the fake claude.
func (s *setup) claudeRuns() []invocation {
	raw, _ := os.ReadFile(s.record)
	var runs []invocation
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var run invocation
		if json.Unmarshal([]byte(line), &run) == nil {
			runs = append(runs, run)
		}
	}
	return runs
}

func effortOf(args []string) string {
	if i := slices.Index(args, "--effort"); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestClaudeCodeIsToldTheLevelOfTheTurnOnly(t *testing.T) {
	t.Setenv("CLAUDE_CODE_EFFORT_LEVEL", "low")
	s := newSetup(t)
	s.m.At("high").StartAgent(AgentClaude, id, "~/code/api", false, "reply", "opus", "ask")
	s.waitTurns(id, 1)
	s.m.At("").SendOnce("", id, "resumed", "opus", "ask")
	entries := s.waitTurns(id, 2)
	runs := s.claudeRuns()
	if len(runs) != 2 || effortOf(runs[0].Args) != "high" || slices.Contains(runs[1].Args, "--effort") {
		t.Fatalf("runs %+v", runs)
	}
	// The machine's own variable wins over the flag: it goes from the turn that has a level, and stays otherwise.
	if runs[0].Effort != "" || runs[1].Effort != "low" {
		t.Errorf("CLAUDE_CODE_EFFORT_LEVEL %q then %q", runs[0].Effort, runs[1].Effort)
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "SECRET-THINKING") {
		t.Errorf("a thought left: %s", raw)
	}
}

// turnStarts are the params of each `turn/start`.
func (s *setup) turnStarts() []map[string]any {
	var starts []map[string]any
	for _, line := range s.told() {
		if line.Method == "turn/start" {
			var params map[string]any
			_ = json.Unmarshal(line.Params, &params)
			starts = append(starts, params)
		}
	}
	return starts
}

func TestCodexIsToldTheLevelOfTheTurnOnly(t *testing.T) {
	s := newCodexSetup(t)
	s.m.At("xhigh").StartAgent(AgentCodex, id, "~/code/api", false, "reply", "gpt-6.3-astra", "accept-edits")
	s.waitTurns(id, 1)
	s.m.Send(id, "hello", "gpt-6.3-astra", "ask")
	entries := s.waitTurns(id, 2)
	starts := s.turnStarts()
	if len(starts) != 2 || starts[0]["effort"] != "xhigh" {
		t.Fatalf("turns %+v", starts)
	}
	if _, said := starts[1]["effort"]; said || len(starts[1]) != 2 {
		t.Errorf("the default asks for no effort: %+v", starts[1])
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "SECRET-THOUGHT") {
		t.Errorf("a thought left: %s", raw)
	}
}

// efforts are the values OpenCode's effort option was set to, "" for the end of a turn.
func (s *setup) efforts() []string {
	var set []string
	for _, line := range s.told() {
		var params struct {
			ID    string `json:"configId"`
			Value string `json:"value"`
		}
		_ = json.Unmarshal(line.Params, &params)
		switch {
		case line.Method == "session/set_config_option" && params.ID == "effort":
			set = append(set, params.Value)
		case line.Method == "session/prompt":
			set = append(set, "")
		}
	}
	return set
}

func TestAnOpenCodeThreadLeftAloneIsNeverToldAnEffort(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.startOpenCode("reply", "ask")
	s.waitTurns(id, 1)
	s.m.Send(id, "reply", "openai/gpt-6-luna", "ask")
	s.waitTurns(id, 2)
	if got := s.efforts(); !slices.Equal(got, []string{"", ""}) {
		t.Errorf("efforts %v", got)
	}
}

// OpenCode keeps a session's effort: back at Default, the session gets what it had before the first level.
func TestOpenCodeIsPutBackAsItWasAtDefault(t *testing.T) {
	s := newOpenCodeSetup(t)
	send := func(level, model string, turns int) []Entry {
		t.Helper()
		s.m.At(level).SendOnce("", id, "reply", model, "ask")
		return s.waitTurns(id, turns)
	}
	s.m.At("high").StartAgent(AgentOpenCode, id, "~/code/api", false, "reply", "openai/gpt-6-luna", "ask")
	s.waitTurns(id, 1)
	send("max", "openai/gpt-6-luna", 2)
	send("", "openai/gpt-6-luna", 3)
	entries := send("", "openai/gpt-6-luna", 4)
	// What it was is asked back once, then nothing more.
	if got := s.efforts(); !slices.Equal(got, []string{"high", "", "max", "", "low", "", ""}) {
		t.Errorf("efforts %v", got)
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "SECRET-THOUGHT") {
		t.Errorf("a thought left: %s", raw)
	}
	// Another model starts at its own: nothing to put back.
	send("high", "openai/gpt-6-luna", 5)
	send("", "openai/gpt-6-astra", 6)
	if got := s.efforts(); !slices.Equal(got[len(got)-3:], []string{"high", "", ""}) {
		t.Errorf("efforts %v", got)
	}
}

func TestAnOpenCodeThatDoesNotTakeTheLevelDoesNotRun(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.m.At("banana").StartAgent(AgentOpenCode, id, "~/code/api", false, "reply", "openai/gpt-6-luna", "ask")
	entries := s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusFailed || last.Error == nil || *last.Error != openCodeNoLevel {
		t.Errorf("turn %+v", last)
	}
	if slices.Contains(s.efforts(), "") {
		t.Errorf("the prompt went: %v", s.efforts())
	}
}
