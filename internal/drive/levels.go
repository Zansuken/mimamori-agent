package drive

import (
	"regexp"
	"slices"
)

// How hard an agent thinks (MIM-153, decision 0109): the levels a machine says each model takes, and the one a turn
// runs at. A level is a short word of the agent's, so that it is never read as anything else on a command line.

// MaxLevels is the most levels a model reports (packages/protocol agents.ts).
const MaxLevels = 10

var levelName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,19}$`)

// ValidLevel says whether s names a level. "default" is none: it is left out.
func ValidLevel(s string) bool { return s != "default" && levelName.MatchString(s) }

// levelsNamed keeps of what an agent names the levels Mimamori takes, in its order; nil for none.
func levelsNamed(names ...string) []string {
	var levels []string
	for _, name := range names {
		if ValidLevel(name) && !slices.Contains(levels, name) && len(levels) < MaxLevels {
			levels = append(levels, name)
		}
	}
	return levels
}

// Turns are the starts and messages that run at one thinking level: "" leaves the agent its own, and asks it nothing.
// rules are the team's that came with them (rules.go), nil for none, and helpers says their agent may ask for some
// (helpers.go).
type Turns struct {
	m       *Manager
	level   string
	rules   *Rules
	helpers bool
	files   []File
	agent   string
	// switching says the change of agent is the switch at a usage limit (switch.go).
	switching bool
	// noted is what the command said of the member's notes (memory.go).
	noted Noted
}

// At is the manager's starts and messages at a level.
func (m *Manager) At(level string) Turns { return Turns{m: m, level: level} }

// Switching is the same, for the switch at a usage limit that the room decided (MIM-246, decision 0115).
func (t Turns) Switching(on bool) Turns {
	t.switching = on
	return t
}

// To is the same, for a message its owner sends to another agent (decision 0131): "" keeps the thread's.
func (t Turns) To(agent string) Turns {
	t.agent = agent
	return t
}

// With is the same, for a message that brings these files (decision 0119).
func (t Turns) With(files []File) Turns {
	t.files = files
	return t
}
