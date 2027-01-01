// Package status is `mima status`: the link, each tool's plugin, the last send and the events waiting. It never prints
// the machine token.
package status

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/link"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// Options are what status runs with.
type Options struct {
	Home    string
	Client  *http.Client
	Install install.Options // to read each tool's plugin
	Now     func() time.Time
	Out     io.Writer
	// Cloud: this is a Claude Code cloud environment, which the folder rule does not cover (decision 0050).
	Cloud bool
	// Version is the running mima's; Auto tells whether it updates itself (MIM-51).
	Version string
	Auto    bool
}

// Run prints the status and returns the exit code: 0 when the machine is linked.
func Run(ctx context.Context, opts Options) int {
	code := machine(ctx, opts)
	if creds, err := credentials.Load(opts.Home); err == nil {
		say(opts.Out, "Driving: %s\n", drivingText(creds.RunnerToken != ""))
	}
	for _, tool := range install.Check(opts.Install) {
		say(opts.Out, "%s: %s\n", tool.Name, pluginText(tool.State))
	}
	st := state.Load(opts.Home)
	say(opts.Out, "Version: %s\n", versionText(opts.Version, opts.Auto, st, opts.Now()))
	say(opts.Out, "Sends: %s\n", scopeText(st))
	say(opts.Out, "Folders: %s\n", foldersText(st, len(folders.Load(opts.Home)), opts.Cloud))
	waiting := spool.Count(spool.Dir(opts.Home))
	say(opts.Out, "Last send: %s\n", lastSendText(st.LastSend, opts.Now(), waiting))
	say(opts.Out, "Waiting: %s\n", plural(waiting, "event"))
	return code
}

func machine(ctx context.Context, opts Options) int {
	creds, err := credentials.Load(opts.Home)
	if err != nil {
		say(opts.Out, "Machine: not linked. Run mima login.\n")
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	linked, scope := link.Check(ctx, opts.Client, *creds, len(folders.Load(opts.Home)))
	if scope != nil {
		// The answer carries the team's choices: keep them, as flush does, so this status and the hook are current.
		st := state.Load(opts.Home)
		st.Scope = scope
		_ = state.Save(opts.Home, st)
	}
	switch linked {
	case link.Linked:
		say(opts.Out, "Machine: linked as %q to %s (%s)\n", creds.Name, teamOr(creds.Team), creds.API)
		return 0
	case link.Unlinked:
		say(opts.Out, "Machine: unlinked. It was revoked, or you left the team. Run mima login again.\n")
	default:
		say(opts.Out, "Machine: linked as %q, but %s can't be reached right now.\n", creds.Name, creds.API)
	}
	return 1
}

// drivingText is whether `mima serve` holds a runner token here (MIM-73, decision 0066). The Machines page says whether
// it is connected right now.
func drivingText(on bool) string {
	if on {
		return "on (mima serve). Turn it off with mima serve disable."
	}
	return "off. Run mima serve enable to start and steer agents here from Mimamori."
}

// scopeText is what this machine's agents send, as the team's scope and the member's chat switch say (decision 0042).
func scopeText(st state.State) string {
	if st.Scope == nil {
		return "activity. The team's choices arrive with the next send."
	}
	sent := []string{"activity"}
	var off []string
	if st.Scope.Usage {
		sent = append(sent, "usage")
	} else {
		off = append(off, "usage (off for the team)")
	}
	switch {
	case !st.Scope.Chat:
		off = append(off, "chat (off for the team)")
	case st.Chat:
		sent = append(sent, "chat")
	default:
		off = append(off, "chat (you don't share yours)")
	}
	text := strings.Join(sent, ", ")
	if len(off) > 0 {
		text += ". Not sent: " + strings.Join(off, ", ")
	}
	return text
}

// foldersText is which folders' agents send (MIM-38, decision 0050): the declared ones, or all of them, or none when
// the team wants declared folders and the machine has none.
func foldersText(st state.State, declared int, cloud bool) string {
	switch {
	case cloud:
		return "all: a Claude Code cloud environment works for your team."
	case declared > 0:
		return fmt.Sprintf("limited to %s (mima scope list). Agents elsewhere send nothing.", plural(declared, "folder"))
	case st.DeclaredOnly():
		return "none declared, and your team sends only declared folders: this machine sends nothing. Add one with mima scope add <folder>."
	default:
		return "all. To send only some projects, run mima scope add <folder>."
	}
}

// versionText is the running version, how it compares with the server's minimum and latest release (MIM-51, MIM-68),
// whether it updates itself and how the last check went.
func versionText(version string, auto bool, st state.State, now time.Time) string {
	text := version
	if st.MinVersion != "" && update.Older(version, st.MinVersion) {
		text += fmt.Sprintf(", below the %s your team needs", st.MinVersion)
	} else if st.LatestVersion != "" && update.Older(version, st.LatestVersion) {
		text += fmt.Sprintf(", behind the latest %s", st.LatestVersion)
	}
	if !auto {
		if _, release := update.ParseVersion(version); !release {
			return text + " (development build: no automatic update)"
		}
		return text + " (automatic update off: MIMA_NO_AUTO_UPDATE). Run mima update."
	}
	u := st.Update
	switch {
	case u == nil:
		return text + ", updates itself when a release comes out"
	case u.Error != "":
		return text + fmt.Sprintf(", updates itself when a release comes out. Last try %s failed: %s", ago(now.Sub(u.CheckedAt), u.CheckedAt), u.Error)
	case u.Updated:
		return text + fmt.Sprintf(", updates itself when a release comes out. Updated from %s %s", u.From, ago(now.Sub(u.CheckedAt), u.CheckedAt))
	default:
		return text + fmt.Sprintf(", updates itself when a release comes out. Checked %s", ago(now.Sub(u.CheckedAt), u.CheckedAt))
	}
}

func pluginText(s install.State) string {
	switch s {
	case install.Installed:
		return "plugin installed"
	case install.Missing:
		return "plugin missing, run mima install"
	case install.OutOfDate:
		return "plugin out of date, run mima install"
	case install.NotShown:
		return "the live view doesn't show this version yet"
	default:
		return "not found on this machine"
	}
}

func lastSendText(last *state.Send, now time.Time, waiting int) string {
	if last == nil {
		return "never"
	}
	when := ago(now.Sub(last.At), last.At)
	switch last.Result {
	case "accepted":
		return fmt.Sprintf("%s, %s accepted", when, plural(last.Events, "event"))
	case "invalid":
		return fmt.Sprintf("%s, %s refused as invalid and dropped", when, plural(last.Events, "event"))
	case "unlinked":
		return when + ", refused: this machine is unlinked"
	default:
		if waiting > 0 {
			return when + ", Mimamori could not be reached; mima keeps trying"
		}
		return when + ", Mimamori could not be reached"
	}
}

func ago(d time.Duration, at time.Time) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return at.Local().Format("Jan 2, 15:04")
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func teamOr(team string) string {
	if team == "" {
		return "your team"
	}
	return team
}

func say(out io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
