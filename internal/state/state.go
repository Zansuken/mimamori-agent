// Package state keeps what `mima flush` learns while sending: ~/.mimamori/state.json. `mima status` reads the last
// send, and `mima hook` stops queueing once the server has said the machine is unlinked.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// Send is the last attempt to send a batch. Result is a code (decision 0018): accepted, invalid, unlinked, unreachable.
type Send struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"`
	Events int       `json:"events"`
}

// State is the content of state.json.
type State struct {
	LastSend *Send `json:"lastSend,omitempty"`
	// UnlinkedMachine is the machine id the server refused (401). A new `mima login` brings a new id, which clears it.
	UnlinkedMachine *string `json:"unlinkedMachine,omitempty"`
	// Chat: the server said the member's agents' chat may be sent (decision 0027). Off until it says so.
	Chat bool `json:"chat,omitempty"`
	// Scope is what the team's agents may send (decision 0042), as the server last said. Nil until it says so.
	Scope *Scope `json:"scope,omitempty"`
	// MinVersion is the oldest mima the server wants, as it last said (MIM-51). Below it, flush updates mima at once.
	MinVersion string `json:"minVersion,omitempty"`
	// LatestVersion is the latest mima release, as the server last said (MIM-68). Below it, flush updates mima at once,
	// then retries no more than every 10 minutes. Empty when the server did not know it.
	LatestVersion string `json:"latestVersion,omitempty"`
	// Update is the last self-update attempt (MIM-51). Nil until the first one.
	Update *Update `json:"update,omitempty"`
	// Plugins is the last time mima brought its installed plugins up to date with itself (MIM-52). Nil until then.
	Plugins *Plugins `json:"plugins,omitempty"`
}

// Plugins is a refresh of the installed plugins for one mima version.
type Plugins struct {
	// Version is the mima that checked its plugins.
	Version string    `json:"version"`
	At      time.Time `json:"at"`
	// Refreshed names the tools whose plugin was updated; empty when all matched.
	Refreshed []string `json:"refreshed,omitempty"`
	// Error is why the refresh failed; "running" while one runs.
	Error string `json:"error,omitempty"`
}

// Update is the last time mima looked for a new release of itself, and what came of it.
type Update struct {
	CheckedAt time.Time `json:"checkedAt"`
	// From and To: the versions before and after, To being the latest release found.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Updated: this attempt replaced the binary.
	Updated bool `json:"updated,omitempty"`
	// Error is why the attempt failed; empty when it did not.
	Error string `json:"error,omitempty"`
}

// Scope is the team's choice of what its agents send (decision 0042). Activity is always on; the owner sets Usage and
// Chat, and Chat also needs the member to share (State.Chat).
type Scope struct {
	Activity bool `json:"activity"`
	Usage    bool `json:"usage"`
	Chat     bool `json:"chat"`
	// Folders is what a machine with no folder declared sends (MIM-38, decision 0050): "all", or "declared" when the
	// team wants only declared folders, so such a machine sends nothing. Empty from a server older than MIM-38: "all".
	Folders string `json:"folders,omitempty"`
}

// Path is where the state lives, given the home folder.
func Path(home string) string { return filepath.Join(credentials.Dir(home), "state.json") }

// Load reads the state. A missing or broken file is an empty state.
func Load(home string) State {
	var s State
	if raw, err := os.ReadFile(Path(home)); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// Save writes the state through a temporary file, so a reader never sees half of it.
func Save(home string, s State) error {
	dir := credentials.Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}

// UsageAllowed tells whether usage (model, token counts) may be sent: only once the server said the team's Usage is on.
func (s State) UsageAllowed() bool { return s.Scope != nil && s.Scope.Usage }

// DeclaredOnly tells whether the team wants only declared folders (decision 0050): a machine with none sends nothing.
func (s State) DeclaredOnly() bool { return s.Scope != nil && s.Scope.Folders == "declared" }

// Unlinked tells whether the server refused these credentials' machine.
func (s State) Unlinked(creds credentials.Credentials) bool {
	return s.UnlinkedMachine != nil && *s.UnlinkedMachine == creds.MachineID
}
