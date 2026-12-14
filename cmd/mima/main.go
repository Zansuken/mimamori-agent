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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/browser"
	"github.com/Zansuken/mimamori-agent/internal/detach"
	"github.com/Zansuken/mimamori-agent/internal/flush"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/hook"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/login"
	"github.com/Zansuken/mimamori-agent/internal/status"
)

// version is set at build time by GoReleaser.
var version = "dev"

// defaultAPI is Mimamori's production address. `--api` or MIMA_API point mima elsewhere (staging, local).
const defaultAPI = "https://mimamori.dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hook":
		runHook(os.Args[2:])
	case "flush":
		runFlush()
	case "login":
		os.Exit(runLogin(os.Args[2:]))
	case "install":
		os.Exit(runInstall(os.Args[2:], install.Install))
	case "uninstall":
		os.Exit(runInstall(os.Args[2:], install.Uninstall))
	case "status":
		os.Exit(runStatus())
	case "scope":
		os.Exit(runScope(os.Args[2:]))
	case "version", "--version", "-v":
		fmt.Println("mima", version)
	case "update":
		fmt.Fprintln(os.Stderr, "mima update: not built yet")
		os.Exit(1)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  mima login      link this machine to your Mimamori team (--api <url>, --name <name>, --token-from-env)
  mima install    add Mimamori's plugin to Claude Code and Cursor (--yes: don't ask)
  mima uninstall  remove Mimamori's plugin from them (--yes: don't ask)
  mima status     show the link, the plugins and the last send
  mima scope      choose the folders whose agents send (add, remove, list)
  mima update     update mima (not built yet)
  mima version    print the version
  mima hook       run by the plugins on each event (--via claude|cursor, JSON on stdin)
  mima flush      started by the hook: sends the queued events, then exits`)
}

func runLogin(args []string) int {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	api := flags.String("api", envOr("MIMA_API", defaultAPI), "Mimamori's address")
	name := flags.String("name", "", "this machine's name on the Machines page (default: its hostname)")
	fromEnv := flags.Bool("token-from-env", false, "link with the token in MIMA_TOKEN, for a Claude Code cloud environment")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima login: no home folder:", err)
		return 1
	}
	if *fromEnv {
		if err := login.FromToken(home, *api, os.Getenv("MIMA_TOKEN"), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "mima login:", err)
			return 1
		}
		return 0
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

// runInstall runs mima install or mima uninstall: both list their changes and ask first, unless --yes.
func runInstall(args []string, run func(context.Context, install.Options) error) int {
	name := "mima " + os.Args[1]
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	yes := flags.Bool("yes", false, "don't ask before changing anything")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	opts, err := installOptions()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		return 1
	}
	opts.Yes = *yes
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, opts); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		return 1
	}
	return 0
}

func installOptions() (install.Options, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return install.Options{}, fmt.Errorf("no home folder: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return install.Options{}, err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	stdin := bufio.NewReader(os.Stdin)
	return install.Options{
		Home:     home,
		Exe:      exe,
		GOOS:     runtime.GOOS,
		Getenv:   os.Getenv,
		LookPath: exec.LookPath,
		Run: func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = dir
			return cmd.CombinedOutput()
		},
		Out:        os.Stdout,
		Confirm:    func(question string) bool { return confirm(stdin, os.Stdout, question) },
		Now:        time.Now,
		EditorApps: install.EditorApps(home, runtime.GOOS),
	}, nil
}

func runStatus() int {
	opts, err := installOptions()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima status:", err)
		return 1
	}
	return status.Run(context.Background(), status.Options{
		Home:    opts.Home,
		Client:  &http.Client{},
		Install: opts,
		Now:     time.Now,
		Out:     os.Stdout,
		Cloud:   os.Getenv("CLAUDE_CODE_REMOTE_SESSION_ID") != "",
	})
}

// runScope is `mima scope`: the folders whose agents send (MIM-38). They never leave this machine.
func runScope(args []string) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima scope: no home folder:", err)
		return 1
	}
	return folders.Command(context.Background(), folders.Options{Home: home, Args: args, Out: os.Stdout, Client: &http.Client{}})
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

// runHook never fails the agent: it never touches the network, prints nothing on stdout for Claude Code and {} for
// Cursor, and always exits 0 (internal/hook).
func runHook(args []string) {
	via := ""
	for i, arg := range args {
		switch {
		case arg == "--via" && i+1 < len(args):
			via = args[i+1]
		case strings.HasPrefix(arg, "--via="):
			via = strings.TrimPrefix(arg, "--via=")
		}
	}
	home, _ := os.UserHomeDir()
	hook.Run(hook.Options{
		Via:    via,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Home:   home,
		Now:    time.Now,
		NewID:  newID,
		// A Claude Code cloud session names itself here (spec MIM-10).
		RemoteSession: os.Getenv("CLAUDE_CODE_REMOTE_SESSION_ID"),
		StartSender: func() error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			return detach.Start(exe, "flush")
		},
	})
}

// runFlush sends what the hooks queued, then exits. The hook starts it in the background; it prints nothing.
func runFlush() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	_ = flush.Run(ctx, flush.Options{Home: home, Client: &http.Client{}, Clock: flush.RealClock{}})
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	return "evt_" + hex.EncodeToString(b)
}
