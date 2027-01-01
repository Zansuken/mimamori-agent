package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/folders"
	"github.com/Zansuken/mimamori-agent/internal/gitfolders"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
	"github.com/Zansuken/mimamori-agent/internal/ship"
	"github.com/Zansuken/mimamori-agent/internal/update"
)

// The reconnect delays: from a second, doubling, to five minutes; a connection that lasted StableAfter starts over.
const (
	MinDelay    = time.Second
	MaxDelay    = 5 * time.Minute
	StableAfter = time.Minute
	// PingEvery and PongWait keep the channel known alive on both sides (OrgRoom counts a daemon connected for 90 s
	// after its last ping).
	PingEvery = 30 * time.Second
	PongWait  = 10 * time.Second
	// ProgressEvery is the least time between two looks at what the threads' steps are writing (decision 0087).
	ProgressEvery = 2 * time.Second
)

// Conn is one open channel: text messages each way.
type Conn interface {
	Read(ctx context.Context) (string, error)
	Write(ctx context.Context, text string) error
	Close(code int, reason string) error
}

// Dialer opens the channel at url with the runner token. A refused upgrade returns its HTTP status, else 0.
type Dialer func(ctx context.Context, url, token string) (Conn, int, error)

// CloseError is a close frame the server sent, with its code.
type CloseError struct{ Code int }

func (e CloseError) Error() string { return fmt.Sprintf("closed by the server (%d)", e.Code) }

// Options are the daemon's inputs. Dial, Sleep, Now, Jitter, Scan, Claude, Antigravity, Pi, Codex and Agents are seams for the
// tests; zero values mean the real ones.
type Options struct {
	Home    string
	Version string
	// OS is runtime.GOOS.
	OS        string
	Dial      Dialer
	Sleep     func(ctx context.Context, d time.Duration) bool
	Now       func() time.Time
	Jitter    func(d time.Duration) time.Duration
	PingEvery time.Duration
	PongWait  time.Duration
	// ProgressEvery is a seam too.
	ProgressEvery time.Duration
	// WatchTick is how often the watches due are looked at (MIM-137).
	WatchTick time.Duration
	// Scan lists the machine's Git folders (decision 0071): its declared folders, else its home folder.
	Scan func() gitfolders.Report
	// Claude finds the member's `claude` for driven threads (decision 0072).
	Claude func() (string, error)
	// Antigravity finds the member's `agy`, the same way (decision 0078).
	Antigravity func() (string, error)
	// Pi finds the member's `pi`, the same way (decision 0080).
	Pi func() (string, error)
	// Codex finds the member's `codex`, the same way (decision 0083).
	Codex func() (string, error)
	// OpenCode finds the member's `opencode`, the same way (decision 0107).
	OpenCode func() (string, error)
	// Grok finds the member's `grok`, the same way (decision 0108).
	Grok func() (string, error)
	// Flush starts a sender for the queued events (drive.Options).
	Flush func()
	// Gh finds the member's `gh`: it reads a project's issues (decision 0103), and opens a thread's pull request.
	Gh func() (string, error)
	// Agents asks the machine's agents what they are, until ctx ends (decision 0079).
	Agents func(ctx context.Context) []drive.MachineAgent
	// Update replaces mima with its latest release (update.Run), when the room names a newer one (MIM-219, decision
	// 0124). Nil for a development build, or when the machine turned self-update off (MIMA_NO_AUTO_UPDATE).
	Update func(ctx context.Context) (update.Result, error)
	// After runs a function once a delay has passed, for the update's own retry (time.AfterFunc); a seam for the tests.
	After func(d time.Duration, fn func())
	// Replaced tells whether mima's binary is not the one this daemon runs anymore (MIM-91). Nil: never.
	Replaced func() bool
	// Log says what happened, never with a token. Nil: nothing.
	Log func(format string, args ...any)

	// follow is Update's, made by Run.
	follow *follower
}

var (
	errRevoked      = errors.New("runner token revoked")
	errLocked       = errors.New("team locked")
	errTokenChanged = errors.New("runner token changed on this machine")
)

// Run is `mima serve run`: it keeps the channel open until ctx ends, the runner token is revoked, or it is gone from
// this machine. Each of those returns nil, so the service manager, which restarts only a failed daemon, leaves it be.
// Once mima's binary was replaced and no turn runs, it returns ErrReplaced: the new one takes over (decision 0074).
//
// The driven threads live across connections: their entries wait in the journal while the channel is down. When
// driving goes off (no token, or revoked) the daemon stops their turns before it returns; when ctx ends it only kills
// them, and the next daemon marks those turns failed.
func Run(ctx context.Context, opts Options) error {
	opts = withDefaults(opts)
	after := opts.After
	if after == nil {
		after = afterFunc
	}
	opts.follow = &follower{update: opts.Update, home: opts.Home, now: opts.Now, log: opts.Log, after: after, ctx: ctx, current: opts.Version}
	home := opts.Home
	threads, err := drive.Open(drive.Options{
		Home:        home,
		Claude:      opts.Claude,
		Antigravity: opts.Antigravity,
		OpenCode:    opts.OpenCode,
		Grok:        opts.Grok,
		Flush:       opts.Flush,
		Pi:          opts.Pi,
		Codex:       opts.Codex,
		Gh:          opts.Gh,
		Image: func(ctx context.Context, thread, image string) ([]byte, error) {
			return downloadImage(ctx, home, thread, image)
		},
		File: func(ctx context.Context, thread, file string) (io.ReadCloser, error) {
			return downloadFile(ctx, home, thread, file)
		},
		Links: func() []string {
			var paths []string
			for _, link := range LoadLinks(home) {
				paths = append(paths, link.Path)
			}
			return paths
		},
		Project: func(path string) string { return projectAt(LoadLinks(home), path) },
		Log:     opts.Log,
	})
	if err != nil {
		return err
	}
	go sweep(ctx, opts, threads)
	attempt := 0
	for {
		if opts.Replaced() && threads.Idle() {
			return replaced(opts, threads)
		}
		creds, err := credentials.Load(opts.Home)
		if err != nil || creds.RunnerToken == "" {
			opts.Log("no runner token on this machine: driving is off")
			threads.StopAll()
			return nil
		}
		token := creds.RunnerToken
		start := opts.Now()
		err = session(ctx, opts, creds.API, token, threads)
		if ctx.Err() != nil {
			threads.Close()
			return nil
		}
		switch {
		case errors.Is(err, ErrReplaced):
			return replaced(opts, threads)
		case errors.Is(err, errRevoked):
			current, loadErr := credentials.Load(opts.Home)
			if loadErr != nil || current.RunnerToken == token {
				if loadErr == nil {
					current.RunnerToken = ""
					if err := credentials.Save(opts.Home, *current); err != nil {
						opts.Log("could not delete the revoked runner token: %v", pathless.Bare(err))
					}
				}
				opts.Log("the runner token was revoked: driving is off on this machine")
				threads.StopAll()
				return nil
			}
			attempt = 0
			continue
		case errors.Is(err, errTokenChanged):
			attempt = 0
			continue
		case errors.Is(err, errLocked):
			opts.Log("the team is locked: waiting %s", MaxDelay)
			if !pause(ctx, opts, threads, MaxDelay) {
				threads.Close()
				return nil
			}
			continue
		}
		if opts.Now().Sub(start) >= StableAfter {
			attempt = 0
		}
		delay := backoff(attempt)
		attempt++
		opts.Log("channel lost (%v): retrying in %s", pathless.Bare(err), delay)
		if !pause(ctx, opts, threads, opts.Jitter(delay)) {
			threads.Close()
			return nil
		}
	}
}

// sweep cleans up after the threads nobody uses anymore, now and once a day, connected or not.
func sweep(ctx context.Context, opts Options, threads *drive.Manager) {
	for {
		threads.Sweep()
		if !Sleep(ctx, 24*time.Hour) {
			return
		}
	}
}

// pause waits before the next connection, for d or until mima was updated, and says false once ctx ended.
func pause(ctx context.Context, opts Options, threads *drive.Manager, d time.Duration) bool {
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(opts.PingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-wait.Done():
				return
			case <-ticker.C:
				if opts.Replaced() && threads.Idle() {
					cancel()
					return
				}
			}
		}
	}()
	return opts.Sleep(wait, d) || ctx.Err() == nil
}

// replaced ends the daemon for the new binary. Entries not yet acked wait in the journal for the next one.
func replaced(opts Options, threads *drive.Manager) error {
	opts.Log("mima was updated: starting again on the new version")
	threads.Close()
	return ErrReplaced
}

func withDefaults(opts Options) Options {
	if opts.Gh == nil {
		home := opts.Home
		opts.Gh = func() (string, error) { return ship.FindGh(home) }
	}
	if opts.Dial == nil {
		opts.Dial = Dial
	}
	if opts.Sleep == nil {
		opts.Sleep = Sleep
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Jitter == nil {
		// Between half and all of the delay, so machines cut off together do not come back together.
		opts.Jitter = func(d time.Duration) time.Duration { return d/2 + rand.N(d/2+1) }
	}
	if opts.PingEvery == 0 {
		opts.PingEvery = PingEvery
	}
	if opts.PongWait == 0 {
		opts.PongWait = PongWait
	}
	if opts.WatchTick == 0 {
		opts.WatchTick = 5 * time.Second
	}
	if opts.ProgressEvery == 0 {
		opts.ProgressEvery = ProgressEvery
	}
	if opts.Replaced == nil {
		opts.Replaced = func() bool { return false }
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	if opts.Agents == nil {
		home, claude, antigravity, pi, codex, openCode, grok := opts.Home, opts.Claude, opts.Antigravity, opts.Pi, opts.Codex, opts.OpenCode, opts.Grok
		opts.Agents = func(ctx context.Context) []drive.MachineAgent {
			return drive.Probe(ctx, home, claude, antigravity, pi, codex, openCode, grok)
		}
	}
	if opts.Scan == nil {
		home := opts.Home
		opts.Scan = func() gitfolders.Report { return gitfolders.Scan(home, folders.Load(home)) }
	}
	return opts
}

// backoff is the delay before the attempt'th reconnect.
func backoff(attempt int) time.Duration {
	if attempt >= 9 {
		return MaxDelay
	}
	return min(MinDelay<<attempt, MaxDelay)
}

// Sleep waits for d, or says false as soon as ctx ends.
func Sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// channelURL is the channel's address on the API the machine is linked to: ws for http, wss for https.
func channelURL(api string) string {
	base := strings.TrimRight(api, "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return base + "/api/runner"
}

type readResult struct {
	text string
	err  error
}

// session holds one connection until it ends, and says why.
func session(ctx context.Context, opts Options, api, token string, threads *drive.Manager) error {
	conn, status, err := opts.Dial(ctx, channelURL(api), token)
	if err != nil {
		switch status {
		case http.StatusUnauthorized:
			return errRevoked
		case http.StatusForbidden:
			return errLocked
		}
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { _ = conn.Close(1000, "") }()

	hello, _ := json.Marshal(NewHello(opts.Version, opts.OS))
	if err := conn.Write(ctx, string(hello)); err != nil {
		return err
	}
	opts.Log("channel open")

	// Every entry not yet acked goes after the hello, in order; then each new one as it comes. sent is the next entry
	// of each thread this connection has not sent.
	sent := map[string]int{}
	// limits are read before the entries, and sent after them: the room takes one once it holds the turn's end.
	var limits []drive.LimitReport
	sendEntries := func() error {
		limits = threads.Limits()
		for _, n := range threads.Pending() {
			if next, ok := sent[n.Thread]; ok && n.Seq < next {
				continue
			}
			message, err := json.Marshal(NewThreadEntry(n))
			if err != nil {
				opts.Log("thread %s: entry %d not sent: %v", n.Thread, n.Seq, pathless.Bare(err))
				continue
			}
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			sent[n.Thread] = n.Seq + 1
		}
		return nil
	}
	// What a fetch brought, or why not (decision 0098): answered once, asked again by the room if lost.
	sendFetched := func() error {
		for _, f := range threads.Fetched() {
			message, _ := json.Marshal(NewThreadFetched(f.Thread, f.Command, f.Failure))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// Whether a terminal's session can be continued (decision 0099), with the project's id: never its folder.
	sendFound := func() error {
		for _, f := range threads.Found() {
			project, failure := projectAt(LoadLinks(opts.Home), f.Path), f.Failure
			if failure == "" && project == "" {
				// Unlinked while it was looked for.
				failure = "not-linked"
			}
			message, _ := json.Marshal(NewSessionFound(f.Command, project, failure))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// Then each thread's latest changes, and where its ship stands, that the room has not stored (decision 0088).
	reported, shipped, watched, limited := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	ran := map[string]int{}
	unsure := &unsureGate{}
	sendReports := func() error {
		for _, r := range threads.Reports() {
			if reported[r.Thread] == r.Rev {
				continue
			}
			message, _ := json.Marshal(NewThreadChanges(unsure.out(r)))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			reported[r.Thread] = r.Rev
		}
		for _, r := range threads.Ships() {
			if shipped[r.Thread] == r.Rev {
				continue
			}
			message, _ := json.Marshal(NewThreadShipState(r))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			shipped[r.Thread] = r.Rev
		}
		// Each watch, and why one stopped (decision 0110).
		for _, r := range threads.Watches() {
			if watched[r.Thread] == r.Rev {
				continue
			}
			message, _ := json.Marshal(NewWatchState(r))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			watched[r.Thread] = r.Rev
		}
		// Each usage limit a turn ended on, and why an order to resume was dropped (decision 0115).
		for _, r := range limits {
			if limited[r.Thread] == r.Rev {
				continue
			}
			message, _ := json.Marshal(NewThreadLimit(r))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			limited[r.Thread] = r.Rev
		}
		// The project's commands in each thread (decision 0123).
		for _, r := range threads.Runs() {
			if ran[r.Thread] == r.Rev {
				continue
			}
			message, _ := json.Marshal(NewThreadRuns(r))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			ran[r.Thread] = r.Rev
		}
		return nil
	}
	// What a watched thread, or one to resume, asks to do, asked once: a connection lost asks again at a later look.
	sendClaims := func() error {
		for _, c := range threads.Claims() {
			message, _ := json.Marshal(NewWatchClaim(c))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		for _, c := range threads.ResumeClaims() {
			message, _ := json.Marshal(NewResumeClaim(c))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		for _, d := range threads.DroppedSwitches() {
			message, _ := json.Marshal(NewSwitchDropped(d))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// What the leads' agents ask, and which idle leads have results to read (decision 0113): each asked once.
	// A helper's name goes only once this connection's server has said it takes it (decision 0126).
	namesTold := false
	sendHelpers := func() error {
		for _, a := range threads.HelperAsks() {
			message, _ := json.Marshal(NewHelperAsk(a, namesTold))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		for _, c := range threads.HelperClaims() {
			message, _ := json.Marshal(NewHelperClaim(c))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// A note an agent offers, and how many notes one was given (decision 0132): each said once, and only of a turn whose
	// command brought the notes, so an older server never hears of them.
	sendNotes := func() error {
		for _, r := range threads.NotesRead() {
			message, _ := json.Marshal(NewNotesRead(r))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		for _, a := range threads.NoteAsks() {
			message, _ := json.Marshal(NewNoteAsk(a))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// What the setup is of each thread whose worktree was just made (decision 0123): asked once a connection.
	sendSetups := func() error {
		for _, c := range threads.SetupClaims() {
			message, _ := json.Marshal(NewSetupClaim(c))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		}
		return nil
	}
	// Every watch is said again on a new connection: the room answers one it stopped while the machine was away.
	threads.Reconnected()
	if err := sendEntries(); err != nil {
		return err
	}
	if err := sendReports(); err != nil {
		return err
	}
	if err := sendHelpers(); err != nil {
		return err
	}
	if err := sendNotes(); err != nil {
		return err
	}
	if err := sendSetups(); err != nil {
		return err
	}

	// What the steps are writing, seldom enough to cost nothing. shown is what the room was last told of each thread: it
	// keeps nothing, so each ping makes it told again, for a page opened meanwhile.
	shown := map[string]drive.Progress{}
	var progressDue <-chan time.Time
	var progressAt time.Time
	showProgress := func() {
		if progressDue == nil {
			progressDue = time.After(opts.ProgressEvery - time.Since(progressAt))
		}
	}
	showProgress()

	reads := make(chan readResult, 1)
	go func() {
		for {
			text, err := conn.Read(ctx)
			select {
			case reads <- readResult{text, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	// The Git folders are scanned off the loop, so a slow disk never delays a ping; a scan asked for while one runs
	// starts again once it ends, so the report sent last is never older than the request.
	scan := newReport(ctx, func() gitfolders.Report { return opts.Scan() })
	scan.ask()
	// Which folder was used last is said only once this connection's server has asked (decision 0095): an older server
	// refuses the field.
	latest := false
	// So is that this machine has no place for helpers (MIM-218): an older server refuses the field, and closes the channel.
	helpersTold := false
	versionsTold := false
	// So are the agents: each is started to say what it is.
	agents := newReport(ctx, func() []drive.MachineAgent { return opts.Agents(ctx) })
	agents.ask()

	// The logos asked for are read off the loop too, one at a time (decision 0077). Asks past the buffer are dropped:
	// the room asks again on a later connection.
	logoAsks := make(chan Command, gitfolders.MaxFolders)
	logos := make(chan ProjectLogo)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ask := <-logoAsks:
				answer, err := logoOf(opts.Home, ask)
				if err != nil {
					opts.Log("a project's logo could not be read: %v", pathless.Bare(err))
					continue
				}
				select {
				case logos <- answer:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	// A project's issues are read off the loop, a few at a time: gh may take a while.
	issueAnswers, issueTurns := make(chan any), make(chan struct{}, 3)
	// So are an agent's list of commands and skills (decision 0111) and Claude Code's own notes (0133), on turns of their
	// own: a slow gh holds none of them.
	skillTurns := make(chan struct{}, 2)
	// And the open pull requests of several projects (decision 0138).
	pullTurns := make(chan struct{}, pullsAtOnce)

	ticker := time.NewTicker(opts.PingEvery)
	defer ticker.Stop()
	// Pull requests are read only while the room is reached, which answers before anything is done about them.
	watch := time.NewTicker(opts.WatchTick)
	defer watch.Stop()
	var pongDue <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-reads:
			if r.err != nil {
				var closed CloseError
				if errors.As(r.err, &closed) && closed.Code == CloseRevoked {
					return errRevoked
				}
				return r.err
			}
			if r.text == pong {
				pongDue = nil
				continue
			}
			command, err := ParseCommand(r.text)
			switch {
			case errors.Is(err, ErrUnknownCommand):
				// A newer server's message: not for this mima.
			case err != nil:
				opts.Log("a message from the server was refused: %v", pathless.Bare(err))
			case command.Type == "scan":
				latest = latest || command.Latest
				scan.ask()
			case command.Type == "agents-ask":
				helpersTold = helpersTold || command.AgentsHelpers
				namesTold = namesTold || command.AgentsHelperNames
				versionsTold = versionsTold || command.AgentsModelVersions
				agents.ask()
			case command.Type == "thread-changes-ack" && (command.Unsure && !unsure.told || command.Start && !unsure.startTold):
				runThreadCommand(opts, threads, command)
				var again []string
				if command.Unsure && !unsure.told {
					again = append(again, unsure.tell()...)
				}
				if command.Start && !unsure.startTold {
					again = append(again, unsure.tellStart()...)
				}
				for _, id := range again {
					threads.ReportAgain(id)
				}
			case command.Type == "release":
				opts.follow.offer(command.Release)
			case command.Type == "orders":
				threads.Orders(command.Orders)
			case command.Type == "links":
				if err := SaveLinks(opts.Home, command.Links); err != nil {
					opts.Log("could not keep the links: %v", pathless.Bare(err))
				} else {
					opts.Log("links: %d", len(command.Links))
				}
			case command.Type == "session-find":
				// Answered by what it found, not confirmed.
				opts.Log("session: find")
				threads.Find(command.ID, command.Session)
			case command.Type == "issues-list", command.Type == "issue-read":
				// Answered by what gh said, not confirmed. Neither the search nor anything of an issue is logged.
				opts.Log("issues: %s", command.Type)
				go func() {
					select {
					case issueTurns <- struct{}{}:
					case <-ctx.Done():
						return
					}
					answer := answerIssues(ctx, opts, command)
					<-issueTurns
					select {
					case issueAnswers <- answer:
					case <-ctx.Done():
					}
				}()
			case command.Type == "skills-list":
				// Answered by the list, not confirmed. Nothing of it is logged.
				opts.Log("skills: %s", command.Agent)
				go func() {
					select {
					case skillTurns <- struct{}{}:
					case <-ctx.Done():
						return
					}
					answer := answerSkills(ctx, opts, threads, command)
					<-skillTurns
					select {
					case issueAnswers <- answer:
					case <-ctx.Done():
					}
				}()
			case command.Type == "claude-notes-list":
				// Answered by the notes, not confirmed. Nothing of them is logged (decision 0133).
				opts.Log("claude notes: asked")
				go func() {
					select {
					case skillTurns <- struct{}{}:
					case <-ctx.Done():
						return
					}
					answer := answerClaudeNotes(ctx, opts, threads, command)
					<-skillTurns
					if answer == nil {
						return
					}
					select {
					case issueAnswers <- answer:
					case <-ctx.Done():
					}
				}()
			case command.Type == "pulls-list":
				// Answered project by project, not confirmed. Nothing of a pull request is logged (decision 0138).
				opts.Log("pulls: asked")
				go answerPulls(ctx, opts, command, pullTurns, func(answer PullsListed) {
					select {
					case issueAnswers <- answer:
					case <-ctx.Done():
					}
				})
			case command.Type == "thread-queue":
				// Answered by what waits, not confirmed: nothing of it is logged (decision 0130).
				// Written here: only this loop empties issueAnswers, so it would wait on itself for good.
				message, _ := json.Marshal(answerQueue(threads, command))
				if err := conn.Write(ctx, string(message)); err != nil {
					return err
				}
			case command.Type == "logo":
				select {
				case logoAsks <- command:
				default:
				}
			default:
				// Each returns at once: the turns run off the loop, so a ping is never late.
				taken := runThreadCommand(opts, threads, command)
				// A fetch is answered by what it brought, once it is done. What a lead no longer waits for is not taken: the
				// room, unanswered, undoes it.
				if taken && command.ID != "" && command.Type != "thread-fetch" {
					// Taken, now or the first time it came: the room stops waiting. Lost, it sends the command again.
					message, _ := json.Marshal(NewThreadConfirm(command))
					if err := conn.Write(ctx, string(message)); err != nil {
						return err
					}
				}
			}
		case <-threads.Changed():
			if err := sendEntries(); err != nil {
				return err
			}
			if err := sendReports(); err != nil {
				return err
			}
			if err := sendFetched(); err != nil {
				return err
			}
			if err := sendFound(); err != nil {
				return err
			}
			if err := sendClaims(); err != nil {
				return err
			}
			if err := sendHelpers(); err != nil {
				return err
			}
			if err := sendNotes(); err != nil {
				return err
			}
			if err := sendSetups(); err != nil {
				return err
			}
		case <-watch.C:
			// The resumes that are due first: a watch waits for them.
			threads.LookResumes()
			threads.LookWatches()
			threads.LookHelpers()
			if err := sendClaims(); err != nil {
				return err
			}
			if err := sendHelpers(); err != nil {
				return err
			}
		case <-threads.Progressed():
			showProgress()
		case <-progressDue:
			progressDue, progressAt = nil, time.Now()
			for _, p := range threads.Progress() {
				if shown[p.Thread] == p {
					continue
				}
				message, _ := json.Marshal(NewThreadProgress(p))
				if err := conn.Write(ctx, string(message)); err != nil {
					return err
				}
				shown[p.Thread] = p
			}
		case answer := <-issueAnswers:
			message, _ := json.Marshal(answer)
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		case answer := <-logos:
			message, _ := json.Marshal(answer)
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		case report := <-agents.ready:
			agents.done()
			if len(report) == 0 {
				continue
			}
			// A change of agent is refused to one the machine doesn't have, or no one is signed in to (decision 0131).
			threads.SawAgents(report)
			if helpersTold {
				report = withHelpers(report, threads.HelpersCan())
			}
			if !versionsTold {
				report = withoutVersions(report)
			}
			message, _ := json.Marshal(NewAgents(report))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
		case report := <-scan.ready:
			scan.done()
			if !latest {
				report = withoutLatest(report)
			}
			message, _ := json.Marshal(NewGitFolders(report))
			if err := conn.Write(ctx, string(message)); err != nil {
				return err
			}
			opts.Log("git folders reported: %d", len(report.Folders))
		case <-ticker.C:
			// `mima serve disable` or a new `enable` changed the token: this connection is not the machine's anymore.
			if creds, err := credentials.Load(opts.Home); err != nil || creds.RunnerToken != token {
				return errTokenChanged
			}
			// A message already read waits its turn: it may start one.
			if opts.Replaced() && threads.Idle() && len(reads) == 0 {
				if err := sendEntries(); err != nil {
					return err
				}
				return ErrReplaced
			}
			if err := conn.Write(ctx, ping); err != nil {
				return err
			}
			clear(shown)
			showProgress()
			if pongDue == nil {
				pongDue = time.After(opts.PongWait)
			}
		case <-pongDue:
			return errors.New("no pong")
		}
	}
}

// unsureGate holds back that files were left out of a comparison until this connection's server has said, on its acks,
// that it takes it (MIM-217): an older server refuses the field, and closes the channel. A report that went without it
// goes again then.
//
// The reason "no-start" waits the same way (MIM-244): until the server says it takes it, the report says "failed", and
// goes again then.
type unsureGate struct {
	told, startTold bool
	held, heldStart []string
}

// out is the report as this server may have it.
func (g *unsureGate) out(r drive.Report) drive.Report {
	if r.Changes.Unsure && !g.told {
		r.Changes.Unsure = false
		if !slices.Contains(g.held, r.Thread) {
			g.held = append(g.held, r.Thread)
		}
	}
	if r.Changes.Reason != nil && *r.Changes.Reason == "no-start" && !g.startTold {
		failed := "failed"
		r.Changes.Reason = &failed
		if !slices.Contains(g.heldStart, r.Thread) {
			g.heldStart = append(g.heldStart, r.Thread)
		}
	}
	return r
}

// tellStart says the server takes the reason "no-start", and returns the threads whose report went as "failed".
func (g *unsureGate) tellStart() []string {
	g.startTold = true
	held := g.heldStart
	g.heldStart = nil
	return held
}

// tell says the server takes it, and returns the threads whose report went without it.
func (g *unsureGate) tell() []string {
	g.told = true
	held := g.held
	g.held = nil
	return held
}

// withoutLatest is the report with no folder marked as used last, its own left as it was.
func withoutLatest(report gitfolders.Report) gitfolders.Report {
	report.Folders = slices.Clone(report.Folders)
	for i := range report.Folders {
		report.Folders[i].Latest = false
	}
	return report
}

// report is something slow the daemon reads off its loop, one at a time: asked for while one is read, it is read again
// after, so the one sent last is never older than the request. ask and done are the loop's.
type report[T any] struct {
	ctx            context.Context
	read           func() T
	ready          chan T
	reading, again bool
}

func newReport[T any](ctx context.Context, read func() T) *report[T] {
	return &report[T]{ctx: ctx, read: read, ready: make(chan T, 1)}
}

func (r *report[T]) ask() {
	if r.reading {
		r.again = true
		return
	}
	r.reading = true
	go func() {
		value := r.read()
		select {
		case r.ready <- value:
		case <-r.ctx.Done():
		}
	}()
}

// done follows a value taken from ready.
func (r *report[T]) done() {
	r.reading = false
	if r.again {
		r.again = false
		r.ask()
	}
}

// runThreadCommand hands a driven thread's command to the manager, logging only its type and thread. One that comes again
// changes nothing: a start by its thread's id, a message or a stop by the command's, an answer by its request's, and a
// mode is the same mode. It says whether the command was taken: only a helper's start or message may not be, when its lead
// no longer waits for it (decision 0113).
func runThreadCommand(opts Options, threads *drive.Manager, command Command) bool {
	switch command.Type {
	case "thread-start":
		if of := command.Helper; of != nil {
			opts.Log("thread %s: start, helper of %s", command.Thread, of.Lead)
			return threads.At(command.Level).Under(command.Rules).Noting(command.Noted).StartHelper(command.Thread, command.Path, *of, command.Ask,
				command.Agent, command.Text, command.Model, command.Mode)
		}
		opts.Log("thread %s: start", command.Thread)
		if command.Session != "" {
			threads.At(command.Level).Under(command.Rules).Noting(command.Noted).With(command.Attached).StartSession(command.Thread, command.Path, command.Session, command.Text, command.Model, command.Mode, command.Images...)
			break
		}
		if command.From != "" {
			threads.At(command.Level).Under(command.Rules).Noting(command.Noted).With(command.Attached).StartFrom(command.Agent, command.Thread, command.Path, command.Base, command.Text, command.Model, command.Mode, command.Images...)
			break
		}
		threads.At(command.Level).Under(command.Rules).Noting(command.Noted).Helping(command.Helpers).With(command.Attached).StartAgent(command.Agent, command.Thread, command.Path, command.Worktree, command.Text, command.Model, command.Mode, command.Images...)
	case "thread-fetch":
		opts.Log("thread %s: fetch", command.Thread)
		threads.Fetch(command.ID, command.Thread, command.Path, command.Branch, command.Base)
	case "thread-push":
		opts.Log("thread %s: push", command.Thread)
		threads.PushOnce(command.ID, command.Thread, command.Branch, command.Message)
	case "thread-send":
		opts.Log("thread %s: send", command.Thread)
		turns := threads.At(command.Level).Under(command.Rules).Noting(command.Noted)
		if command.Ask != "" {
			return turns.SendAsked(command.ID, command.Thread, command.Ask, command.Text, command.Model, command.Mode)
		}
		turns = turns.Helping(command.Helpers).With(command.Attached).To(command.Agent).Switching(command.Switch)
		if command.Now {
			turns.SteerOnce(command.ID, command.Thread, command.Text, command.Model, command.Mode, command.Images...)
			break
		}
		turns.SendOnce(command.ID, command.Thread, command.Text, command.Model, command.Mode, command.Images...)
	case "thread-now":
		opts.Log("thread %s: send a waiting message now", command.Thread)
		threads.At("").Under(command.Rules).NowOnce(command.ID, command.Thread, command.Waiting)
	case "thread-unsent-send":
		opts.Log("thread %s: send a message a restart left unsent", command.Thread)
		threads.At("").Under(command.Rules).Noting(command.Noted).UnsentOnce(command.ID, command.Thread, command.Waiting, true)
	case "thread-unsent-remove":
		opts.Log("thread %s: remove a message a restart left unsent", command.Thread)
		threads.At("").UnsentOnce(command.ID, command.Thread, command.Waiting, false)
	case "thread-rewind":
		opts.Log("thread %s: go back", command.Thread)
		threads.At(command.Level).Under(command.Rules).Noting(command.Noted).Helping(command.Helpers).With(command.Attached).RewindOnce(command.ID, command.Thread, command.To, command.Restore, command.Text, command.Model, command.Mode, command.Images...)
	case "thread-rewind-undo":
		opts.Log("thread %s: undo going back", command.Thread)
		threads.UndoOnce(command.ID, command.Thread, command.To)
	case "thread-stop":
		opts.Log("thread %s: stop", command.Thread)
		threads.StopOnce(command.ID, command.Thread)
	case "thread-answer":
		opts.Log("thread %s: answer", command.Thread)
		threads.Answer(command.Thread, command.Approval, command.Approve, command.Always)
	case "thread-reply":
		opts.Log("thread %s: reply", command.Thread)
		threads.Reply(command.Thread, command.Question, command.Answers)
	case "thread-rules":
		opts.Log("thread %s: rules", command.Thread)
		threads.Rule(command.Thread, command.Rules)
	case "thread-mode":
		opts.Log("thread %s: mode", command.Thread)
		threads.Mode(command.Thread, command.Mode)
	case "thread-ack":
		threads.Ack(command.Thread, command.Seq)
	case "thread-changes-ack":
		threads.AckChanges(command.Thread, command.Rev)
	case "thread-ship":
		opts.Log("thread %s: ship", command.Thread)
		threads.ShipOnce(command.ID, command.Thread, command.Order)
	case "thread-ship-ack":
		threads.AckShip(command.Thread, command.Rev)
	case "thread-merge":
		opts.Log("thread %s: merge", command.Thread)
		threads.MergeOnce(command.ID, command.Thread, command.Merge, command.At)
	case "thread-watch":
		opts.Log("thread %s: watch", command.Thread)
		threads.WatchOnce(command.ID, command.Thread, command.Watch)
	case "thread-watch-go":
		threads.Allow(command.Thread, command.Go)
	case "thread-helper-answer":
		threads.AnswerHelper(command.Thread, command.Answer)
	case "thread-note-answer":
		threads.AnswerNote(command.Thread, command.Ask, command.NoteOK)
	case "thread-helper-go":
		threads.Wake(command.Thread, command.Wake)
	case "thread-watch-ack":
		threads.AckWatch(command.Thread, command.Rev)
	case "thread-resume":
		threads.ResumeOnce(command.ID, command.Thread, command.Resume)
	case "thread-resume-go":
		threads.AllowResume(command.Thread, command.ResumeGo)
	case "thread-limit-ack":
		threads.AckLimit(command.Thread, command.Rev, command.Next)
	case "thread-setup":
		threads.Setup(command.Thread, command.Claim, command.Project, command.Setup)
	case "thread-run":
		opts.Log("thread %s: run a command", command.Thread)
		threads.RunOnce(command.ID, command.Thread, command.Run)
	case "thread-run-answer":
		opts.Log("thread %s: answer to a command", command.Thread)
		threads.AnswerRunOnce(command.ID, command.Thread, command.RunAnswer)
	case "thread-runs-ack":
		threads.AckRuns(command.Thread, command.Rev)
	case "thread-look":
		threads.Look(command.Thread)
	case "thread-rest":
		opts.Log("thread %s: rest", command.Thread)
		threads.Rest(command.Thread, command.Gone)
	}
	return true
}
