package login

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// machineTokenPattern is what Mimamori gives a machine: its prefix and 32 random bytes in base64url.
var machineTokenPattern = regexp.MustCompile(`^mima_[A-Za-z0-9_-]{40,64}$`)

// CloudName is how a Claude Code cloud environment shows on the Machines page.
const CloudName = "Claude cloud"

// FromToken links this machine with a token Mimamori already made, for a Claude Code cloud environment's setup script
// (spec MIM-10): there is nobody there to confirm a code in a browser. The token is saved and never printed.
func FromToken(home, api, token string, out io.Writer) error {
	token = strings.TrimSpace(token)
	if !machineTokenPattern.MatchString(token) {
		return errors.New("MIMA_TOKEN is missing or is not a Mimamori machine token")
	}
	api = strings.TrimRight(strings.TrimSpace(api), "/")
	if !strings.HasPrefix(api, "https://") && !strings.HasPrefix(api, "http://") {
		return errors.New("the API address must start with https://")
	}
	if err := credentials.Save(home, credentials.Credentials{API: api, Token: token, Name: CloudName}); err != nil {
		return fmt.Errorf("saving the link: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Linked to Mimamori as %s.\n", CloudName)
	return nil
}
