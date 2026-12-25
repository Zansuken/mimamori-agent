// Package hook is `mima hook --via <claude|cursor|codex|gemini|antigravity|opencode>`, run by the plugins on every agent event.
//
// Ironclad rule 2: the hook never slows or breaks an agent. It never touches the network: it maps the event (metadata
// only), appends it to the spool, starts `mima flush` in the background if no sender runs, and returns. It prints
// nothing for Claude Code and Codex, and {} for Cursor (the answer tested in MIM-16), Gemini CLI and Antigravity, whatever happens,
// and never panics out. Codex would read any plain text as context for the model (MIM-32); Gemini CLI reads stdout as
// JSON, and stderr when stdout is empty (MIM-65).
package hook

import (
	"encoding/json"
	"io"
	"regexp"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/spool"
	"github.com/Zansuken/mimamori-agent/internal/state"
	"github.com/Zansuken/mimamori-agent/internal/usage"
)

// remoteSessionID is a Claude Code cloud session's id, as the environment gives it.
var remoteSessionID = regexp.MustCompile(`^cse_[A-Za-z0-9]{8,120}$`)

// driveThread is a driven thread's id, as the server makes them.
var driveThread = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// RefreshAfter: a machine that sends nothing because the team wants declared folders and it has none still asks the
// server for the team's choices this often, through flush, so it starts sending once the owner changes them.
const RefreshAfter = 10 * time.Minute

// MaxInput bounds what the hook reads from the tool.
const MaxInput = 1 << 20

// Options are what the hook runs with. Tests replace the clock, the ids and the sender's start.
type Options struct {
	Via         string // event.ViaClaude, event.ViaCursor, event.ViaCodex, event.ViaGemini, event.ViaAntigravity, event.ViaOpenCode, or "" for a hook written before --via
	Stdin       io.Reader
	Stdout      io.Writer
	Home        string
	Now         func() time.Time
	NewID       func() string
	StartSender func() error // starts `mima flush` detached
	// RemoteSession is CLAUDE_CODE_REMOTE_SESSION_ID in a Claude Code cloud session (spec MIM-10): the session is known by
	// it, so the live view can link to it. Empty on a computer.
	RemoteSession string
	// Remote: CLAUDE_CODE_REMOTE is set, a Claude Code cloud session. It keeps no transcript on disk, so its chat comes
	// from its hooks (MIM-58, decision 0056).
	Remote bool
	// Thread is MIMAMORI_THREAD, which `mima serve` sets on the Antigravity and Codex turns it drives (decisions 0078 and
	// 0083): the session is known by its thread's id, so the live view shows it once.
	Thread string
	// Own is MIMAMORI_SESSION, set with Thread on a Claude Code turn of a thread that went back (decision 0116): the session
	// Thread stands for. Another one, of an agent the turn started, keeps its name.
	Own string
	// Driven is MIMAMORI_DRIVEN, set on a driven Claude Code turn, whose session is the thread's id already.
	Driven string
	// Check is the line `mima serve` sends a driven Antigravity turn to check its gate (MIM-189), or empty.
	Check string
}

// Run handles one hook call. It never returns an error: the agent must not notice Mimamori.
func Run(opts Options) {
	defer func() {
		_ = recover()
		if opts.Via == event.ViaCursor || opts.Via == event.ViaGemini || opts.Via == event.ViaAntigravity {
			_, _ = io.WriteString(opts.Stdout, "{}")
		}
	}()
	queue(opts)
}

func queue(opts Options) {
	raw, err := io.ReadAll(io.LimitReader(opts.Stdin, MaxInput))
	if err != nil {
		return
	}
	now := opts.Now()
	ev, ok, err := event.Map(raw, opts.Via, now, opts.NewID)
	if err != nil {
		return
	}
	// The check of a driven turn is no prompt of the member's: it starts no turn and ends none.
	if opts.Check != "" && (ev.Kind == "prompt-submit" || ev.Kind == "stop") && event.AgyPromptHolds(raw, opts.Check) {
		return
	}
	// Codex's PostModelRequest is no event: it only carries a model request's usage (MIM-32), held below.
	usageOnly := false
	if !ok {
		session, project, isUsage := event.CodexUsage(raw, opts.Via)
		if !isUsage {
			return
		}
		ev, usageOnly = event.Event{Tool: "codex", Session: session, Project: project}, true
	}
	if ev.Tool == "claude-code" && remoteSessionID.MatchString(opts.RemoteSession) {
		ev.Session = opts.RemoteSession
	}
	// Grok writes a session's usage under its own id (decision 0046): usage is noted under it, driven or not.
	own := ev.Session
	named := ev.Tool == "antigravity" || ev.Tool == "codex" || ev.Tool == "opencode" || ev.Tool == "grok"
	if opts.Own != "" {
		named = ev.Tool == "claude-code" && own == opts.Own
	}
	if named && driveThread.MatchString(opts.Thread) {
		ev.Session = opts.Thread
	}
	counted := ev.Session
	if ev.Tool == "grok" {
		counted = own
	}
	creds, err := credentials.Load(opts.Home)
	st := state.Load(opts.Home)
	if err != nil || st.Unlinked(*creds) {
		return
	}
	// A driven thread's content never goes through the shared chat (decisions 0027 and 0065): nothing of this turn is
	// noted, an earlier note goes, and a terminal that resumes the session, under the agent's own id too, shares only
	// what it says from then on. Usage is as any session's.
	driven := driveThread.MatchString(opts.Thread) || driveThread.MatchString(opts.Driven)
	if driven {
		chat.Untrack(opts.Home, ev.Tool, ev.Session)
		chat.Untrack(opts.Home, ev.Tool, own)
		_ = floor.MuteChat(opts.Home, own, now)
	}
	// The folder scope (MIM-38, decision 0050), checked on the machine: an agent outside the declared folders sends
	// nothing, chat and usage included. A Claude Code cloud environment works for the team: it is exempt.
	if opts.RemoteSession == "" {
		if declared := folders.Load(opts.Home); len(declared) > 0 {
			if !folders.Covers(declared, event.Folder(raw)) {
				chat.Untrack(opts.Home, ev.Tool, ev.Session)
				usage.UntrackOwn(opts.Home, ev.Tool, counted, own)
				return
			}
		} else if st.DeclaredOnly() {
			if st.LastSend == nil || now.Sub(st.LastSend.At) >= RefreshAfter {
				if !spool.Held(spool.Dir(opts.Home), now) {
					_ = opts.StartSender()
				}
			}
			return
		}
	}
	// The chat is shared (decision 0027): note where the transcript is, for flush. Nothing is read or sent here.
	// OpenCode shares no chat and no usage (decision 0106).
	if st.Chat && !driven && ev.Tool != "opencode" {
		switch {
		case ev.Tool == "codex":
			// Codex's transcript is no stable interface: its hooks give the prompt, tool names and reply (MIM-32).
			chat.RecordCodex(opts.Home, raw, ev.Session, opts.NewID, now)
		case ev.Tool == "gemini":
			// Gemini CLI's hooks give the same three (MIM-65, decision 0061).
			chat.RecordHooks(opts.Home, raw, ev.Tool, ev.Session, opts.NewID, now)
		case ev.Tool == "antigravity":
			// Antigravity: prompt and tool names from its hooks, replies from its transcript (MIM-67, decision 0063).
			chat.RecordAntigravity(opts.Home, raw, ev.Session, opts.NewID, now)
		case ev.Tool == "claude-code" && opts.Remote:
			// A Claude Code cloud session has no transcript on disk: the same three from its hooks (MIM-58).
			chat.RecordHooks(opts.Home, raw, ev.Tool, ev.Session, opts.NewID, now)
		default:
			chat.Track(opts.Home, raw, ev.Tool, ev.Session)
			// A Claude Code subagent starts (MIM-66): flush reads the names of its tools from its own transcript.
			if ev.Kind == "subagent-start" && ev.Subagent != nil {
				chat.TrackSubagent(opts.Home, ev.Tool, ev.Session, *ev.Subagent)
			}
		}
	}
	// The team's Usage is on (decision 0042): note the transcript and its size, for flush. Nothing is read or sent here.
	if st.UsageAllowed() && ev.Tool != "opencode" {
		usage.TrackOwn(opts.Home, raw, ev.Tool, counted, own, ev.Project)
		// The editor's stop carries the turn's counts (MIM-49), Codex's PostModelRequest a request's (MIM-32): only those
		// numbers are kept, for flush.
		if ev.Kind == "stop" || usageOnly {
			usage.Hold(opts.Home, raw, ev.Tool, counted, ev.Project, now)
		}
	}
	if usageOnly {
		return
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	dir := spool.Dir(opts.Home)
	if err := spool.Append(dir, line); err != nil {
		return
	}
	if !spool.Held(dir, now) {
		_ = opts.StartSender()
	}
}
