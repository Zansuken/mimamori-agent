// Package send posts batches of events to the Mimamori server, for `mima flush`. The hook never calls it: sending
// happens in the background (CLAUDE.md, rule 2). The token is never printed or logged.
package send

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/state"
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

// Version is the running mima's version, sent with each batch (MIM-51, decision 0051). main sets it; empty sends none.
var Version string

// Reply is what an accepted batch's answer says besides the counts.
type Reply struct {
	// Chat: the member's agents' chat may be sent (decision 0027). Nil when the answer did not say.
	Chat *bool `json:"chat"`
	// Scope: what the team's agents may send (decision 0042). Nil when the answer did not say.
	Scope *state.Scope `json:"scope"`
	// Agent: what the server says about mima's versions (MIM-51). Nil from a server older than MIM-51.
	Agent *Agent `json:"agent"`
}

// Agent is the server's word on mima's versions: a mima below MinVersion or LatestVersion updates itself at once.
type Agent struct {
	MinVersion string `json:"minVersion"`
	// LatestVersion is the latest published release (MIM-68). Empty when the server could not read it.
	LatestVersion string `json:"latestVersion"`
}

// Batch posts events in one request (packages/protocol, EventBatch), with the count of the machine's declared folders.
func Batch(ctx context.Context, client *http.Client, creds credentials.Credentials, events []event.Event, folders int) Result {
	result, _ := BatchReply(ctx, client, creds, events, folders)
	return result
}

// BatchReply is Batch, with what the server's answer says when it accepts the batch. folders is how many folders the
// machine declared (MIM-38, decision 0050): only the count, never a path. 0 means none: every folder sends, unless the
// team wants declared folders.
func BatchReply(ctx context.Context, client *http.Client, creds credentials.Credentials, events []event.Event, folders int) (Result, Reply) {
	if events == nil {
		events = []event.Event{}
	}
	body, err := json.Marshal(struct {
		Events  []event.Event `json:"events"`
		Folders int           `json:"folders"`
		Version string        `json:"version,omitempty"`
	}{events, folders, Version})
	if err != nil {
		return Invalid, Reply{}
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/events", bytes.NewReader(body))
	if err != nil {
		return Invalid, Reply{}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return Retry, Reply{}
	}
	defer func() { _ = res.Body.Close() }()
	result := Of(res.StatusCode)
	var reply Reply
	if result == Accepted {
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply)
	}
	return result, reply
}

// Of reads an answer's status code.
func Of(status int) Result {
	switch {
	case status >= 200 && status < 300:
		return Accepted
	case status == http.StatusUnauthorized:
		return Unlinked
	case status == http.StatusTooManyRequests, status == http.StatusRequestTimeout, status >= 500:
		return Retry
	default:
		return Invalid
	}
}
