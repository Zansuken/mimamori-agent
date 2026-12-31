// Command mima links a machine to Mimamori and runs as the coding tools' hook.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/browser"
	"github.com/Zansuken/mimamori-agent/internal/cmdline"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/detach"
	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/flush"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/hook"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/login"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
	"github.com/Zansuken/mimamori-agent/internal/sandbox"
	"github.com/Zansuken/mimamori-agent/internal/send"
	"github.com/Zansuken/mimamori-agent/internal/serve"
	"github.com/Zansuken/mimamori-agent/internal/setup"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/status"
	"github.com/Zansuken/mimamori-agent/internal/tty"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// version is set at build time by GoReleaser.
var version = "dev"

// defaultAPI is Mimamori's production address. `--api` or MIMA_API point mima elsewhere (staging, local).
const defaultAPI = "https://mimamori.dev"

func main() {
	send.Version = version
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
	case "setup":
		if sandbox.On {
			// Its first answer turns driving on, as `mima serve enable` does (decision 0128).
			fmt.Fprintln(os.Stderr, "mima setup:", sandbox.ErrNoService)
			os.Exit(1)
		}
		os.Exit(runSetup(os.Args[2:]))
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
		os.Exit(runUpdate())
	case "grok-gate":
		os.Exit(drive.GrokGate(os.Getenv(drive.GrokGateEnv), os.Stdin, os.Stdout))
	case "agy-gate":
		os.Exit(drive.AntigravityGate(os.Getenv(drive.AntigravityGateEnv), strings.Join(os.Args[2:], " "), os.Stdin, os.Stdout))
	case "closed-gate":
		os.Exit(drive.ClosedGate(strings.Join(os.Args[2:], " "), os.Stdin, os.Stdout, os.Stderr))
	case "helpers":
		os.Exit(drive.HelperTools(version, strings.Join(os.Args[2:], " "), os.Getenv(drive.HelpersSocketEnv), os.Getenv(drive.HelpersKeyEnv), os.Stdin, os.Stdout))
	case "serve":
		os.Exit(runServe(os.Args[2:]))
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  mima setup      link, hooks and driving in one question (the command of your Welcome page)
  mima login      link this machine to your Mimamori team (--api <url>, --name <name>, --token-from-env)
  mima install    add Mimamori's plugin to Claude Code and Cursor (--yes: don't ask)
  mima uninstall  remove Mimamori's plugin from them (--yes: don't ask)
  mima status     show the link, the plugins and the last send
  mima scope      choose the folders whose agents send (add, remove, list)
  mima serve      let Mimamori start and steer your agents on this machine (enable, disable)
  mima update     update mima to its latest release now (it also updates itself when one comes out)
  mima version    print the version
  mima hook       run by the plugins on each event (--via claude|cursor|codex|gemini|antigravity|opencode, JSON on stdin)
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

// runSetup is `mima setup` (MIM-107), which the install scripts start with the Welcome page's code in MIMA_CODE. The
// code is never an argument, which other users of the machine could list, and leaves the environment before anything is
// started, so no other program gets it.
func runSetup(args []string) int {
	flags := flag.NewFlagSet("mima setup", flag.ContinueOnError)
	api := flags.String("api", envOr("MIMA_API", defaultAPI), "Mimamori's address")
	supported := flags.Bool("supported", false, "exit at once: tells the install scripts this mima has setup")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *supported {
		return 0
	}
	code := os.Getenv("MIMA_CODE")
	_ = os.Unsetenv("MIMA_CODE")

	opts, err := installOptions()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima setup:", err)
		return 1
	}
	service, err := serveOptions(opts.Home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima setup:", err)
		return 1
	}
	// A closed terminal is a no, like Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err = setup.Run(ctx, setup.Options{
		API:      *api,
		Code:     code,
		Home:     opts.Home,
		OS:       runtime.GOOS,
		Hostname: os.Hostname,
		Getenv:   os.Getenv,
		Out:      os.Stdout,
		Client:   &http.Client{Timeout: 15 * time.Second},
		Open: func() (setup.Terminal, error) {
			// Never a typed nil: the caller tells "no terminal" by the error.
			term, err := tty.Open()
			if err != nil {
				return nil, err
			}
			return term, nil
		},
		Browser: setup.BrowserLogin(login.Options{
			API:      *api,
			Home:     opts.Home,
			Hostname: os.Hostname,
			OS:       runtime.GOOS,
			Out:      os.Stdout,
			Open:     browser.Open,
			Sleep:    time.Sleep,
			Client:   &http.Client{Timeout: 15 * time.Second},
		}),
		Install: opts,
		Serve:   service,
		Timing:  setup.DefaultTiming,
	})
	switch {
	case errors.Is(err, setup.ErrFailed):
		return 1
	case err != nil:
		fmt.Fprintln(os.Stderr, "mima setup:", err)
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
			// `claude` and the editor's command may be npm's scripts.
			cmdline.PathOnly(cmd)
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
		Version: version,
		Auto:    autoUpdate(),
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

// runHook never fails the agent: it never touches the network, prints nothing on stdout for Claude Code and Codex and
// {} for Cursor and Gemini CLI, and always exits 0 (internal/hook).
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
		// A Claude Code cloud session, whose chat comes from its hooks (MIM-58).
		Remote: os.Getenv("CLAUDE_CODE_REMOTE") != "",
		// An Antigravity turn driven from Mimamori (MIM-77).
		Thread: os.Getenv("MIMAMORI_THREAD"),
		// A Claude Code turn driven from Mimamori.
		Driven: os.Getenv("MIMAMORI_DRIVEN"),
		// The session of a Claude Code thread that went back (MIM-138).
		Own: os.Getenv("MIMAMORI_SESSION"),
		// The line that checks a driven Antigravity turn's gate (MIM-189).
		Check: drive.AntigravityCheck(os.Getenv(drive.AntigravityGateEnv)),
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
	opts := flush.Options{Home: home, Client: &http.Client{}, Clock: flush.RealClock{}, Current: version}
	if os.Getenv("CLAUDE_CODE_REMOTE") != "" {
		// A cloud session's environment snapshot keeps the mima it was built with (MIM-59, decision 0060).
		opts.UpdateEvery = update.CloudCheckEvery
	}
	if autoUpdate() {
		opts.Update = func(ctx context.Context) (update.Result, error) {
			uo, err := updateOptions()
			if err != nil {
				return update.Result{From: version}, err
			}
			return update.Run(ctx, uo)
		}
	}
	if _, release := update.ParseVersion(version); release {
		// The plugins already installed follow this mima, once per version (MIM-52).
		opts.Refresh = func(ctx context.Context) ([]string, error) {
			o, err := installOptions()
			if err != nil {
				return nil, err
			}
			o.Out, o.Yes = io.Discard, true
			return install.Refresh(ctx, o)
		}
	}
	_ = flush.Run(ctx, opts)
}

// autoUpdate tells whether flush may update mima by itself (MIM-51): a release build, unless MIMA_NO_AUTO_UPDATE is set.
func autoUpdate() bool {
	_, release := update.ParseVersion(version)
	return release && os.Getenv("MIMA_NO_AUTO_UPDATE") == ""
}

func updateOptions() (update.Options, error) {
	exe, err := executable()
	if err != nil {
		return update.Options{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return update.Options{}, err
	}
	return update.Options{
		Home: home, Current: version, Exe: exe, OS: runtime.GOOS, Arch: runtime.GOARCH,
		// MIMA_RELEASES points at another releases page, for a test: what it serves must still carry Mimamori's signature.
		Releases: os.Getenv("MIMA_RELEASES"),
		Mirror:   releasesMirror(),
		Client:   &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// releasesMirror is Mimamori's copy of the releases page, at the API this machine is linked to, else production
// (MIM-59, decision 0060). It is public: no token goes with it.
func releasesMirror() string {
	api := defaultAPI
	if home, err := os.UserHomeDir(); err == nil {
		if creds, err := credentials.Load(home); err == nil && creds.API != "" {
			api = creds.API
		}
	}
	return strings.TrimRight(api, "/") + "/api/releases"
}

// runUpdate is `mima update`: the self-update flush runs on its own, now, and said.
func runUpdate() int {
	opts, err := updateOptions()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima update:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Bounded like the daemon's and flush's, so the update lock is never held for long by a stuck download (decision 0124).
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := update.Run(ctx, opts)
	if home, herr := os.UserHomeDir(); herr == nil && !errors.Is(err, update.ErrNotRelease) && !errors.Is(err, update.ErrBusy) {
		st := state.Load(home)
		st.Update = &state.Update{CheckedAt: time.Now().UTC(), From: res.From, To: res.To, Updated: res.Updated}
		if err != nil {
			st.Update.Error = err.Error()
		}
		_ = state.Save(home, st)
	}
	switch {
	case errors.Is(err, update.ErrNotRelease):
		fmt.Fprintf(os.Stderr, "mima update: %s is a development build. Install a release: curl -fsSL %s/install | sh\n", version, defaultAPI)
		return 1
	case err != nil:
		fmt.Fprintln(os.Stderr, "mima update:", err)
		return 1
	case res.Updated:
		fmt.Printf("Updated mima from %s to %s.\n", res.From, res.To)
	default:
		fmt.Printf("mima %s is the latest release.\n", res.From)
	}
	return 0
}

// runServe is `mima serve` (MIM-73, decision 0066). Only an explicit `enable` turns driving on: neither `mima install`
// nor an update does.
func runServe(args []string) int {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima serve: no home folder:", pathless.Bare(err))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch sub {
	case "enable", "disable":
		opts, err := serveOptions(home)
		if err != nil {
			fmt.Fprintf(os.Stderr, "mima serve %s: %v\n", sub, pathless.Bare(err))
			return 1
		}
		run := serve.Enable
		if sub == "disable" {
			run = serve.Disable
		}
		if err := run(ctx, opts); err != nil {
			fmt.Fprintf(os.Stderr, "mima serve %s: %v\n", sub, pathless.Bare(err))
			return 1
		}
		return 0
	case "run":
		return runDaemon(ctx, home)
	case "resume":
		// Started by a daemon that ends for an update, on Windows; not for a person to run, so not in the usage.
		opts, err := serveOptions(home)
		if err != nil {
			return 1
		}
		if err := opts.Service.Resume(ctx, func() bool { return serve.Running(home) }, serve.Sleep); err != nil {
			return 1
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, `Usage:
  mima serve enable   let Mimamori start and steer your agents on this machine, for you only: a background service
  mima serve disable  stop and remove that service (your agents' activity still shows)
  mima serve run      the service itself, started by your system`)
		return 2
	}
}

// executable is mima's own path, links followed.
func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func serveOptions(home string) (serve.EnableOptions, error) {
	exe, err := executable()
	if err != nil {
		return serve.EnableOptions{}, err
	}
	return serve.EnableOptions{
		Home:   home,
		Client: &http.Client{Timeout: 30 * time.Second},
		Out:    os.Stdout,
		Service: serve.Service{
			GOOS: runtime.GOOS,
			Home: home,
			Exe:  exe,
			UID:  os.Getuid(),
			User: os.Getenv("USERDOMAIN") + `\` + os.Getenv("USERNAME"),
			Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
				ctx, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				return exec.CommandContext(ctx, name, args...).CombinedOutput()
			},
		},
	}, nil
}

// runDaemon is `mima serve run`, which the service starts. It logs to ~/.mimamori/serve.log, never a token, and exits 0
// when driving is off, so the service manager does not start it again, and 1 once mima was updated, so it does: on
// Windows, whose Task Scheduler does not, a `mima serve resume` left behind asks for it (decision 0074).
func runDaemon(ctx context.Context, home string) int {
	release, err := serve.Lock(home)
	if errors.Is(err, serve.ErrRunning) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mima serve run:", pathless.Bare(err))
		return 1
	}
	defer release()
	logger := log.New(io.Discard, "", log.LstdFlags)
	if file, err := openServeLog(home); err == nil {
		defer func() { _ = file.Close() }()
		logger.SetOutput(file)
	}
	// Read before anything can replace the binary: an update leaves this process running from mima.bak.
	exe, err := executable()
	if err != nil {
		logger.Printf("updates are not followed: %v", pathless.Bare(err))
	}
	if err := serve.Run(ctx, serve.Options{
		Home:     home,
		Version:  version,
		OS:       runtime.GOOS,
		Replaced: serve.Replaced(exe),
		Update:   serveUpdate(exe),
		Log:      logger.Printf,
		Flush:    func() { _ = detach.Start(exe, "flush") },
	}); !errors.Is(err, serve.ErrReplaced) {
		return 0
	}
	if runtime.GOOS == "windows" {
		if err := detach.Start(exe, "serve", "resume"); err != nil {
			logger.Printf("could not start the service again: %v", pathless.Bare(err))
		}
	}
	return 1
}

// serveUpdate is what `mima serve` updates mima with when the room names a newer release (MIM-219, decision 0124): the
// update flush runs, nil as for flush for a development build or MIMA_NO_AUTO_UPDATE.
//
// exe is the binary's path read when the daemon started: once an update swapped it, this process runs from mima.bak, and
// the path it would find now is that one.
func serveUpdate(exe string) func(ctx context.Context) (update.Result, error) {
	if !autoUpdate() || exe == "" {
		return nil
	}
	return func(ctx context.Context) (update.Result, error) {
		uo, err := updateOptions()
		if err != nil {
			return update.Result{From: version}, err
		}
		uo.Exe = exe
		return update.Run(ctx, uo)
	}
}

// openServeLog opens ~/.mimamori/serve.log for appending, starting it over past 1 MB.
func openServeLog(home string) (*os.File, error) {
	path := filepath.Join(credentials.Dir(home), "serve.log")
	if own := sandbox.LogPath(); own != "" {
		// A sandbox build logs outside its throwaway home's folder, where an agent driven by Mimamori reads it (decision 0128).
		path = own
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Remove(path)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	return "evt_" + hex.EncodeToString(b)
}
