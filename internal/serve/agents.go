package serve

import (
	"slices"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// Agents is the daemon's report of the agents it can drive (MIM-77, decision 0079, packages/protocol RunnerAgents):
// after each hello, and on `agents-ask`.
type Agents struct {
	Type   string               `json:"type"`
	Agents []drive.MachineAgent `json:"agents"`
}

// NewAgents wraps a report for the channel.
func NewAgents(agents []drive.MachineAgent) Agents { return Agents{Type: "agents", Agents: agents} }

// withHelpers says, on each agent, that this machine can't start helpers when it has no place for their socket (MIM-218).
// A machine that can says nothing, as one of an older `mima` does.
func withHelpers(agents []drive.MachineAgent, can bool) []drive.MachineAgent {
	if can {
		return agents
	}
	no := false
	out := make([]drive.MachineAgent, len(agents))
	for i, agent := range agents {
		agent.Helpers = &no
		out[i] = agent
	}
	return out
}

// withoutVersions is a report with no model's exact id, for a server that has not said it takes it (MIM-263): an older
// one refuses the field. A copy: the report it was given stays.
func withoutVersions(agents []drive.MachineAgent) []drive.MachineAgent {
	out := make([]drive.MachineAgent, len(agents))
	for i, agent := range agents {
		agent.Models = slices.Clone(agent.Models)
		for j := range agent.Models {
			agent.Models[j].Resolved = ""
		}
		out[i] = agent
	}
	return out
}
