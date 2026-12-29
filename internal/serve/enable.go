package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/sandbox"
)

// EnableOptions are what `mima serve enable` and `mima serve disable` need.
type EnableOptions struct {
	Home    string
	Client  *http.Client
	Service Service
	Out     io.Writer
}

// Enable is `mima serve enable`: it exchanges the machine token for a runner token, keeps it beside it, then installs
// and starts the service. Run again, it replaces the token (the server closes the old one's channel) and restarts it.
func Enable(ctx context.Context, opts EnableOptions) error {
	// A sandbox build asks for no runner token either: the sandbox wrote the throwaway machine's (decision 0128).
	if sandboxed {
		return sandbox.ErrNoService
	}
	creds, err := credentials.Load(opts.Home)
	if err != nil {
		return errors.New("this machine isn't linked to Mimamori: run mima login first")
	}
	token, err := requestRunnerToken(ctx, opts.Client, *creds)
	if err != nil {
		return err
	}
	creds.RunnerToken = token
	if err := credentials.Save(opts.Home, *creds); err != nil {
		return err
	}
	if err := opts.Service.Install(ctx); err != nil {
		return fmt.Errorf("could not start the background service: %w", err)
	}
	name := creds.Name
	if name == "" {
		name = "this machine"
	}
	say(opts.Out, "Driving is on for %s. Mimamori can now start and steer agents here, for you only.\n", name)
	say(opts.Out, "Turn it off with mima serve disable, or on the Machines page.\n")
	return nil
}

// Disable is `mima serve disable`: it stops and removes the service, then deletes the runner token here. The server's
// copy is useless without a daemon; the Machines page turns it off there.
func Disable(ctx context.Context, opts EnableOptions) error {
	if sandboxed {
		return sandbox.ErrNoService
	}
	creds, _ := credentials.Load(opts.Home)
	installed := opts.Service.Installed()
	if err := opts.Service.Uninstall(ctx); err != nil {
		return fmt.Errorf("could not remove the background service: %w", err)
	}
	if creds != nil && creds.RunnerToken != "" {
		creds.RunnerToken = ""
		if err := credentials.Save(opts.Home, *creds); err != nil {
			return err
		}
	} else if !installed {
		say(opts.Out, "Driving was not on for this machine.\n")
		return nil
	}
	say(opts.Out, "Driving is off: the background service is removed. Your agents' activity still shows in Mimamori.\n")
	return nil
}

// requestRunnerToken is POST /api/machines/runner with the machine token.
func requestRunnerToken(ctx context.Context, client *http.Client, creds credentials.Credentials) (string, error) {
	url := strings.TrimRight(creds.API, "/") + "/api/machines/runner"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("could not reach Mimamori: check the connection and try again")
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Token string `json:"token"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusCreated && strings.HasPrefix(body.Token, "mimr_"):
		return body.Token, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return "", errors.New("this machine's link was revoked: run mima login, then mima serve enable")
	case body.Error == "cloud-machine":
		return "", errors.New("a Claude Code cloud environment can't be driven: run this on your own machine")
	case body.Error == "team-locked":
		return "", errors.New("your team is paused: its trial or subscription ended. The owner can pay in Seats & billing")
	}
	return "", fmt.Errorf("unexpected answer from Mimamori (%d): try again in a moment", resp.StatusCode)
}

func say(out io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
