package drive

import (
	"encoding/json"
	"os"
	"regexp"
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
			Config map[string]struct {
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				Env     map[string]string `json:"env"`
				Mode    string            `json:"default_tools_approval_mode"`
			} `json:"config"`
		}
		if err := json.Unmarshal(line.Params, &v); err != nil {
			t.Fatal(err)
		}
		if line.Method == "thread/start" {
			if v.Config != nil {
				t.Errorf("a turn without the switch got %+v", v.Config)
			}
			continue
		}
		if len(v.Config) != 1 {
			t.Fatalf("config %s", line.Params)
		}
		for name, server := range v.Config {
			if name != "mcp_servers."+ourServer.FindString(name) || server.Mode != "approve" || server.Args[0] != "helpers" || server.Env[HelpersKeyEnv] == "" {
				t.Errorf("%s %+v", name, server)
			}
		}
	}
	if strings.Join(seen, ",") != "thread/start,thread/resume" {
		t.Errorf("seen %v", seen)
	}
}

// agy asks for each call: mima answers for its own server, and for no other.
func TestAgyToolsAskNobody(t *testing.T) {
	l := &led{newAgySetup(t)}
	l.turnWithTools(AgentAntigravity, "default", "ask-mcp", "accept-edits")
	asked := l.waitEntry(KindApproval, 1)
	if !strings.Contains(asked.Request, "irko") || ourServer.MatchString(asked.Request) {
		t.Errorf("asked %+v", asked)
	}
	l.m.Answer(id, asked.ID, true, false)
	entries := l.waitTurns(id, 2)
	n := 0
	for _, e := range entries {
		if e.Kind == KindApproval {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d approvals", n)
	}
	told, _ := os.ReadFile(l.record)
	if !strings.Contains(string(told), `"optionId":"allow"`) || len(ourServer.FindAllString(string(told), -1)) != 1 {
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
	if !strings.Contains(string(raw), servers[1]+"_*") {
		t.Errorf("rules %s", raw)
	}
	if held, _ := json.Marshal(gate); !strings.Contains(string(held), servers[1]) {
		t.Errorf("gate %s", held)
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
