package drive

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// turnWithTools is one more turn of a thread in its own worktree, whose owner lets it start helpers.
func (l *led) turnWithTools(agent, model, prompt, mode string) {
	l.t.Helper()
	l.repo()
	l.m.StartAgent(agent, id, "~/code/api", true, "hello", model, mode)
	l.waitTurns(id, 1)
	l.m.At("").Helping(true).SendOnce("", id, prompt, model, mode)
}

var fiveTools = []string{"start_helper", "message_helper", "list_helpers", "read_helper", "stop_helper"}

var ourServer = regexp.MustCompile("mimamori_[0-9a-f]{8}")

// The server goes with the resume, for that process only, and its tools ask nobody.
func TestCodexGetsTheTools(t *testing.T) {
	l := &led{newCodexSetup(t)}
	l.turnWithTools(AgentCodex, "gpt-6.2-sol", "reply", "ask")
	l.waitTurns(id, 2)
	var seen []string
	for _, line := range l.told() {
		if line.Method != "thread/start" && line.Method != "thread/resume" {
			continue
		}
		seen = append(seen, line.Method)
		var v struct {
			Config map[string]json.RawMessage `json:"config"`
		}
		type given struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Mode    string            `json:"default_tools_approval_mode"`
			Enabled []string          `json:"enabled_tools"`
			Tools   map[string]struct {
				Mode string `json:"approval_mode"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(line.Params, &v); err != nil {
			t.Fatal(err)
		}
		servers := map[string]given{}
		for name, raw := range v.Config {
			if !strings.HasPrefix(name, "mcp_servers") {
				continue
			}
			var server given
			if err := json.Unmarshal(raw, &server); err != nil {
				t.Fatal(err)
			}
			servers[name] = server
		}
		if line.Method == "thread/start" {
			if len(servers) != 0 {
				t.Errorf("a turn without the switch got %+v", servers)
			}
			continue
		}
		if len(servers) != 1 {
			t.Fatalf("config %s", line.Params)
		}
		for name, server := range servers {
			if name != "mcp_servers."+ourServer.FindString(name) || server.Args[0] != "helpers" || server.Env[HelpersKeyEnv] == "" {
				t.Errorf("%s %+v", name, server)
			}
			// By their names, and no default for the rest.
			if server.Mode != "" || !slices.Equal(server.Enabled, fiveTools) || len(server.Tools) != len(fiveTools) {
				t.Errorf("tools %+v", server)
			}
			for _, tool := range fiveTools {
				if server.Tools[tool].Mode != "approve" {
					t.Errorf("%s asks", tool)
				}
			}
		}
	}
	if strings.Join(seen, ",") != "thread/start,thread/resume" {
		t.Errorf("seen %v", seen)
	}
}

// agy asks for each call: mima answers for the tools of its own server, and for nothing that looks like them.
func TestAgyToolsAskNobody(t *testing.T) {
	l := &led{newAgySetup(t)}
	l.turnWithTools(AgentAntigravity, "default", "ask-mcp", "accept-edits")
	for i, want := range []string{"delete_all", "_x", "irko", "list_helpers"} {
		asked := l.waitEntry(KindApproval, i+1)
		if !strings.Contains(asked.Request, want) {
			t.Errorf("asked %+v, want %s", asked, want)
		}
		l.m.Answer(id, asked.ID, true, false)
	}
	entries := l.waitTurns(id, 2)
	n := 0
	for _, e := range entries {
		if e.Kind == KindApproval {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d approvals", n)
	}
	told, _ := os.ReadFile(l.record)
	if strings.Count(string(told), `"optionId":"allow"`) != 5 {
		t.Errorf("told %s", told)
	}
}

func TestOpenCodeGetsTheTools(t *testing.T) {
	l := &led{newOpenCodeSetup(t)}
	l.turnWithTools(AgentOpenCode, "default", "reply", "plan")
	l.waitTurns(id, 2)
	_, _, _, content, gate := l.sentEnv()
	var servers []string
	for _, line := range l.told() {
		if line.Method == "session/new" || line.Method == "session/resume" {
			servers = append(servers, ourServer.FindString(string(line.Params)))
		}
	}
	if len(servers) != 2 || servers[0] != "" || servers[1] == "" {
		t.Fatalf("servers %q", servers)
	}
	raw, _ := json.Marshal(content)
	held, _ := json.Marshal(gate)
	for _, tool := range fiveTools {
		if name := `"` + servers[1] + "_" + tool + `"`; !strings.Contains(string(raw), name+`:"allow"`) || !strings.Contains(string(held), name) {
			t.Errorf("%s: rules %s gate %s", tool, raw, held)
		}
	}
	if n := strings.Count(string(raw), servers[1]); n != len(fiveTools) {
		t.Errorf("%d rules name the server: %s", n, raw)
	}
}

// Pi asks for every call: mima answers for the five tools by their whole names.
func TestPiToolsAskNobody(t *testing.T) {
	l := &led{newPiSetup(t)}
	l.turnWithTools(AgentPi, "default", "tools", "ask")
	for i, want := range []string{"__delete_all", "_x__start_helper", "mcp__irko__start_helper"} {
		asked := l.waitEntry(KindApproval, i+1)
		if !strings.HasSuffix(asked.Name, want) {
			t.Errorf("asked %+v, want %s", asked, want)
		}
		l.m.Answer(id, asked.ID, false, false)
	}
	n := 0
	for _, e := range l.waitTurns(id, 2) {
		if e.Kind == KindApproval {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d approvals", n)
	}
}

// Pi's extension registers it, from an environment no command of the turn can read.
func TestPiGetsTheTools(t *testing.T) {
	l := &led{newPiSetup(t)}
	l.turnWithTools(AgentPi, "default", "again", "ask")
	l.waitTurns(id, 2)
	raw, err := os.ReadFile(l.record + ".tools")
	if err != nil {
		t.Fatal(err)
	}
	var server struct {
		Name string            `json:"name"`
		Args []string          `json:"args"`
		Env  map[string]string `json:"env"`
	}
	if json.Unmarshal(raw, &server) != nil || server.Name != ourServer.FindString(server.Name) || server.Args[0] != "helpers" || server.Env[HelpersKeyEnv] == "" {
		t.Errorf("tools %s", raw)
	}
}
