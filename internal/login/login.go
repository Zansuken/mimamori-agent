// Package login links this machine to a Mimamori team: `mima login`, through the OAuth device flow (RFC 8628).
//
// It sends the machine's name and OS code once (decision 0019), never anything else about the machine. The machine
// token it receives is saved by package credentials and never printed.
package login

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/link"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

// ClientID is the only client Mimamori's device flow accepts.
const ClientID = "mima"

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

const maxNameLength = 64

// Options are what `mima login` runs with. Tests replace the machine's and the person's side.
type Options struct {
	API      string // e.g. https://mimamori.dev
	Name     string // --name; empty means the short hostname
	Home     string
	Hostname func() (string, error)
	OS       string // runtime.GOOS
	Out      io.Writer
	Open     func(url string) error // opens the browser; a failure only means the person opens it themselves
	Confirm  func(question string) bool
	Sleep    func(time.Duration)
	Client   *http.Client
}

type deviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
}

// Run links the machine: code, approval in the browser, device access token, machine token.
func Run(ctx context.Context, opts Options) error {
	api := strings.TrimRight(opts.API, "/")
	if existing, err := credentials.Load(opts.Home); err == nil {
		question := fmt.Sprintf("This machine is already linked as %q to %s. Link it again?", existing.Name, teamOr(existing.Team))
		if !opts.Confirm(question) {
			say(opts.Out, "Nothing changed.\n")
			return nil
		}
		say(opts.Out, "The previous link stays on the Machines page until someone revokes it there.\n")
	}
	host, _ := opts.Hostname()
	name := MachineName(opts.Name, host)

	var code deviceCode
	if status, err := post(ctx, opts.Client, api+"/api/auth/device/code", "", map[string]string{"client_id": ClientID}, &code); err != nil || status != http.StatusOK {
		return unreachable(api, err)
	}
	say(opts.Out, "Open this page to link this machine:\n  %s\n", code.VerificationURIComplete)
	say(opts.Out, "Your code: %s. Check that the page shows the same one.\n", code.UserCode)
	_ = opts.Open(code.VerificationURIComplete)

	accessToken, err := poll(ctx, opts, api, code)
	if err != nil {
		return err
	}

	var linked struct {
		Token   string `json:"token"`
		Machine struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"machine"`
		Team string `json:"team"`
	}
	status, err := post(ctx, opts.Client, api+"/api/machines", accessToken, map[string]string{"name": name, "os": opts.OS}, &linked)
	switch {
	case err != nil:
		return unreachable(api, err)
	case status == http.StatusForbidden:
		return errors.New("your Mimamori account has no team yet: join one, then run mima login again")
	case status != http.StatusCreated || linked.Token == "":
		return fmt.Errorf("the Mimamori server refused to link this machine (HTTP %d)", status)
	}
	creds := credentials.Credentials{API: api, Token: linked.Token, MachineID: linked.Machine.ID, Name: linked.Machine.Name, Team: linked.Team}
	if err := credentials.Save(opts.Home, creds); err != nil {
		return fmt.Errorf("could not save the link in %s: %w", credentials.Path(opts.Home), err)
	}
	say(opts.Out, "Linked as %q to %s. Next: mima install.\n", creds.Name, teamOr(creds.Team))
	FoldersHint(ctx, opts.Client, opts.Home, opts.Out, creds)
	return nil
}

// FoldersHint asks the server for the team's choices, and says how to declare folders when the team sends only
// declared ones and this machine has none (MIM-38): without one, it sends nothing.
func FoldersHint(ctx context.Context, client *http.Client, home string, out io.Writer, creds credentials.Credentials) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	declared := len(folders.Load(home))
	linked, scope := link.Check(ctx, client, creds, declared)
	if linked != link.Linked || scope == nil {
		return
	}
	st := state.Load(home)
	st.Scope = scope
	_ = state.Save(home, st)
	if st.DeclaredOnly() && declared == 0 {
		say(out, "%s sends only the folders you declare: until you add one, this machine sends nothing.\n", teamOr(creds.Team))
		say(out, "Add each folder whose projects belong to the team: mima scope add <folder>\n")
	}
}

// poll waits for the person's decision, at the interval the server asks for, until the code expires.
func poll(ctx context.Context, opts Options, api string, code deviceCode) (string, error) {
	interval := time.Duration(max(code.Interval, 1)) * time.Second
	deadline := time.Now().Add(time.Duration(max(code.ExpiresIn, 60)) * time.Second)
	body := map[string]string{"grant_type": deviceGrant, "device_code": code.DeviceCode, "client_id": ClientID}
	for time.Now().Before(deadline) {
		opts.Sleep(interval)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var answer struct {
			AccessToken string `json:"access_token"`
			Error       string `json:"error"`
		}
		status, err := post(ctx, opts.Client, api+"/api/auth/device/token", "", body, &answer)
		if err != nil {
			continue // a network blip: try again at the next interval
		}
		if status == http.StatusOK && answer.AccessToken != "" {
			return answer.AccessToken, nil
		}
		switch answer.Error {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "access_denied":
			return "", errors.New("linking was cancelled in the browser")
		case "expired_token":
			return "", errors.New("the code expired: run mima login again")
		default:
			return "", fmt.Errorf("the Mimamori server refused the code (%s): run mima login again", answer.Error)
		}
	}
	return "", errors.New("the code expired: run mima login again")
}

func post(ctx context.Context, client *http.Client, url, bearer string, body, out any) (int, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(out)
	return res.StatusCode, nil
}

// MachineName is the name given with --name, or the hostname before its first dot (decision 0019).
func MachineName(given, host string) string {
	name := strings.TrimSpace(given)
	if name == "" {
		name, _, _ = strings.Cut(strings.TrimSpace(host), ".")
	}
	if name == "" {
		name = "computer"
	}
	for utf8.RuneCountInString(name) > maxNameLength {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// say writes to the terminal; a terminal that cannot be written to changes nothing.
func say(out io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(out, format, args...)
}

func teamOr(team string) string {
	if team == "" {
		return "your team"
	}
	return team
}

func unreachable(api string, err error) error {
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", api, err)
	}
	return fmt.Errorf("%s did not answer as Mimamori does: check the address", api)
}
