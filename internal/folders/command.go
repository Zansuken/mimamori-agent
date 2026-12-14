package folders

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/link"
	"github.com/Zansuken/mimamori-agent/internal/state"
)

// Options are what `mima scope` runs with.
type Options struct {
	Home   string
	Args   []string
	Out    io.Writer
	Client *http.Client
}

// Usage is the help of `mima scope`.
const Usage = `Usage:
  mima scope list               the folders whose agents send to your team
  mima scope add <folder>...    send only agents working in these folders and below
  mima scope remove <folder>... stop sending a folder
Folders stay on this machine: Mimamori only learns how many there are.`

// Command runs `mima scope` and returns its exit code.
func Command(ctx context.Context, opts Options) int {
	verb, args := "list", opts.Args
	if len(args) > 0 {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "list":
		list(opts, state.Load(opts.Home))
		return 0
	case "add", "remove":
		if len(args) == 0 {
			say(opts.Out, "%s\n", Usage)
			return 2
		}
		code, changed := change(opts, verb, args)
		if changed {
			list(opts, report(ctx, opts))
		}
		return code
	default:
		say(opts.Out, "%s\n", Usage)
		return 2
	}
}

func change(opts Options, verb string, args []string) (code int, changed bool) {
	for _, arg := range args {
		var folder string
		var done bool
		var err error
		if verb == "add" {
			folder, done, err = Add(opts.Home, arg)
		} else {
			folder, done, err = Remove(opts.Home, arg)
		}
		switch {
		case err != nil:
			say(opts.Out, "mima scope %s: %v\n", verb, err)
			code = 1
		case !done && verb == "add":
			say(opts.Out, "%s is already declared.\n", folder)
		case !done:
			say(opts.Out, "%s was not declared.\n", folder)
			code = 1
		default:
			changed = true
		}
	}
	return code, changed
}

// report tells Mimamori the new count at once, and learns the team's choices on the way. Offline, the next send does
// it.
func report(ctx context.Context, opts Options) state.State {
	st := state.Load(opts.Home)
	creds, err := credentials.Load(opts.Home)
	if err != nil || opts.Client == nil {
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	linked, scope := link.Check(ctx, opts.Client, *creds, len(Load(opts.Home)))
	if linked != link.Linked {
		say(opts.Out, "Mimamori could not be reached: it learns the new count with the next send.\n")
		return st
	}
	if scope != nil {
		st.Scope = scope
		_ = state.Save(opts.Home, st)
	}
	return st
}

func list(opts Options, st state.State) {
	team := "your team"
	if creds, err := credentials.Load(opts.Home); err == nil && creds.Team != "" {
		team = creds.Team
	}
	declared := Load(opts.Home)
	switch {
	case len(declared) > 0:
		say(opts.Out, "Agents in these folders and below send to %s:\n", team)
		for _, folder := range declared {
			say(opts.Out, "  %s\n", folder)
		}
		say(opts.Out, "Agents anywhere else send nothing. Mimamori only learns how many folders there are.\n")
	case st.DeclaredOnly():
		say(opts.Out, "No folder declared, and %s sends only declared folders: this machine sends nothing.\n", team)
		say(opts.Out, "Add one: mima scope add <folder>\n")
	default:
		say(opts.Out, "No folder declared: agents in every folder send to %s.\n", team)
		say(opts.Out, "To send only some projects: mima scope add <folder>\n")
	}
}

func say(out io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
