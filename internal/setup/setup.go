// Package setup is `mima setup` (MIM-107, decisions 0091 and 0092): the one command of the Welcome page. It asks one
// question in the terminal, then links the machine, adds the hooks and turns driving on if the person said so.
//
// Before the yes, only the setup code and the step leave the machine. The code and the machine token are never printed.
package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/link"
	"github.com/Zansuken/mimamori-agent/internal/login"
	"github.com/Zansuken/mimamori-agent/internal/screen"
	"github.com/Zansuken/mimamori-agent/internal/serve"
)

// ErrFailed is a step that did not work, already said in the terminal.
var ErrFailed = errors.New("setup did not finish")

// Terminal is the person's terminal (package tty), or a test's.
type Terminal interface {
	io.Writer
	// Input gives what is typed, and is closed when the terminal is. Read it only after Raw.
	Input() <-chan []byte
	Size() (cols, rows int, err error)
	// Raw fails on a terminal that shows no colours and sends no arrow keys.
	Raw() (restore func(), err error)
	// Flush throws away what was typed and not read yet.
	Flush()
}

// Timing is how long the screen waits; tests shorten it.
type Timing struct {
	Probe    time.Duration // for the terminal to say whether it shows images
	Quiet    time.Duration // without input, before the question shows
	Guard    time.Duration // after the question shows, before a key counts
	Answer   time.Duration // for an answer, then it is a no
	Frame    time.Duration
	Step     time.Duration // between two steps ticking
	Done     time.Duration // the last screen stays, unless a key is pressed
	Declined time.Duration
}

// DefaultTiming is the reference's.
var DefaultTiming = Timing{
	Probe:    700 * time.Millisecond,
	Quiet:    60 * time.Millisecond,
	Guard:    400 * time.Millisecond,
	Answer:   15 * time.Minute,
	Frame:    50 * time.Millisecond,
	Step:     420 * time.Millisecond,
	Done:     8 * time.Second,
	Declined: 1900 * time.Millisecond,
}

// Options are what `mima setup` runs with.
type Options struct {
	API  string
	Code string
	Home string
	OS   string // runtime.GOOS

	Hostname func() (string, error)
	Getenv   func(string) string
	Out      io.Writer
	Client   *http.Client

	// Open gives the person's terminal; an error means there is none to answer in.
	Open func() (Terminal, error)
	// Browser links the machine through the browser, as `mima login` does.
	Browser func(context.Context) error

	Install install.Options
	Serve   serve.EnableOptions
	Timing  Timing
}

var tints = map[string]int{"blue": 0xa9c4e4, "violet": 0xc5b5ea, "teal": 0x93cdc6, "moss": 0xbccb92}

func tintOf(name string) int {
	if tint, ok := tints[name]; ok {
		return tint
	}
	return tints["blue"]
}

// toolCodes are the tools as the server names them; the editor extension is no coding tool of its own.
var toolCodes = map[string]string{
	install.ClaudeCode:  "claude-code",
	install.Cursor:      "cursor",
	install.Codex:       "codex",
	install.Gemini:      "gemini",
	install.Antigravity: "antigravity",
	install.OpenCode:    "opencode",
}

// Run sets the machine up. It returns ErrFailed for a failure it has already explained.
func Run(ctx context.Context, opts Options) error {
	opts.API = strings.TrimRight(opts.API, "/")
	opts.Code = strings.ToUpper(strings.TrimSpace(opts.Code))
	if opts.Code == "" {
		return errors.New("there is no setup code: copy the command from Mimamori: Settings, Machines, Add a computer")
	}

	creds, err := credentials.Load(opts.Home)
	if err == nil && strings.TrimRight(creds.API, "/") == opts.API {
		state, _ := link.Check(ctx, opts.Client, *creds, len(folders.Load(opts.Home)))
		switch state {
		case link.Linked:
			return alreadyLinked(ctx, opts, *creds)
		case link.Unreachable:
			return fail(opts.Out, "check this computer's link", "could not reach "+opts.API,
				"Check the connection, then run the command again.")
		}
	}

	term, err := opts.Open()
	if err != nil {
		return inBrowser(ctx, opts)
	}
	return inTerminal(ctx, opts, term)
}

func say(out io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }

// fail says which step failed, why and what to run next.
func fail(out io.Writer, step, why, next string) error {
	say(out, "Could not %s: %s.\n%s\n", step, screen.Clean(why), next)
	return ErrFailed
}

const newCommand = "Copy a new command from your Welcome page in Mimamori."

const codexTrust = "Codex runs a hook only once you trust it: type /hooks in Codex once and trust Mimamori's hooks."

// found are the coding tools on this machine that the live view shows, by name, in the order `mima install` lists them.
func found(opts install.Options) []string {
	var names []string
	for _, tool := range install.Check(opts) {
		if _, known := toolCodes[tool.Name]; known && tool.State != install.NotFound && tool.State != install.NotShown {
			names = append(names, tool.Name)
		}
	}
	return names
}

// addHooks is `mima install --yes`, quietly: the screen says what was done.
func addHooks(ctx context.Context, opts install.Options) error {
	opts.Yes, opts.Out = true, io.Discard
	return install.Install(ctx, opts)
}

func quietServe(opts serve.EnableOptions) serve.EnableOptions {
	opts.Out = io.Discard
	return opts
}

// alreadyLinked changes nothing that works: it adds the hooks a tool is missing, tells the page, and says what is
// there. Driving is left as it is: only the question turns it on (decision 0091), and it is not asked twice.
func alreadyLinked(ctx context.Context, opts Options, creds credentials.Credentials) error {
	team := creds.Team
	if team == "" {
		team = "your team"
	}
	err := send(ctx, opts.Client, opts.API, creds.Token, report{Code: opts.Code, Step: "connected"}, nil)
	var refused refusal
	switch {
	case errors.As(err, &refused) && refused.code == "other-account":
		say(opts.Out, "This computer is already linked as %q to %s, and this command is from another account.\n",
			creds.Name, screen.Clean(team))
		say(opts.Out, "Nothing changed. To move this computer, run: mima login\n")
		return ErrFailed
	case errors.As(err, &refused) && refused.spent():
		say(opts.Out, "The code in this command cannot be used again, and there is nothing left to answer.\n")
	case err != nil:
		say(opts.Out, "Your Welcome page could not be told: %s.\n", err)
	}

	say(opts.Out, "This computer is already linked as %q to %s.\n", creds.Name, screen.Clean(team))
	tools := found(opts.Install)
	if err := addHooks(ctx, opts.Install); err != nil {
		return fail(opts.Out, "add the hooks", err.Error(), "Run: mima install")
	}
	if len(tools) == 0 {
		say(opts.Out, "No coding agent found: install one, then run mima install.\n")
	} else {
		say(opts.Out, "Hooks in place: %s.\n", strings.Join(tools, ", "))
	}
	switch {
	case creds.RunnerToken == "":
		say(opts.Out, "Starting agents from the app: off. To turn it on, run: mima serve enable\n")
	case !opts.Serve.Service.Installed():
		if err := serve.Enable(ctx, quietServe(opts.Serve)); err != nil {
			return fail(opts.Out, "turn on starting agents from the app", err.Error(), "Run: mima serve enable")
		}
		say(opts.Out, "Starting agents from the app: on. The background service was missing and is back.\n")
	default:
		say(opts.Out, "Starting agents from the app: on.\n")
	}
	codexLast(opts.Out, tools)
	return nil
}

func codexLast(out io.Writer, tools []string) {
	for _, tool := range tools {
		if tool == install.Codex {
			say(out, "%s\n", codexTrust)
		}
	}
}

// BrowserLogin is Options.Browser: `mima login` for a machine with no link that works here (Run rules that out first).
// A link left on disk, revoked or made for another Mimamori, is replaced without asking: the approval in the browser is
// the consent, and login.Run returns nil only once the new link is saved.
func BrowserLogin(opts login.Options) func(context.Context) error {
	opts.Confirm = func(string) bool { return true }
	return func(ctx context.Context) error { return login.Run(ctx, opts) }
}

// inBrowser is today's way, where there is no terminal to answer in: the browser approves, and driving stays off. The
// code is not used and nothing is reported with it.
func inBrowser(ctx context.Context, opts Options) error {
	say(opts.Out, "There is no terminal to answer in here, so the browser asks instead.\n")
	if err := opts.Browser(ctx); err != nil {
		return fail(opts.Out, "link this computer", err.Error(), "Run: mima login, then mima install")
	}
	hooks := opts.Install
	hooks.Yes, hooks.Out = true, opts.Out
	if err := install.Install(ctx, hooks); err != nil {
		return fail(opts.Out, "add the hooks", err.Error(), "Run: mima install")
	}
	say(opts.Out, "Starting agents from the app is off. To turn it on, run: mima serve enable\n")
	return nil
}

// colours tells whether the terminal is one for the drawn question.
func colours(opts Options) bool {
	term := opts.Getenv("TERM")
	return opts.Getenv("NO_COLOR") == "" && term != "dumb" && (term != "" || opts.OS == "windows")
}

func mode(opts Options, images bool) screen.Mode {
	switch {
	case images:
		return screen.Image
	case opts.Getenv("WT_SESSION") != "":
		return screen.Fine
	}
	return screen.Half
}

// indexed: macOS's Terminal before 24-bit colours.
func indexed(opts Options) bool {
	colorterm := opts.Getenv("COLORTERM")
	return opts.Getenv("TERM_PROGRAM") == "Apple_Terminal" && colorterm != "truecolor" && colorterm != "24bit"
}

func inTerminal(ctx context.Context, opts Options, term Terminal) error {
	host, _ := opts.Hostname()
	name := login.MachineName("", host)

	var asked question
	if err := send(ctx, opts.Client, opts.API, "", report{Code: opts.Code, Step: "asking"}, &asked); err != nil {
		var refused refusal
		next := "Check the connection, then run the command again."
		if errors.As(err, &refused) {
			next = newCommand
		}
		return fail(opts.Out, "start the setup", err.Error(), next)
	}
	on := asked.Account + " on " + name

	site := environment(opts.API)

	var d *display
	if colours(opts) {
		if restore, err := term.Raw(); err == nil {
			d = openDisplay(term, restore)
			defer d.leave()
		}
	}

	var given answer
	cancelled := false
	if d == nil {
		given = askPlain(ctx, term, opts.Timing, asked.Team, on, site)
	} else {
		images, width, height := d.probe(ctx, opts.Timing.Probe)
		d.render = screen.Renderer{
			Mode: mode(opts, images), CellWidth: width, CellHeight: height, Indexed: indexed(opts),
		}
		d.look = screen.Look{Tint: tintOf(asked.Tint), Total: 5}
		for i, teammate := range asked.Teammates {
			if teammate != nil {
				tint := tintOf(*teammate)
				d.look.Flanks[i] = &tint
			}
		}
		given, cancelled = d.ask(ctx, opts.Timing, asked.Team, on, site)
	}

	if given == no {
		// Told even when ctx is done: the page should not keep waiting for an answer.
		if d != nil {
			if !cancelled {
				d.declined(ctx, opts.Timing)
			}
			d.leave()
		}
		telling, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = send(telling, opts.Client, opts.API, "", report{Code: opts.Code, Step: "no"}, nil)
		say(opts.Out, "Nothing was connected. This computer stays as it was.\n")
		return nil
	}

	job := &job{opts: opts, answer: given, name: name, tools: found(opts.Install)}
	var failed *failure
	if d == nil {
		failed = job.run(ctx, func(int) {})
	} else {
		failed = d.connect(ctx, opts.Timing, job, asked.Team)
		d.leave()
	}
	if failed != nil {
		return fail(opts.Out, failed.step, failed.why, failed.next)
	}
	summary(ctx, opts, job, asked)
	return nil
}

func summary(ctx context.Context, opts Options, job *job, asked question) {
	out := opts.Out
	say(out, "Connected to %s as %s on %s.\n", screen.Clean(job.creds.Team), screen.Clean(asked.Account),
		screen.Clean(job.creds.Name))
	if len(job.tools) == 0 {
		say(out, "No coding agent found: install one, then run mima install.\n")
	} else {
		say(out, "Hooks added: %s.\n", strings.Join(job.tools, ", "))
	}
	if job.answer == yes {
		say(out, "Starting agents from the app: on. To turn it off, run: mima serve disable\n")
	} else {
		say(out, "Starting agents from the app: off. To turn it on, run: mima serve enable\n")
	}
	login.FoldersHint(ctx, opts.Client, opts.Home, out, job.creds)
	say(out, "Go back to your browser.\n")
	codexLast(out, job.tools)
}
