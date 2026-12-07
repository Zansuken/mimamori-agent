// Package link checks that this machine's link to Mimamori still works, for `mima status`.
//
// It posts an empty batch to the events endpoint: the machine token can only send events (decision 0007), so the check
// reads nothing about the team.
package link

import (
	"bytes"
	"context"
	"net/http"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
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

// Check posts an empty batch with the machine token.
func Check(ctx context.Context, client *http.Client, creds credentials.Credentials) State {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/events", bytes.NewReader([]byte(`{"events":[]}`)))
	if err != nil {
		return Unreachable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return Unreachable
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusAccepted:
		return Linked
	case http.StatusUnauthorized:
		return Unlinked
	default:
		return Unreachable
	}
}
