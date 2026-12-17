package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// What the machine can drive (MIM-77, decision 0079): for each agent, whether it is installed, its version, whether it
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
var claudeModels = []AgentModel{{"default", "Default"}, {"opus", "Opus"}, {"sonnet", "Sonnet"}, {"haiku", "Haiku"}}

var agentVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,39}$`)

func version(text string) *string {
	if !agentVersion.MatchString(text) {
		return nil
	}
	return &text
}

// Probe asks the machine's agents what they are, until ctx ends. findClaude and findAntigravity are nil for the real
// ones.
func Probe(ctx context.Context, home string, findClaude, findAntigravity func() (string, error)) []MachineAgent {
	if findClaude == nil {
		findClaude = func() (string, error) { return FindClaude(home) }
	}
	if findAntigravity == nil {
		findAntigravity = func() (string, error) { return FindAntigravity(home) }
	}
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	agents := make([]MachineAgent, 2)
	var both sync.WaitGroup
	both.Go(func() { agents[0] = probeClaude(ctx, findClaude) })
	both.Go(func() { agents[1] = probeAntigravity(ctx, home, findAntigravity) })
	both.Wait()
	return agents
}

func probeClaude(ctx context.Context, find func() (string, error)) MachineAgent {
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
	return agent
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
		models = append(models, AgentModel{id, name})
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
