package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// What `mima setup` sends to POST /api/setup/run (decision 0092, packages/protocol setup.ts). The setup code goes in
// the body, never in the address. Before the answer a report holds the code and the step alone.

// report is one step.
type report struct {
	Code    string    `json:"code"`
	Step    string    `json:"step"`
	Machine *machine  `json:"machine,omitempty"`
	Tools   *[]string `json:"tools,omitempty"`
	Failed  string    `json:"failed,omitempty"`
}

// machine is what goes with a yes, and never before (decision 0019).
type machine struct {
	Name string `json:"name"`
	OS   string `json:"os"`
}

// question is what the server answers to `asking`.
type question struct {
	Team      string     `json:"team"`
	Account   string     `json:"account"`
	Tint      string     `json:"tint"`
	Teammates [2]*string `json:"teammates"`
}

// linked is what the server answers to a yes. The token is never printed.
type linked struct {
	Token   string `json:"token"`
	Machine struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"machine"`
	Team string `json:"team"`
}

// refusal is the server saying no, by its code.
type refusal struct {
	status int
	code   string
}

func (r refusal) Error() string {
	switch r.code {
	case "code-used":
		return "this command was already used"
	case "code-expired":
		return "this command is more than 15 minutes old"
	case "code-unknown":
		return "this command's code is not one this Mimamori made"
	case "team-locked":
		return "your team is paused: its trial or subscription ended. The owner can pay in Seats & billing"
	case "other-account":
		return "this command is from another account"
	}
	return fmt.Sprintf("Mimamori refused (HTTP %d)", r.status)
}

// spent: the code takes no other answer.
func (r refusal) spent() bool {
	return r.code == "code-used" || r.code == "code-expired" || r.code == "code-unknown"
}

// send posts one step. bearer is the machine token, after a yes only, or on a machine already linked.
func send(ctx context.Context, client *http.Client, api, bearer string, body report, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/api/setup/run", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// Go's own would name its version; nothing but the code and the step leaves before the answer.
	req.Header.Set("User-Agent", "mima")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach %s", api)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		var answer struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&answer)
		return refusal{status: res.StatusCode, code: answer.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(out); err != nil {
		return fmt.Errorf("%s did not answer as Mimamori does", api)
	}
	return nil
}
