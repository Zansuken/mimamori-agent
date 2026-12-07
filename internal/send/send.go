// Package send delivers events to the Mimamori server.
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
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
)

// Timeout bounds how long the hook can hold the agent.
const Timeout = 800 * time.Millisecond

// Event posts one event to the server, as a batch of one (packages/protocol, EventBatch).
func Event(ctx context.Context, client *http.Client, creds credentials.Credentials, ev event.Event) error {
	body, err := json.Marshal(struct {
		Events []event.Event `json:"events"`
	}{[]event.Event{ev}})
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
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		return errors.New(res.Status)
	}
	return nil
}
