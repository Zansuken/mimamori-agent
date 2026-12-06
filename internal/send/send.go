// Package send delivers an event to the Mimamori server.
//
// The agent waits for the hook to finish before it goes on, so sending never takes long:
// a short timeout, and any failure is dropped silently. The token is never printed or logged.
package send

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/event"
)

// Timeout bounds how long the hook can hold the agent.
const Timeout = 800 * time.Millisecond

// Credentials link this machine to a member of an organization. `mima login` writes them.
type Credentials struct {
	API   string `json:"api"`
	Token string `json:"token"`
}

// CredentialsPath is where `mima login` keeps the machine token, readable by its owner only.
func CredentialsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".mimamori", "credentials.json"), nil
}

// LoadCredentials reads the machine's credentials. A machine never linked has none.
func LoadCredentials() (*Credentials, error) {
	path, err := CredentialsPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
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

// Event posts one event to the server.
func Event(ctx context.Context, client *http.Client, creds Credentials, ev event.Event) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return errors.New(res.Status)
	}
	return nil
}
