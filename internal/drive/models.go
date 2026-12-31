package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// The models each agent last said it offers (decision 0079). On a busy machine an agent may take longer than probeWait to
// say them: its list stands until it does, rather than leave its owner with none to pick.

// modelsKept is how long a list stands without its agent saying it again.
const modelsKept = 7 * 24 * time.Hour

// saidModels is one agent's list, and when it said it.
type saidModels struct {
	At     int64        `json:"at"`
	Models []AgentModel `json:"models"`
	// Version is the agent's own when it said them: an alias may stand for another model in another one (MIM-263).
	Version *string `json:"version,omitempty"`
}

// lastModels gives the agents that did not say their models the ones they last said, and keeps what the others said. An
// agent that is gone, or whose member signed out, has none left.
func lastModels(home string, agents []MachineAgent, now time.Time) {
	path := filepath.Join(credentials.Dir(home), "models.json")
	kept := map[string]saidModels{}
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &kept) != nil {
		kept = map[string]saidModels{}
	}
	next := map[string]saidModels{}
	for i := range agents {
		agent := &agents[i]
		signedOut := agent.SignedIn != nil && !*agent.SignedIn
		last, ok := kept[agent.Agent]
		switch {
		case signedOut:
		case !agent.unsaid:
			if len(agent.Models) > 0 {
				next[agent.Agent] = saidModels{At: now.UnixMilli(), Models: agent.Models, Version: agent.Version}
			}
		case ok && len(last.Models) > 0 && now.Sub(time.UnixMilli(last.At)) < modelsKept:
			next[agent.Agent] = last
			agent.Models = slices.Clone(last.Models)
			if last.Version == nil || agent.Version == nil || *last.Version != *agent.Version {
				for i := range agent.Models {
					agent.Models[i].Resolved = ""
				}
			}
		}
	}
	// Best effort: without it, the next slow probe says none, as before.
	if raw, err := json.Marshal(next); err == nil {
		_ = writeAtomic(credentials.Dir(home), path, raw)
	}
}
