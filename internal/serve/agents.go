package serve

import "github.com/Zansuken/mimamori-agent/internal/drive"

// Agents is the daemon's report of the agents it can drive (MIM-77, decision 0079, packages/protocol RunnerAgents):
// after each hello, and on `agents-ask`.
type Agents struct {
	Type   string               `json:"type"`
	Agents []drive.MachineAgent `json:"agents"`
}

// NewAgents wraps a report for the channel.
func NewAgents(agents []drive.MachineAgent) Agents { return Agents{Type: "agents", Agents: agents} }
