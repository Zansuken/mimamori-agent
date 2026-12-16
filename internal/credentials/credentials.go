// Package credentials keeps the link between this machine and Mimamori: ~/.mimamori/credentials.json.
//
// Ironclad rule: the machine token stays secret. It is written to a file readable by its owner only, and never
// printed, logged, or sent anywhere but the Mimamori API it came from.
package credentials

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Credentials link this machine to a member of a team. `mima login` writes them.
type Credentials struct {
	API       string `json:"api"`
	Token     string `json:"token"`
	MachineID string `json:"machineId,omitempty"`
	Name      string `json:"name,omitempty"`
	Team      string `json:"team,omitempty"`
	// RunnerToken opens the machine's command channel (decision 0066), once `mima serve enable` asked for it. As secret
	// as Token, and never sent anywhere but the Mimamori API.
	RunnerToken string `json:"runnerToken,omitempty"`
}

// Dir is ~/.mimamori, given the home folder.
func Dir(home string) string { return filepath.Join(home, ".mimamori") }

// Path is where the credentials live, given the home folder.
func Path(home string) string { return filepath.Join(Dir(home), "credentials.json") }

// Load reads the machine's credentials. A machine never linked has none.
func Load(home string) (*Credentials, error) {
	raw, err := os.ReadFile(Path(home))
	if err != nil {
		return nil, err
	}
	var creds Credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, err
	}
	if creds.API == "" || creds.Token == "" {
		return nil, errors.New("incomplete credentials")
	}
	return &creds, nil
}

// Save writes the credentials in mode 0600, in a folder in mode 0700, replacing any earlier link.
func Save(home string, creds Credentials) error {
	dir := Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	// Written to a temporary file first, so a crash never leaves half a token behind.
	tmp, err := os.CreateTemp(dir, ".credentials-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}
