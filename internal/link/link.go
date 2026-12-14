// Package link checks that this machine's link to Mimamori still works, for `mima status`.
//
// It posts an empty batch to the events endpoint: the machine token can only send events (decision 0007), so the check
// reads nothing about the team.
package link

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

// State is what the server says about the machine token.
type State int

const (
	// Linked: the server accepts the token.
	Linked State = iota
	// Unlinked: the server refuses it: the machine was revoked, or its member left the team.
	Unlinked
	// Unreachable: no answer, or an answer that says nothing about the token.
	Unreachable
)

func (s State) String() string {
	return [...]string{"linked", "unlinked", "unreachable"}[s]
}

// Check posts an empty batch with the machine token and the count of declared folders (MIM-38: never a path). When the
// server accepts it, scope is the team's choices as its answer says, nil if it did not say.
func Check(ctx context.Context, client *http.Client, creds credentials.Credentials, folders int) (State, *state.Scope) {
	body, _ := json.Marshal(map[string]any{"events": []any{}, "folders": folders})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/events", bytes.NewReader(body))
	if err != nil {
		return Unreachable, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return Unreachable, nil
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusAccepted:
		var reply struct {
			Scope *state.Scope `json:"scope"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply)
		return Linked, reply.Scope
	case http.StatusUnauthorized:
		return Unlinked, nil
	default:
		return Unreachable, nil
	}
}
