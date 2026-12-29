//go:build mimasandbox

package sandbox

import "os"

// On: this is a sandbox build.
const On = true

// updateKey is the Ed25519 public key, base64, of the sandbox's throwaway key pair, set at link time
// (`-X github.com/Zansuken/mimamori-agent/internal/sandbox.updateKey=…`).
var updateKey string

// UpdateKey is the key a sandbox build's updates must be signed with, "" when the build was given none.
func UpdateKey() string { return updateKey }

// LogPath is where the daemon logs, "" for its usual place.
func LogPath() string { return os.Getenv(LogEnv) }
