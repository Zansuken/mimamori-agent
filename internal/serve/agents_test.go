package serve

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/drive"
)

func TestAgentsMatchTheContract(t *testing.T) {
	claude, agy, pi, codex, openCode, grok, yes := "2.1.50", "1.6.0", "1.10.0", "0.179.0", "1.19.6", "2.0.25", true
	first := drive.MachineAgent{Agent: "claude-code", Installed: true, Version: &claude,
		Models: []drive.AgentModel{{ID: "default", Name: "Default"}, {ID: "opus", Name: "Opus"}, {ID: "sonnet", Name: "Sonnet"}, {ID: "haiku", Name: "Haiku"}}}
	for file, second := range map[string]drive.MachineAgent{
		"agents-missing": {Agent: "antigravity", Models: []drive.AgentModel{}},
		"agents": {Agent: "antigravity", Installed: true, Version: &agy, SignedIn: &yes, Models: []drive.AgentModel{
			{ID: "gemini-4-hydrogen-low", Name: "Gemini 4 Hydrogen (Low)"}, {ID: "gemini-4-hydrogen-medium", Name: "Gemini 4 Hydrogen (Medium)"},
			{ID: "gemini-4-hydrogen-high", Name: "Gemini 4 Hydrogen (High)"}, {ID: "gemini-4-hydrogen-xhigh", Name: "Gemini 4 Hydrogen (Extra)"}}},
		"agents-pi": {Agent: "pi", Installed: true, Version: &pi, Models: []drive.AgentModel{
			{ID: "laptop/qwen4", Name: "Qwen 4"}, {ID: "amazon-bedrock/amazon.nova-pro-v1:0", Name: "Nova Pro"}}},
		"agents-codex": {Agent: "codex", Installed: true, Version: &codex, SignedIn: &yes, Models: []drive.AgentModel{
			{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra"}, {ID: "gpt-6.2-sol", Name: "GPT-6.2-Sol"}}},
		"agents-opencode": {Agent: "opencode", Installed: true, Version: &openCode, SignedIn: &yes, Models: []drive.AgentModel{
			{ID: "openai/gpt-6-luna", Name: "GPT-6 Luna"}, {ID: "opencode/big-pickle", Name: "Big Pickle"}}},
		"agents-grok": {Agent: "grok", Installed: true, Version: &grok, SignedIn: &yes, Models: []drive.AgentModel{
			{ID: "grok-4.7", Name: "grok-4.7"}, {ID: "grok-mini", Name: "grok-mini"}}},
	} {
		check(t, file, first, second)
	}
	// The levels of the models that take some (decision 0109).
	levels := []string{"low", "medium", "high", "xhigh", "max"}
	version := "2.1.358"
	check(t, "agents-levels", drive.MachineAgent{Agent: "claude-code", Installed: true, Version: &version, Models: []drive.AgentModel{
		{ID: "default", Name: "Default", Levels: levels}, {ID: "opus", Name: "Opus", Levels: levels},
		{ID: "sonnet", Name: "Sonnet", Levels: levels}, {ID: "haiku", Name: "Haiku"}}},
		drive.MachineAgent{Agent: "opencode", Installed: true, Version: &openCode, SignedIn: &yes, Models: []drive.AgentModel{
			{ID: "opencode/deepseek-v4.1-flash-free", Name: "DeepSeek V4.1 Flash", Levels: []string{"low", "high", "max"}},
			{ID: "opencode/big-pickle", Name: "Big Pickle"}}})
}

// A machine with no place for the helpers' socket says so on each agent (MIM-218); one that has says nothing.
func TestAMachineWithNoPlaceForHelpersSaysSo(t *testing.T) {
	version := "2.1.358"
	agents := []drive.MachineAgent{{Agent: "claude-code", Installed: true, Version: &version, Models: []drive.AgentModel{{ID: "default", Name: "Default"}}},
		{Agent: "antigravity", Models: []drive.AgentModel{}}}
	if got := withHelpers(agents, true); got[0].Helpers != nil || got[1].Helpers != nil {
		t.Error("a machine that can says something")
	}
	got := withHelpers(agents, false)
	if agents[0].Helpers != nil {
		t.Error("the report it was given was changed")
	}
	check(t, "agents-no-helpers", got[0], got[1])
}

// MIM-263: the exact models go only to a server that has said it takes them: an older one refuses the field.
func TestAModelsVersionIsLeftOutForAServerThatDoesNotTakeIt(t *testing.T) {
	version := "2.1.358"
	agents := []drive.MachineAgent{{Agent: "claude-code", Installed: true, Version: &version, Models: []drive.AgentModel{
		{ID: "default", Name: "Default", Resolved: "claude-opus-5-6"}, {ID: "opus", Name: "Opus", Resolved: "claude-opus-5-6"},
		{ID: "fable", Name: "Fable", Resolved: "claude-fable-5-2"}, {ID: "sonnet", Name: "Sonnet", Resolved: "claude-sonnet-5-6"},
		{ID: "haiku", Name: "Haiku", Resolved: "claude-haiku-4-5-20251001"}}},
		{Agent: "antigravity", Models: []drive.AgentModel{}}}
	check(t, "agents-versions", agents[0], agents[1])
	plain := withoutVersions(agents)
	if raw, _ := json.Marshal(plain); strings.Contains(string(raw), "resolved") {
		t.Errorf("said: %s", raw)
	}
	if agents[0].Models[0].Resolved == "" {
		t.Error("the report it was given was changed")
	}
}

func TestTheDaemonSaysVersionsOnceTheServerAsksForThem(t *testing.T) {
	for name, c := range map[string]struct {
		ask  string
		said int
	}{
		"an older server":    {`{"type":"agents-ask","helpers":true}`, 0},
		"a server that does": {`{"type":"agents-ask","modelVersions":true}`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "mimr_one")
			h.stopAfter = 1
			h.agents = func(context.Context) []drive.MachineAgent {
				return []drive.MachineAgent{{Agent: "claude-code", Installed: true,
					Models: []drive.AgentModel{{ID: "opus", Name: "Opus", Resolved: "claude-opus-5-6"}}}}
			}
			conn := newFakeConn()
			h.next = func(int) (Conn, int, error) {
				go func() {
					reports := func(n int) func() bool {
						return func() bool { return countPrefix(conn.wrote(), `{"type":"agents"`) == n }
					}
					h.waitFor(reports(1))
					conn.reads <- readResult{text: c.ask}
					h.waitFor(reports(2))
					conn.reads <- readResult{err: errors.New("network gone")}
				}()
				return conn, 0, nil
			}
			if err := h.run(); err != nil {
				t.Fatal(err)
			}
			said := 0
			for _, line := range conn.wrote() {
				if strings.HasPrefix(line, `{"type":"agents"`) && strings.Contains(line, `"resolved":"claude-opus-5-6"`) {
					said++
				}
			}
			// The first report goes before any word of the server's: never with the field.
			if said != c.said {
				t.Errorf("%d reports say it, want %d", said, c.said)
			}
		})
	}
}

func check(t *testing.T, file string, first, second drive.MachineAgent) {
	t.Helper()
	{
		got, err := json.Marshal(NewAgents([]drive.MachineAgent{first, second}))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(contract, "runner", file+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal(want, &b)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: %s\nwant %s", file, got, want)
		}
	}
}

// The agents go after the hello, and again when the room asks.
func TestTheAgentsAreReported(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	var probes atomic.Int32
	h.agents = func(context.Context) []drive.MachineAgent {
		probes.Add(1)
		return []drive.MachineAgent{{Agent: "antigravity", Models: []drive.AgentModel{}}}
	}
	conn := newFakeConn()
	h.next = func(int) (Conn, int, error) {
		go func() {
			reports := func(n int) func() bool {
				return func() bool { return countPrefix(conn.wrote(), `{"type":"agents"`) == n }
			}
			h.waitFor(reports(1))
			conn.reads <- readResult{text: `{"type":"agents-ask"}`}
			h.waitFor(reports(2))
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if n := probes.Load(); n != 2 {
		t.Errorf("%d probes", n)
	}
}

// MIM-218: a machine with no place for helpers says so only to a server that has said it takes the flag: an older one
// refuses the field, and closes the channel.
func TestNoPlaceForHelpersIsSaidOnlyToAServerThatTakesIt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the place is told by the environment of Linux here")
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	for name, ask := range map[string]string{
		"an older server":    `{"type":"agents-ask"}`,
		"a server that does": `{"type":"agents-ask","helpers":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "mimr_one")
			h.stopAfter = 1
			deep := h.home
			for len(deep) < 140 {
				deep = filepath.Join(deep, "a-deep-folder-name")
			}
			if err := os.MkdirAll(deep, 0o700); err != nil {
				t.Fatal(err)
			}
			creds, _ := credentials.Load(h.home)
			if err := credentials.Save(deep, *creds); err != nil {
				t.Fatal(err)
			}
			h.home = deep
			h.agents = func(context.Context) []drive.MachineAgent {
				return []drive.MachineAgent{{Agent: "claude-code", Installed: true, Models: []drive.AgentModel{}}}
			}
			conn := newFakeConn()
			h.next = func(int) (Conn, int, error) {
				go func() {
					reports := func(n int) func() bool {
						return func() bool { return countPrefix(conn.wrote(), `{"type":"agents"`) == n }
					}
					h.waitFor(reports(1))
					conn.reads <- readResult{text: ask}
					h.waitFor(reports(2))
					conn.reads <- readResult{err: errors.New("network gone")}
				}()
				return conn, 0, nil
			}
			if err := h.run(); err != nil {
				t.Fatal(err)
			}
			told := 0
			for _, line := range conn.wrote() {
				if strings.HasPrefix(line, `{"type":"agents"`) && strings.Contains(line, `"helpers":false`) {
					told++
				}
			}
			// The first report goes before any word of the server's: never with the field.
			if want := map[string]int{"an older server": 0, "a server that does": 1}[name]; told != want {
				t.Errorf("%d reports say it, want %d", told, want)
			}
		})
	}
}
