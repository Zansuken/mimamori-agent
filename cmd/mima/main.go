// Command mima links a machine to Mimamori and runs as the coding tools' hook.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/browser"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/link"
	"github.com/Zansuken/mimamori-agent/internal/login"
	"github.com/Zansuken/mimamori-agent/internal/send"
)

// version is set at build time by GoReleaser.
var version = "dev"

// defaultAPI is Mimamori's production address. `--api` or MIMA_API point mima elsewhere (staging, local).
const defaultAPI = "https://mimamori.dev"

const maxHookInput = 1 << 20

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hook":
		hook()
	case "login":
		os.Exit(runLogin(os.Args[2:]))
	case "status":
		os.Exit(runStatus())
	case "version", "--version", "-v":
		fmt.Println("mima", version)
	case "install", "uninstall", "update":
		fmt.Fprintf(os.Stderr, "mima %s: not built yet\n", os.Args[1])
		os.Exit(1)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  mima login      link this machine to your Mimamori team (--api <url>, --name <name>)
  mima install    add the hooks to Claude Code and Cursor
  mima status     show the link and the hooks
  mima update     update mima
  mima version    print the version
  mima hook       run by the coding tools on each event (reads JSON on stdin)`)
}

func runLogin(args []string) int {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	api := flags.String("api", envOr("MIMA_API", defaultAPI), "Mimamori's address")
	name := flags.String("name", "", "this machine's name on the Machines page (default: its hostname)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima login: no home folder:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	stdin := bufio.NewReader(os.Stdin)
	err = login.Run(ctx, login.Options{
		API:      *api,
		Name:     *name,
		Home:     home,
		Hostname: os.Hostname,
		OS:       runtime.GOOS,
		Out:      os.Stdout,
		Open:     browser.Open,
		Confirm:  func(question string) bool { return confirm(stdin, os.Stdout, question) },
		Sleep:    time.Sleep,
		Client:   &http.Client{Timeout: 15 * time.Second},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima login:", err)
		return 1
	}
	return 0
}

func runStatus() int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima status: no home folder:", err)
		return 1
	}
	creds, err := credentials.Load(home)
	if err != nil {
		fmt.Println("Machine: not linked. Run mima login.")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch link.Check(ctx, &http.Client{}, *creds) {
	case link.Linked:
		fmt.Printf("Machine: linked as %q to %s (%s)\n", creds.Name, teamOr(creds.Team), creds.API)
		return 0
	case link.Unlinked:
		fmt.Printf("Machine: unlinked. It was revoked, or you left the team. Run mima login again.\n")
		return 1
	default:
		fmt.Printf("Machine: linked as %q, but %s can't be reached right now.\n", creds.Name, creds.API)
		return 1
	}
}

// confirm asks a yes-or-no question; anything but y or yes is a no.
func confirm(in *bufio.Reader, out io.Writer, question string) bool {
	_, _ = fmt.Fprintf(out, "%s [y/N] ", question)
	answer, _ := in.ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func teamOr(team string) string {
	if team == "" {
		return "your team"
	}
	return team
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
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	creds, err := credentials.Load(home)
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
