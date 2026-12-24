package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// What the machine can drive (MIM-77, decisions 0079 and 0080): for each agent, whether it is installed, its version, whether it
// is signed in, and its models. Never the account, its plan, a credential or a path.

// MaxAgentModels is the most models an agent reports, and maxModelName the longest name (packages/protocol agents.ts).
const (
	MaxAgentModels = 20
	maxModelName   = 100
)

// probeWait is how long an agent gets to answer.
const probeWait = 15 * time.Second

// AgentModel is a model an agent offers.
type AgentModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Levels are the thinking levels it takes, in its agent's order (decision 0109). Left out when it takes none.
	Levels []string `json:"levels,omitempty"`
}

// MachineAgent is what the machine says of one agent.
type MachineAgent struct {
	Agent     string  `json:"agent"`
	Installed bool    `json:"installed"`
	Version   *string `json:"version"`
	// SignedIn is nil when it can't be told.
	SignedIn *bool        `json:"signedIn"`
	Models   []AgentModel `json:"models"`
}

// claudeModels are the aliases Claude Code takes, its own default first.
var claudeModels = []AgentModel{{ID: "default", Name: "Default"}, {ID: "opus", Name: "Opus"}, {ID: "sonnet", Name: "Sonnet"},
	{ID: "haiku", Name: "Haiku"}}

var agentVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,39}$`)

func version(text string) *string {
	if !agentVersion.MatchString(text) {
		return nil
	}
	return &text
}

// Probe asks the machine's agents what they are, until ctx ends. The finds are nil for the
// real ones.
func Probe(ctx context.Context, home string, findClaude, findAntigravity, findPi, findCodex, findOpenCode, findGrok func() (string, error)) []MachineAgent {
	if findClaude == nil {
		findClaude = func() (string, error) { return FindClaude(home) }
	}
	if findAntigravity == nil {
		findAntigravity = func() (string, error) { return FindAntigravity(home) }
	}
	if findPi == nil {
		findPi = func() (string, error) { return FindPi(home) }
	}
	if findCodex == nil {
		findCodex = func() (string, error) { return FindCodex(home) }
	}
	if findOpenCode == nil {
		findOpenCode = func() (string, error) { return FindOpenCode(home) }
	}
	if findGrok == nil {
		findGrok = func() (string, error) { return FindGrok(home) }
	}
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	agents := make([]MachineAgent, 6)
	var all sync.WaitGroup
	all.Go(func() { agents[0] = probeClaude(ctx, home, findClaude) })
	all.Go(func() { agents[1] = probeAntigravity(ctx, home, findAntigravity) })
	all.Go(func() { agents[2] = probePi(ctx, home, findPi) })
	all.Go(func() { agents[3] = probeCodex(ctx, home, findCodex) })
	all.Go(func() { agents[4] = probeOpenCode(ctx, home, findOpenCode) })
	all.Go(func() { agents[5] = probeGrok(ctx, home, findGrok) })
	all.Wait()
	return agents
}

func probeClaude(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentClaude, Models: []AgentModel{}}
	path, err := find()
	if err != nil {
		return agent
	}
	agent.Installed, agent.Models = true, claudeModels
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.WaitDelay = time.Second
	detach(cmd)
	if out, err := cmd.Output(); err == nil {
		// "2.1.50 (Claude Code)".
		if words := strings.Fields(string(out)); len(words) > 0 {
			agent.Version = version(words[0])
		}
	}
	levels := claudeLevels(ctx, home, path)
	agent.Models = slices.Clone(claudeModels)
	for i, model := range agent.Models {
		agent.Models[i].Levels = levels[model.ID]
	}
	return agent
}

// claudeLevels asks a `claude` that gets no prompt what its models take, by alias: it runs no hook and keeps no session.
// Its answer holds the account too, which is not read.
func claudeLevels(ctx context.Context, home, path string) map[string][]string {
	// A folder of its own: no project of the member's is opened.
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	// A file, not an argument: `claude` may be a script that would mangle the quotes of one.
	settings := filepath.Join(dir, "claude-probe.json")
	if os.WriteFile(settings, []byte(`{"disableAllHooks":true}`), 0o600) != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, path, "--print", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--no-session-persistence", "--strict-mcp-config", "--settings", settings)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"levels","request":{"subtype":"initialize"}}` + "\n")
	detach(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	levels := map[string][]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		var answer struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Models []struct {
						Value  string   `json:"value"`
						Levels []string `json:"supportedEffortLevels"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" {
			continue
		}
		for _, model := range answer.Response.Response.Models {
			levels[model.Value] = levelsNamed(model.Levels...)
		}
	}
	return levels
}

// silent is the handler of a connection that asks nothing of an agent but what it is.
type silent struct{}

func (silent) Request(json.RawMessage, string, json.RawMessage) bool { return false }
func (silent) Notification(string, json.RawMessage)                  {}

// probeAntigravity opens a session and closes it, with no prompt: it spends none of the member's quota, fires none of
// agy's hooks and leaves no session behind (seen with agy 1.6.0).
func probeAntigravity(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentAntigravity, Models: []AgentModel{}}
	path, err := find()
	if err != nil {
		return agent
	}
	agent.Installed = true
	// A folder of its own: no project of the member's is opened.
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return agent
	}
	cmd := exec.Command(path, "acp")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	detach(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return agent
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return agent
	}
	afterStart(cmd)
	in := feed(stdin)
	client := acp.New(in.send, silent{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(out)
		for {
			line, err := reader.ReadBytes('\n')
			client.Read(line)
			if err != nil {
				client.Close()
				_ = cmd.Wait()
				release(cmd)
				return
			}
		}
	}()
	defer func() {
		in.close()
		select {
		case <-done:
		case <-time.After(stopGrace):
			killTree(cmd, done)
		}
	}()

	said, err := openAntigravity(ctx, client)
	if err != nil {
		return agent
	}
	agent.Version = version(said)
	var session agySession
	err = setupCall(ctx, client, "session/new", map[string]any{"cwd": dir, "mcpServers": []any{}}, &session)
	if signedIn := err == nil; signedIn || errors.Is(sessionError(err), errSignedOut) {
		agent.SignedIn = &signedIn
	}
	if err != nil {
		return agent
	}
	agent.Models = antigravityModels(session)
	_ = setupCall(ctx, client, "session/close", map[string]string{"sessionId": session.ID}, nil)
	return agent
}

// antigravityModels are the session's, the one agy starts with first.
func antigravityModels(session agySession) []AgentModel {
	models := []AgentModel{}
	seen := map[string]bool{}
	add := func(id, name string) {
		name = cut(strings.TrimSpace(name), maxModelName)
		if seen[id] || !ValidModel(id) || name == "" || len(models) == MaxAgentModels {
			return
		}
		seen[id] = true
		models = append(models, AgentModel{ID: id, Name: name})
	}
	for _, model := range session.Models.Available {
		if model.ID == session.Models.Current {
			add(model.ID, model.Name)
		}
	}
	for _, model := range session.Models.Available {
		add(model.ID, model.Name)
	}
	return models
}

// probePi asks a `pi --mode rpc` with no session for its version and models, and closes it: no prompt, no model called,
// nothing kept. Pi has no sign-in of its own to tell: its models are those it has a key or a local server for.
func probePi(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentPi, Models: []AgentModel{}}
	path, err := find()
	if err != nil {
		return agent
	}
	agent.Installed = true
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return agent
	}
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	detach(cmd)
	if out, err := cmd.Output(); err == nil {
		agent.Version = version(strings.TrimSpace(string(out)))
	}
	cmd = exec.CommandContext(ctx, path, "--mode", "rpc", "--no-session")
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	// Both asks at once, then the end of its input: Pi answers them and exits.
	cmd.Stdin = strings.NewReader(`{"id":"state","type":"get_state"}` + "\n" + `{"id":"models","type":"get_available_models"}` + "\n")
	detach(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return agent
	}
	agent.Models = piModels(out)
	return agent
}

// piModel is a model as Pi describes it.
type piModel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	BaseURL  string `json:"baseUrl"`
}

// local says whether a model is served on this machine or its network, as a model the member set up is: those come
// before a provider's catalog, which may hold hundreds.
func (m piModel) local() bool {
	u, err := url.Parse(m.BaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// piModels reads Pi's answers: the model a new session starts on first, then local ones, then the others, each as
// provider/id.
func piModels(out []byte) []AgentModel {
	var current piModel
	var available []piModel
	for line := range strings.SplitSeq(string(out), "\n") {
		var r struct {
			ID      string          `json:"id"`
			Success bool            `json:"success"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal([]byte(line), &r) != nil || !r.Success {
			continue
		}
		switch r.ID {
		case "state":
			var state struct {
				Model *piModel `json:"model"`
			}
			if json.Unmarshal(r.Data, &state) == nil && state.Model != nil {
				current = *state.Model
			}
		case "models":
			var list struct {
				Models []piModel `json:"models"`
			}
			if json.Unmarshal(r.Data, &list) == nil {
				available = list.Models
			}
		}
	}
	models := []AgentModel{}
	seen := map[string]bool{}
	add := func(m piModel) {
		id := m.Provider + "/" + m.ID
		name := cut(strings.TrimSpace(m.Name), maxModelName)
		if name == "" {
			name = cut(m.ID, maxModelName)
		}
		if m.Provider == "" || seen[id] || !ValidModel(id) || len(models) == MaxAgentModels {
			return
		}
		seen[id] = true
		models = append(models, AgentModel{ID: id, Name: name})
	}
	if current.ID != "" {
		add(current)
	}
	for _, m := range available {
		if m.local() {
			add(m)
		}
	}
	for _, m := range available {
		add(m)
	}
	return models
}
