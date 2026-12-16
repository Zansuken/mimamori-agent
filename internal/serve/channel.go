// Package serve is `mima serve` (MIM-73, decision 0066): the background service a member enables on their machine so
// that Mimamori can drive its agents. It keeps one outbound WebSocket to the team's OrgRoom, opened with the runner
// token, and reconnects with backoff. It is a process of its own: `mima hook` never imports this package and never
// waits on it (CLAUDE.md, rule 2).
//
// Ironclad rule: the runner token stays secret. It lives in ~/.mimamori/credentials.json and goes only into the
// Authorization header of the channel's upgrade to the Mimamori API. It is never printed or logged.
package serve

// The channel's messages (packages/protocol, RunnerHello, RunnerPing, RunnerPong): rule 5, tested against
// testdata/contract/runner.
const (
	protocolVersion = 1
	// CloseRevoked is the close code of a socket whose runner token was revoked: the daemon deletes it and stops.
	CloseRevoked = 4003
	ping         = "ping"
	pong         = "pong"
)

// Hello is the daemon's first message on each connection: which mima it runs and on what. Nothing about folders.
type Hello struct {
	Type    string `json:"type"`
	V       int    `json:"v"`
	Version string `json:"version"`
	OS      string `json:"os"`
}

// NewHello is the hello of this mima, given its version and runtime.GOOS.
func NewHello(version, goos string) Hello {
	os := goos
	if os != "darwin" && os != "windows" {
		os = "linux"
	}
	return Hello{Type: "hello", V: protocolVersion, Version: version, OS: os}
}
