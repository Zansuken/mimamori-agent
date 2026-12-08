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

// Unlinked tells whether the server refused these credentials' machine.
func (s State) Unlinked(creds credentials.Credentials) bool {
	return s.UnlinkedMachine != nil && *s.UnlinkedMachine == creds.MachineID
}
