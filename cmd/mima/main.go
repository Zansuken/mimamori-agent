// Command mima links a machine to Mimamori and runs as the coding tools' hook.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/send"
)

// version is set at build time by GoReleaser.
var version = "dev"

const maxHookInput = 1 << 20

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hook":
		hook()
	case "version", "--version", "-v":
		fmt.Println("mima", version)
	case "login", "install", "uninstall", "status", "update":
		fmt.Fprintf(os.Stderr, "mima %s: not built yet\n", os.Args[1])
		os.Exit(1)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  mima login      link this machine to your Mimamori account
  mima install    add the hooks to Claude Code (Cursor reads them too)
  mima status     show the link and the hooks
  mima update     update mima
  mima version    print the version
  mima hook       run by the coding tools on each event (reads JSON on stdin)`)
}

// hook never fails the agent: it prints nothing on stdout and always exits 0, even on a panic.
func hook() {
	defer func() { _ = recover() }()
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxHookInput))
	if err != nil {
		return
	}
	ev, ok, err := event.Map(raw, time.Now(), newID)
	if err != nil || !ok {
		return
	}
	creds, err := send.LoadCredentials()
	if err != nil {
		return
	}
	_ = send.Event(context.Background(), &http.Client{Timeout: send.Timeout}, *creds, ev)
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	return "evt_" + hex.EncodeToString(b)
}
