// Package send posts batches of events to the Mimamori server, for `mima flush`. The hook never calls it: sending
// happens in the background (CLAUDE.md, rule 2). The token is never printed or logged.
package send

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
)

// RequestTimeout bounds one request of `mima flush`.
const RequestTimeout = 10 * time.Second

// Result is what the server's answer means for the batch.
type Result int

const (
	// Accepted: the server took the batch.
	Accepted Result = iota
	// Invalid: the server refused the batch itself (400, 413…). Sending it again cannot help: it is dropped.
	Invalid
	// Unlinked: the server refused the machine token (401). The machine was revoked or its member left the team.
	Unlinked
	// Retry: no answer, or an answer that says to wait (5xx, 429, 408). The batch is kept and sent again.
	Retry
)

// Code is the result as stored in state.json (decision 0018).
func (r Result) Code() string {
	return [...]string{"accepted", "invalid", "unlinked", "unreachable"}[r]
}

func (r Result) String() string { return r.Code() }

// Batch posts events in one request (packages/protocol, EventBatch).
func Batch(ctx context.Context, client *http.Client, creds credentials.Credentials, events []event.Event) Result {
	if events == nil {
		events = []event.Event{}
	}
	body, err := json.Marshal(struct {
		Events []event.Event `json:"events"`
	}{events})
	if err != nil {
		return Invalid
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/events", bytes.NewReader(body))
	if err != nil {
		return Invalid
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return Retry
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return Accepted
	case res.StatusCode == http.StatusUnauthorized:
		return Unlinked
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode == http.StatusRequestTimeout, res.StatusCode >= 500:
		return Retry
	default:
		return Invalid
	}
}
