package drive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/cmdline"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
	"github.com/Zansuken/mimamori-agent/internal/ship"
	"github.com/Zansuken/mimamori-agent/internal/spool"
)

// stopGrace is how long a stopped turn gets to end on an interrupt before it is killed (Unix).
const stopGrace = 2 * time.Second

// waitTurns bounds how long StopAll and Close wait for the turns to end.
const waitTurns = 10 * time.Second

// Options are the manager's inputs. Links, Claude, Antigravity, Git, Now and Log are seams for the tests; zero values
// mean the real ones, except Links.
type Options struct {
	Home string
	// Links are the home-relative folders linked to a project on this machine (serve.LoadLinks): a thread starts in
	// one of them only.
	Links func() []string
	// Project is the id of the project linked at one of them, "" for none: what a command was agreed for (agreed.go).
	Project func(path string) string
	// Claude finds the `claude` executable. Default: on the PATH, else where its installers put it.
	Claude func() (string, error)
	// Antigravity finds `agy`, the same way (decision 0078).
	Antigravity func() (string, error)
	// Pi finds `pi`, the same way (decision 0080).
	Pi func() (string, error)
	// Codex finds `codex`, the same way (decision 0083).
	Codex func() (string, error)
	// OpenCode finds `opencode`, the same way (decision 0107).
	OpenCode func() (string, error)
	// Grok finds `grok`, the same way (decision 0108).
	Grok func() (string, error)
	// Flush starts a sender for what the hooks queued, FlushAfter a Grok turn: Grok ends what a hook started when
	// the hook returns, and the sender it leaves is stale only after spool.StaleAfter. Nil: nothing.
	Flush      func()
	FlushAfter time.Duration
	// Gh finds the member's `gh`, the same way: it opens the pull requests (decision 0088).
	Gh func() (string, error)
	// Image downloads an image of a thread's prompt (decision 0073), until ctx ends. Nil: no image can be had.
	Image func(ctx context.Context, thread, image string) ([]byte, error)
	// File opens the download of a file of a thread's prompt (decision 0119), until ctx ends. Nil: no file can be had.
	File func(ctx context.Context, thread, file string) (io.ReadCloser, error)
	// ClaudeConfig is Claude Code's configuration folder, where its transcripts are: CLAUDE_CONFIG_DIR, else
	// ~/.claude. A test's is its own.
	ClaudeConfig func() string
	// Git runs git with args; its error is git's first line on stderr.
	Git func(args ...string) error
	Now func() time.Time
	// Log says what happened, with thread ids and codes only. Nil: nothing.
	Log func(format string, args ...any)
}

// state is a thread's file, ~/.mimamori/threads/<id>.json.
type state struct {
	// Path is the home-relative folder the thread was started in, as the room sent it.
	Path string `json:"path,omitempty"`
	// Project is the one that folder was linked to then (agreed.go), "" for a thread a mima before this one started.
	Project  string `json:"project,omitempty"`
	Worktree bool   `json:"worktree"`
	// Dir is the folder its turns run in, once ready: the linked folder or its worktree.
	Dir string `json:"dir,omitempty"`
	// Next is the number of its next entry.
	Next int `json:"next"`
	// Running says a turn was running: found so at start, it ended with the daemon.
	Running bool `json:"running"`
	// Started says Claude Code's session exists: the next turn resumes it.
	Started bool `json:"started"`
	// Agent is the thread's, empty for Claude Code; Session is the id Antigravity gave its session (decision 0078).
	Agent   string `json:"agent,omitempty"`
	Session string `json:"session,omitempty"`
	// Fork is where the thread's session is still to be copied from, for a Claude Code thread that went back (rewind.go).
	Fork *place `json:"fork,omitempty"`
	// Continued says its worktree starts from a teammate's branch, fetched before the thread was (decision 0098).
	Continued bool `json:"continued,omitempty"`
	// Resume is the terminal's Claude Code session the thread continues, in a copy (decision 0099).
	Resume string `json:"resume,omitempty"`
	// Rules are the team's for it, as last given (rules.go, decision 0112).
	Rules *Rules `json:"rules,omitempty"`
	// SetupOwed says its worktree was made and the project's setup has not ended in it (setup.go).
	SetupOwed bool `json:"setupOwed,omitempty"`
	// Made is the commit its worktree was made at, written down before any agent was in it; "" for one made again, or by
	// a mima before this one (setup.go, leadChanged).
	Made string `json:"made,omitempty"`
	// Lost is a thread this machine did not know when a message came for it.
	Lost bool `json:"lost,omitempty"`
	// Handled are the ids of the last messages and stops taken (decision 0086): one that comes again runs nothing. A
	// message still in the queue is not among them, but it is on disk (Waiting): a daemon that starts holds it Unsent,
	// which counts as taken for a message that comes again.
	Handled []string `json:"handled,omitempty"`

	// Where its changes are counted from (changes.go): the branch its worktree was made from, and the commit, or the
	// snapshot of the project's folder, it started at. Branch is its worktree's when that was removed.
	Base   string `json:"base,omitempty"`
	From   string `json:"from,omitempty"`
	Branch string `json:"branch,omitempty"`
	// OnDisk says that From is a snapshot holding the files under a filter that is off as their bytes on disk (decision
	// 0113): not one an older mima made.
	OnDisk bool `json:"onDisk,omitempty"`
	// Rev numbers its reports of changes; Due says the room has not stored the latest.
	Rev int  `json:"rev,omitempty"`
	Due bool `json:"due,omitempty"`
	// At is when its last turn ended, in milliseconds; Rest, that it was archived or deleted since.
	At   int64  `json:"at,omitempty"`
	Rest string `json:"rest,omitempty"`
	// Ship is how its last ship went and its pull request (ship.go); ShipRev and ShipDue are as Rev and Due.
	Ship    *Ship `json:"ship,omitempty"`
	ShipRev int   `json:"shipRev,omitempty"`
	ShipDue bool  `json:"shipDue,omitempty"`
	// LevelModel is the OpenCode model a thinking level was set on, and LevelWas what its session had before: the
	// session keeps the effort, so it is put back once the member returns to the default (opencode.go, decision 0109).
	LevelModel string `json:"levelModel,omitempty"`
	LevelWas   string `json:"levelWas,omitempty"`
	// MergeSeen is the pull request as it was known when its merge failed (merge.go), nil when it wasn't.
	MergeSeen *seenPull `json:"mergeSeen,omitempty"`
	// Watch is the watch on its pull request (watch.go), Watched the events that gave a turn already; WatchOut what the
	// room has not stored of it, WatchRev and WatchDue as ShipRev and ShipDue.
	Watch    *watchState  `json:"watch,omitempty"`
	Watched  []string     `json:"watched,omitempty"`
	WatchOut *watchReport `json:"watchOut,omitempty"`
	WatchRev int          `json:"watchRev,omitempty"`
	WatchDue bool         `json:"watchDue,omitempty"`

	// A helper's (helpers.go): the thread it helps and its number there, the commit its worktree starts at, its task in a
	// line, the last reply of its last turn, and how that turn ended.
	Lead   string `json:"lead,omitempty"`
	Number int    `json:"number,omitempty"`
	Commit string `json:"commit,omitempty"`
	Task   string `json:"task,omitempty"`
	// Name is the one its lead gave it (decision 0126).
	Name  string `json:"name,omitempty"`
	Reply string `json:"reply,omitempty"`
	// Parts are the texts that stood at each result of the agent so far this turn, in order, and Banked says Reply is
	// the last of them (decision 0127). Both are empty for an agent whose turn ends at its first result.
	Parts  []string      `json:"parts,omitempty"`
	Banked bool          `json:"banked,omitempty"`
	Last   *helperResult `json:"last,omitempty"`
	// Long is the text before the one that stands that may be its report, Longest the length of the longest of them, and Top
	// that one when it isn't Long, for a turn of Claude Code's that ends with a short note (reports.go).
	Long    string `json:"long,omitempty"`
	Top     string `json:"top,omitempty"`
	Longest int    `json:"longest,omitempty"`
	// A lead's: its helpers' results it has not had, and Held, that they wait for its owner's next message.
	Results []helperResult `json:"results,omitempty"`
	// Given is, by helper, the kept report its agent was last given the first part of: later parts are of that one
	// (reports.go). 0 is one that could not be kept.
	Given map[int]int `json:"given,omitempty"`
	Held  bool        `json:"held,omitempty"`
	// Sending are the prompts of the messages given to the agent that it said nothing of yet (decision 0114): a daemon
	// that ends now leaves them unsure.
	Sending []Entry `json:"sending,omitempty"`
	// Limit is the usage limit its last turn ended on (resume.go), Parked the messages that waited then, LimitOut what the
	// room has not stored of it and LimitRev its number.
	Limit    *limitState  `json:"limit,omitempty"`
	Parked   []parked     `json:"parked,omitempty"`
	LimitOut *limitReport `json:"limitOut,omitempty"`
	LimitRev int          `json:"limitRev,omitempty"`
	// Handover is what the agent it changed to is given before its first message, until a turn of it ended well
	// (handover.go, decision 0131).
	Handover string `json:"handover,omitempty"`
	// NotesGiven is the digest of the notes its conversation was last given, or one of notesUnknown and notesGone,
	// "" for one never given any (memory_give.go).
	NotesGiven string `json:"notesGiven,omitempty"`
	// SaveWork names the agent a switch at a usage limit left, until what it changed is committed before the new agent's
	// first turn; Switched says a helper's next report tells its lead it changed agent; Withheld is the result of the
	// turn that met the limit, until the room says whether anything follows (switch.go).
	SaveWork string        `json:"saveWork,omitempty"`
	Switched bool          `json:"switched,omitempty"`
	Withheld *helperResult `json:"withheld,omitempty"`
	// Dropped are the command ids of switches dropped behind a turn that ended well, until the room is told (switch.go).
	Dropped    []string `json:"dropped,omitempty"`
	WithheldAt int64    `json:"withheldAt,omitempty"`
	// Left is when each agent this thread stopped on resets, in milliseconds: a switch never goes back to one before.
	Left map[string]int64 `json:"left,omitempty"`
	// Mode is the thread's mode as its owner last set it, the measure of a change of agent (decision 0131).
	Mode string `json:"mode,omitempty"`
	// Waiting is the queue as the file last held it (waiting.go, decision 0130): a daemon that starts moves it to Unsent,
	// the owner's messages that were not run and are run by no one until their owner says so.
	Waiting []parked `json:"waiting,omitempty"`
	Unsent  []parked `json:"unsent,omitempty"`
}

// maxHandled bounds Handled: the room sends a command again within seconds only, the member a little later.
const maxHandled = 64

type message struct {
	text, model, mode string
	// level is how hard the turn thinks, "" for the agent's own (decision 0109).
	level  string
	images []Image
	// files are saved for its turn, and its agent is told where (decision 0119).
	files []File
	// command is the id it came with, if any, and kept says it waited at a usage limit: it is on disk until its turn
	// starts (resume.go).
	command string
	kept    bool
	// watch says the watch of the pull request started it (watch.go), and resume that it was sent at the plan's reset
	// (resume.go).
	watch, resume bool
	// from is who wrote it when its owner did not, helpers that its agent may ask for some, and tools what its agent is
	// given for that, nil for nothing (helpers.go).
	from    string
	helpers bool
	tools   *toolServer
	// goesOn is the from of the turn a resume goes on with: what it leaves is then no more its owner's (resume.go).
	goesOn string
	// now numbers a message sent now (decision 0114), 0 for one only waiting. inherit says it was written to join the
	// running turn: as it is taken, it is given that turn's model, mode and level.
	now     int
	inherit bool
	// back is where the thread goes back to before it runs, nil for nowhere (rewind.go).
	back *backOrder
	// trouble is what a setup that failed right before it says to the agent (setup.go).
	trouble string
	// agent is the agent it goes to, when it came during a turn with a change of agent: decided as its turn comes
	// (decision 0131). "" keeps the thread's. switching says that change is the switch at a usage limit (switch.go).
	agent     string
	switching bool
	// offers says its command let the turn's agent offer a note (memory.go).
	offers bool
	// notes are what its turn gives its agent of its member's notes, nil for nothing, and front the block that goes before
	// the text for an agent with no other way (memory_give.go). No entry holds either.
	notes *turnNotes
	front string
}

type thread struct {
	id      string
	state   state
	journal []Numbered
	// known is what a handover is made of (known.go).
	known handKept
	queue []message
	// unparked says messages kept at a usage limit are in the queue: the file follows them (resume.go).
	unparked bool
	// busy is a turn running, or being set up.
	busy bool
	// sending are the messages going into the running turn, and port gives its agent one while it listens (steer.go);
	// nows numbers those sent now.
	sending []*steering
	port    func(*steering)
	nows    int
	// turnModel and turnLevel are the running turn's, and over says its end was written while its process goes on.
	turnModel, turnLevel string
	over                 bool
	stopping             bool
	cmd                  *exec.Cmd
	done                 chan struct{}
	// left is what its turns left running (stands.go).
	left leftRunning
	// mode is the running turn's permission mode, as the member last set it. live is the one Claude Code is known to be
	// in, and refused a turn stopped because it would not take a stricter one.
	mode, live string
	// picked is the mode the member set that the running turn does not run in, for an agent that keeps its own to the
	// turn's end; "" for none.
	picked  string
	refused bool
	// barred says the running turn was ended because the team no longer allows the agent (rules.go).
	barred bool
	// stdin is the running turn's, and asks the requests it waits on, the first one shown (approvals.go).
	stdin *feeder
	asks  []ask
	// acp is an Antigravity turn's connection, and prompting says its prompt was sent and has not ended.
	acp       *acp.Client
	prompting bool
	// denied: a request of the running Grok turn was refused (grok.go).
	denied bool
	// codexTurn is a Codex turn's id, once Codex has started it (codex.go).
	codexTurn string
	// progress is what the running step is writing, nil when unknown (progress.go).
	progress *Progress
	// cancel ends the download of the turn's images, while one runs.
	cancel context.CancelFunc
	// masker remembers what was masked in the thread, so a value masked once never leaves later (kept in memory only).
	masker mask.Masker

	// changes is its latest report, and acked the last rev the room stored (changes.go).
	changes    *Changes
	acked      int
	comparedAt time.Time
	// reporting is a comparison running, again one asked for meanwhile, cleaning its worktree being removed.
	reporting, again, cleaning bool
	// beginning is its folder just made and its start not known yet: a comparison asked for meanwhile runs after.
	beginning bool
	// shipping is a ship running, which stopShip ends (ship.go).
	shipping bool
	stopShip context.CancelFunc
	// tree is held while its folder is made ready or removed.
	tree sync.Mutex
	// lookAt is the watch's next look, lookDue one due at once; looking says one runs, claim what it asked the room, and
	// watchPushing that the running ship is the watch's (watch.go).
	lookAt       time.Time
	lookDue      bool
	looking      bool
	claim        *claimed
	watchPushing bool

	// key is what the running turn's agent asks for helpers with, and asking what it waits on. quiet says a helper's end is
	// not for its lead. wakeClaim is what a lead asked the room for its results, made again after wakeAt (helpers.go).
	key       string
	asking    []*asking
	quiet     bool
	wakeClaim *claimedWake
	wakeAt    time.Time
	// partsRead are the later parts of its helpers' reports that the running turn read, by their fence, with what its thread
	// says in their place (reports.go).
	partsRead map[string]string
	wakeWait  time.Duration
	// telling are the results the turn being set up tells, until its agent has them.
	telling []helperResult
	// offering is the note its running turn's agent offers, while the room answers (memory.go).
	offering *noteAsking
	// leads says key may ask for helpers. offer is the name of the running turn's server when its agent may offer a note,
	// and offered that it did (memory_offer.go).
	leads   bool
	offer   string
	offered bool
	// giving are the notes its agent is about to be given, and asked the number of the running turn's prompt
	// (memory_give.go).
	giving *turnNotes
	// memory is its member's notes for it as last sent, nil while no command brought them (memory.go). In memory only.
	memory []string
	asked  int
	// hit is the usage limit the running turn ended on, a zero time when its reset is unknown; resuming says its turns
	// began with a resume. resumeAsked is when the room was asked for one, resumeSent that the question left, and
	// resumeNext when to ask again after a no (resume.go).
	hit         *time.Time
	resuming    bool
	resumeAsked time.Time
	resumeSent  bool
	resumeNext  time.Time

	// points are where it can go back to (rewind.go). moved says the running turn's prompt was given to the agent, and went
	// that the order it came with, to go back, was followed. While rewinding, its files may be put back: nothing ships.
	points                 points
	moved, went, rewinding bool

	// runs are the last of each of the project's commands, lives those whose command is there, by its key (runs.go), and
	// setting the turn that waits for the setup (setup.go).
	runs    runs
	lives   map[string]*live
	setting *setting
}

// Manager runs the machine's driven threads. It lives as long as the daemon, across connections: its entries wait in
// the journal until the room acks them.
type Manager struct {
	opts    Options
	mu      sync.Mutex
	threads map[string]*thread
	// seen is what the machine last said of its agents (handover.go).
	seen map[string]MachineAgent
	// ordered says the room said the member keeps an order of agents on (switch.go): only then does a helper's report wait
	// for the room's ack at a limit. Unknown until it says, as after a restart while offline: false.
	ordered bool
	// notesRead are the notes given to agents that the room was not told of yet, and claudeHelp whether the Claude Code
	// found at claudeHelpOf can read its instructions again (memory_give.go).
	notesRead    []NotesRead
	claudeHelp   bool
	claudeHelpOf claudeProgram
	changed      chan struct{}
	// progressed is signalled when a step's progress changed.
	progressed chan struct{}
	// fetching are the threads whose branch is being fetched, brought the repository it was fetched into until they
	// start, and fetched the answers not yet taken (continue.go).
	fetching map[string]bool
	brought  map[string]string
	fetched  []Fetched
	// finding counts the sessions being looked for, and found are the answers not yet taken (session.go).
	finding int
	found   []Found
	turns   sync.WaitGroup
	closing bool
	// keys are the running leads', by the key of their turn, and tools where their agents reach this daemon, once one has
	// needed it (helpers_socket.go).
	keys  map[string]string
	tools *toolSocket
	// linger is lingerAfterTasks, shorter in tests.
	linger time.Duration
	// setupTime, runTime, runPulse and setupAnswer are the constants of their names, shorter in tests.
	setupTime, runTime, runPulse, setupAnswer time.Duration
	// ctx ends when the daemon stops.
	ctx    context.Context
	cancel context.CancelFunc
}

// Open loads the machine's threads, and ends `failed` each turn the daemon was running when it stopped.
func Open(opts Options) (*Manager, error) {
	if opts.Links == nil {
		opts.Links = func() []string { return nil }
	}
	if opts.Project == nil {
		opts.Project = func(string) string { return "" }
	}
	if opts.Claude == nil {
		home := opts.Home
		opts.Claude = func() (string, error) { return FindClaude(home) }
	}
	if opts.Antigravity == nil {
		home := opts.Home
		opts.Antigravity = func() (string, error) { return FindAntigravity(home) }
	}
	if opts.Pi == nil {
		home := opts.Home
		opts.Pi = func() (string, error) { return FindPi(home) }
	}
	if opts.Grok == nil {
		home := opts.Home
		opts.Grok = func() (string, error) { return FindGrok(home) }
	}
	if opts.FlushAfter == 0 {
		opts.FlushAfter = spool.StaleAfter + time.Second
	}
	if opts.OpenCode == nil {
		home := opts.Home
		opts.OpenCode = func() (string, error) { return FindOpenCode(home) }
	}
	if opts.Codex == nil {
		home := opts.Home
		opts.Codex = func() (string, error) { return FindCodex(home) }
	}
	if opts.Gh == nil {
		home := opts.Home
		opts.Gh = func() (string, error) { return ship.FindGh(home) }
	}
	if opts.Image == nil {
		opts.Image = func(context.Context, string, string) ([]byte, error) { return nil, errors.New("no download") }
	}
	if opts.ClaudeConfig == nil {
		home := opts.Home
		opts.ClaudeConfig = func() string {
			if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
				return dir
			}
			return filepath.Join(home, ".claude")
		}
	}
	if opts.Git == nil {
		opts.Git = runGit
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = func(string, ...any) {}
	}
	m := &Manager{opts: opts, threads: map[string]*thread{}, changed: make(chan struct{}, 1), progressed: make(chan struct{}, 1),
		fetching: map[string]bool{}, brought: map[string]string{}, keys: map[string]string{}, linger: lingerAfterTasks,
		setupTime: setupTime, runTime: runTime, runPulse: runPulse, setupAnswer: setupAnswer}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	dir := m.dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The notes of a turn that a daemon which died was running.
	_ = os.RemoveAll(m.notesDir())
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var broken []*thread
	// cut are those that were going back.
	cut := map[*thread]bool{}
	// started are the processes of commands a daemon that crashed left.
	var started []cmdline.Member
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		t := &thread{id: id}
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil || json.Unmarshal(raw, &t.state) != nil {
			opts.Log("thread %s: unreadable state", id)
			continue
		}
		if t.state.At == 0 {
			// From before its time was kept.
			t.state.At = opts.Now().UnixMilli()
			if info, err := file.Info(); err == nil {
				t.state.At = info.ModTime().UnixMilli()
			}
		}
		t.unsentOf()
		t.journal = m.readJournal(t)
		m.loadKnown(t)
		m.loadPoints(t)
		started = append(started, m.loadRuns(t)...)
		m.threads[id] = t
		// What was given when the last daemon ended: nothing says the agent has it, so it is not sent again.
		sent := t.state.Sending
		t.state.Sending = nil
		for _, entry := range sent {
			entry.At, entry.Sent = stamp(m.opts.Now()), SentUnsure
			m.emit(t, entry)
		}
		cut[t] = m.cutGoing(t)
		if t.state.Running {
			t.state.Running = false
			if t.state.Watch != nil {
				t.state.Watch.Push = false
			}
			m.emit(t, turnEntry(m.opts.Now(), StatusFailed, serveStopped))
			m.turnFailed(t)
			opts.Log("thread %s: turn ended with the daemon", id)
			t.state.Due = true
			broken = append(broken, t)
		}
		if t.state.Ship.running() {
			next := *t.state.Ship
			next.Failure = &ShipFailure{ship.Failed, shipStopped}
			m.setShip(t, next)
			opts.Log("thread %s: ship ended with the daemon", id)
		}
		if t.state.Ship.merging() {
			next := *t.state.Ship
			merge := *next.Merge
			merge.Failure = &ShipFailure{ship.Failed, mergeStopped}
			next.Merge = &merge
			t.state.MergeSeen = nil
			m.setShip(t, next)
			opts.Log("thread %s: merge ended with the daemon", id)
		}
		if t.state.Due {
			m.report(t)
		}
	}
	cmdline.End(started)
	// Once every thread is known: a helper cut with the daemon is told to its lead.
	for _, t := range broken {
		m.ended(t, StatusFailed, serveStopped, true, false, cut[t] || t.points.Left != nil, false)
	}
	return m, nil
}

// pending says whether a turn runs, or is being set up, and how many messages come after it or into it: the one place
// that reads both.
func (t *thread) pending() (running bool, waiting int) { return t.busy, len(t.queue) + len(t.sending) }

// handled tells whether the thread took the message or stop with this id, or holds it to take.
func (t *thread) handled(command string) bool {
	if command == "" {
		return false
	}
	return slices.Contains(t.state.Handled, command) ||
		slices.ContainsFunc(t.state.Unsent, func(p parked) bool { return p.Command == command }) ||
		slices.ContainsFunc(t.queue, func(msg message) bool { return msg.command == command }) ||
		slices.ContainsFunc(t.sending, func(s *steering) bool { return s.msg.command == command })
}

// take remembers the id, on disk with the next save.
func (t *thread) take(command string) {
	if command == "" {
		return
	}
	if slices.Contains(t.state.Handled, command) {
		return
	}
	t.state.Handled = append(t.state.Handled, command)
	if extra := len(t.state.Handled) - maxHandled; extra > 0 {
		t.state.Handled = slices.Delete(t.state.Handled, 0, extra)
	}
}

// Changed is signalled when an entry is added, or a report made: Pending or Reports then holds it.
func (m *Manager) Changed() <-chan struct{} { return m.changed }

// Pending is every entry not yet acked, each thread's in order.
func (m *Manager) Pending() []Numbered {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Numbered
	for _, id := range m.ids() {
		all = append(all, m.threads[id].journal...)
	}
	return all
}

// ids are the threads', in order. Called with the lock held.
func (m *Manager) ids() []string {
	ids := make([]string, 0, len(m.threads))
	for id := range m.threads {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Idle tells whether no turn, no ship, no fetch and no command runs, and no message waits for a turn, in any thread.
func (m *Manager) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.fetching) > 0 || m.finding > 0 {
		return false
	}
	for _, t := range m.threads {
		if t.busy || t.shipping || len(t.lives) > 0 {
			return false
		}
	}
	return true
}

// Start begins a thread in the folder linked at path (home-relative), or in a new worktree made from it, with its
// first prompt. A thread already on this machine is left as it is.
func (m *Manager) Start(id, path string, worktree bool, prompt, model, mode string, images ...Image) {
	m.StartAgent("", id, path, worktree, prompt, model, mode, images...)
}

// StartAgent is Start with the thread's agent, "" being Claude Code.
func (m *Manager) StartAgent(agent, id, path string, worktree bool, prompt, model, mode string, images ...Image) {
	m.At("").StartAgent(agent, id, path, worktree, prompt, model, mode, images...)
}

func (t Turns) StartAgent(agent, id, path string, worktree bool, prompt, model, mode string, images ...Image) {
	t.start(id, state{Agent: agent, Path: path, Worktree: worktree, Rules: t.rules},
		message{text: prompt, model: model, mode: mode, level: t.level, images: images, files: t.files, helpers: t.helpers})
}

// StartFrom is StartAgent for a thread that continues another: its new worktree starts from the branch Fetch brought,
// and its changes are counted from base, or without one from the linked folder's branch.
func (m *Manager) StartFrom(agent, id, path, base, prompt, model, mode string, images ...Image) {
	m.At("").StartFrom(agent, id, path, base, prompt, model, mode, images...)
}

func (t Turns) StartFrom(agent, id, path, base, prompt, model, mode string, images ...Image) {
	t.start(id, state{Agent: agent, Path: path, Worktree: true, Continued: true, Base: base, Rules: t.rules},
		message{text: prompt, model: model, mode: mode, level: t.level, images: images, files: t.files})
}

func (at Turns) start(id string, from state, msg message) {
	m := at.m
	if from.Agent == AgentClaude {
		from.Agent = ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	if _, ok := m.threads[id]; ok {
		m.opts.Log("thread %s: already started", id)
		return
	}
	delete(m.brought, id)
	from.Project = m.opts.Project(from.Path)
	t := &thread{id: id, state: from}
	at.note(t, &msg)
	m.threads[id] = t
	m.begin(t, msg)
}

// Send is the member's next message: it waits for the running turn if any, else starts a turn.
func (m *Manager) Send(id, text, model, mode string, images ...Image) {
	m.SendOnce("", id, text, model, mode, images...)
}

// SendOnce is Send for a message that came with the command's id: one already taken runs nothing.
func (m *Manager) SendOnce(command, id, text, model, mode string, images ...Image) {
	m.At("").SendOnce(command, id, text, model, mode, images...)
}

func (at Turns) SendOnce(command, id, text, model, mode string, images ...Image) {
	at.send(command, id, message{text: text, model: model, mode: mode, images: images, files: at.files})
}

// send takes a message: into the queue or the running turn, or as the start of one.
func (at Turns) send(command, id string, msg message) {
	at.m.mu.Lock()
	defer at.m.mu.Unlock()
	at.sendLocked(command, id, msg)
}

// sendLocked is send with the lock held.
func (at Turns) sendLocked(command, id string, msg message) {
	m := at.m
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if !ok {
		t = &thread{id: id, state: state{Lost: true}}
		m.threads[id] = t
	}
	if t.handled(command) {
		m.opts.Log("thread %s: message already taken", id)
		return
	}
	msg.command, msg.level, msg.helpers, msg.switching = command, at.level, at.helpers, at.switching
	at.note(t, &msg)
	// To another agent (decision 0131): handed over before anything else, or refused with its reason under the message.
	// A turn that started since the server let it through is never written into: the message waits with its change, which
	// is decided as its turn comes (changeAt).
	if to := cmp.Or(at.agent, msg.agent); to != "" && to != agentOf(t) && !t.busy {
		// Judged under the rules that came with it, the latest.
		m.rule(t, at.rules)
		if why := m.switchRefusal(t, to, msg.mode, msg.text, false, msg.switching); why != "" {
			m.opts.Log("thread %s: the agent didn't change", id)
			t.take(command)
			m.emit(t, m.promptEntry(t, msg))
			m.emit(t, turnEntry(m.opts.Now(), StatusFailed, why))
			// No turn follows: a helper's lead hears of the limit now (switch.go).
			m.release(t)
			m.save(t)
			return
		}
		m.opts.Log("thread %s: changes agent", id)
		was := agentOf(t)
		m.changeAgent(t, to, msg.mode)
		m.refit(t, was, msg)
		if msg.switching {
			m.switched(t, was)
		}
	} else if to != "" && to != agentOf(t) {
		msg.agent = to
	}
	// Its owner writes: what its helpers did may start a turn again.
	t.wakeAt, t.wakeWait, t.wakeClaim = time.Time{}, 0, nil
	if t.state.Held {
		t.state.Held = false
		m.save(t)
	}
	// The rules that came with it are the latest: what runs and waits follows them. The message itself is judged as its
	// turn starts, and refused rather than lowered.
	m.rule(t, at.rules)
	// A message that joins the running turn changes nothing of it. One in a mode the team forbids does not join: it
	// waits, and is refused as any other.
	joins := msg.inherit && t.busy && command != "" && !t.outruled(msg.mode)
	if msg.mode == "plan" && !joins {
		m.unwatch(t)
	}
	if joins {
		// Once and for all: run on its own after all, it is as this turn was, whatever runs before it.
		msg.model, msg.level, msg.inherit = t.turnModel, t.turnLevel, false
		msg.mode = t.state.Rules.lowered(t.state.Agent, cmp.Or(t.picked, t.mode))
		m.noUndo(t)
		m.steer(t, msg)
		return
	}
	msg.inherit = false
	switch {
	case msg.back == nil:
		m.noUndo(t)
	case t.busy:
		// Refused as its turn comes, once what runs has ended.
		msg.back.late = backBusy
	case t.shipping:
		msg.back.late = backShipping
	case m.helped(t):
		msg.back.late = backHelped
	}
	if t.busy {
		t.queue = append(t.queue, msg)
		// On disk with it: a daemon that restarts shows it unsent, and runs nothing (decision 0130).
		m.save(t)
		return
	}
	// What waited when the plan's limit was reached goes first (resume.go), unless the thread goes back: it is taken back
	// then, unsent (rewind.go).
	if msg.back == nil {
		if waiting := t.unpark(msg.mode, msg.helpers); len(waiting) > 0 {
			t.queue = append(waiting[1:], msg)
			m.begin(t, waiting[0])
			return
		}
	}
	// Kept on disk with the turn's start: a crash loses both or neither.
	t.take(command)
	m.begin(t, msg)
}

// Stop ends the thread's running turn, `stopped`, and drops the messages waiting after it.
// With nothing running, a start or a message may have been lost on the way while the room counts the thread working:
// the thread is told its turn stopped, so the member can always end it.
func (m *Manager) Stop(id string) { m.StopOnce("", id) }

// StopOnce is Stop with the command's id: one already taken never ends a turn started since.
func (m *Manager) StopOnce(command, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if ok && t.handled(command) {
		m.opts.Log("thread %s: stop already taken", id)
		return
	}
	if ok {
		// The owner's stop ends the watch too (MIM-137), and a planned resume.
		m.unwatch(t)
		m.forgetResume(t)
	}
	// So it does its helpers (MIM-135). The stop of a thread being deleted, which its own id names, leaves them be.
	helped := ok && command != id && m.halt(t)
	if ok && t.busy {
		t.take(command)
		m.stop(t)
		m.save(t)
		return
	}
	if helped {
		// Only they were running: nothing of its own stopped.
		t.take(command)
		m.save(t)
		return
	}
	if !ok {
		t = &thread{id: id, state: state{Lost: true}}
		m.threads[id] = t
	}
	t.take(command)
	m.emit(t, turnEntry(m.opts.Now(), StatusStopped, ""))
}

func (m *Manager) stop(t *thread) {
	if t == nil || !t.busy {
		return
	}
	t.stopping = true
	// Dropped for good: one of them that comes again must not run after the stop.
	for _, msg := range t.queue {
		t.take(msg.command)
	}
	t.queue = nil
	m.save(t)
	// What the agent was not sent goes as the queue does; what it was is for the turn's end to say.
	for _, s := range slices.Clone(t.sending) {
		if !s.sent {
			t.drop(s)
			t.take(s.msg.command)
		}
	}
	if t.unparked {
		m.save(t)
	}
	t.port = nil
	m.resolveAll(t, leadHalted)
	if t.cancel != nil {
		t.cancel()
	}
	if t.cmd != nil {
		m.driver(t).interrupt(t)
	}
}

// StopAll stops every running turn, ship and command, and waits for them to end: driving was turned off on this machine.
func (m *Manager) StopAll() {
	m.mu.Lock()
	for _, t := range m.threads {
		m.unwatch(t)
		m.halt(t)
		m.forgetResume(t)
		m.endRuns(t, whyDrivingOff)
		m.stop(t)
		if t.stopShip != nil {
			t.stopShip()
		}
	}
	m.mu.Unlock()
	m.wait()
}

// Close kills the running turns without ending them: the daemon is stopping, and the next one marks them failed. The
// commands end with it.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	m.cancel()
	m.closeTools()
	for _, t := range m.threads {
		t.queue, t.port = nil, nil
		m.resolveAll(t, turnOver)
		m.endRuns(t, whyDaemon)
		if t.cancel != nil {
			t.cancel()
		}
		if t.cmd != nil {
			go killTree(t.cmd, t.done)
		}
	}
	m.mu.Unlock()
	m.wait()
}

func (m *Manager) wait() {
	done := make(chan struct{})
	go func() {
		m.turns.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(waitTurns):
	}
}

// Ack drops the thread's entries up to seq from the journal: the room stored them.
func (m *Manager) Ack(id string, seq int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok {
		return
	}
	kept := t.journal[:0:0]
	for _, n := range t.journal {
		if n.Seq > seq {
			kept = append(kept, n)
		}
	}
	if len(kept) == len(t.journal) {
		return
	}
	t.journal = kept
	if err := m.writeJournal(t); err != nil {
		m.opts.Log("thread %s: could not trim the journal: %v", t.id, pathless.Bare(err))
	}
}

// begin starts the turns of t with msg first. Called with the lock held.
func (m *Manager) begin(t *thread, msg message) {
	t.busy = true
	t.mode, t.picked, t.turnModel, t.turnLevel = msg.mode, "", msg.model, msg.level
	t.state.Mode = msg.mode
	t.rewinding = t.willRewind(msg)
	t.stopping = false
	t.state.Running = true
	t.state.Rest = ""
	// The limit is the last turn's: a new one ends its order too (resume.go).
	t.state.Limit, t.state.LimitOut, t.resumeAsked, t.resuming = nil, nil, time.Time{}, msg.resume
	// This turn reports to the lead: the one that met the limit has nothing more to say.
	t.state.Withheld = nil
	if w := t.state.Watch; w != nil {
		w.Turn = msg.watch
	}
	t.wakeClaim = nil
	m.save(t)
	m.tighten(t)
	m.turns.Add(1)
	go m.run(t, msg)
}

// run plays turns until the thread's queue is empty.
func (m *Manager) run(t *thread, msg message) {
	defer m.turns.Done()
	for {
		t.left.look()
		status, failure := m.turn(t, msg)
		loose, left := m.ending(t, status)
		t.left.look()
		m.mu.Lock()
		t.rewinding = false
		t.cmd, t.done, t.stdin, t.asks, t.acp, t.prompting, t.denied = nil, nil, nil, nil, nil, false, false
		hit := t.hit
		t.hit = nil
		if status != StatusFailed || t.refused || t.stopping || t.barred {
			hit = nil
		}
		if hit != nil {
			// Read by whoever the thread is shared with, and by its lead: what other failures say too, never the agent's own
			// words, which may name its plan or the reset (decision 0115).
			failure = m.driver(t).noResult()
		}
		if t.refused {
			t.refused = false
			status, failure = StatusFailed, modeRefused
		}
		if m.closing {
			// Left running: the next daemon ends it failed. What it replied is kept for a handover (known.go).
			m.saveKnown(t)
			m.mu.Unlock()
			return
		}
		if t.stopping {
			status, failure = StatusStopped, ""
		}
		if t.barred {
			t.barred = false
			status, failure = StatusFailed, m.barredWords(t)
		}
		m.settleSent(t)
		// The agent it changed to has its conversation now, whatever became of the turn: the handover was read (decision
		// 0131).
		if t.state.Handover != "" && m.conversationOpen(t, status) {
			t.state.Handover = ""
			if agentOf(t) != AgentClaude {
				// Told once. Claude Code's own turn said how many it has now.
				t.left.hadTasks(0)
			}
		}
		// Written already when the process went on past it and then ended well.
		written := t.over && status == StatusDone
		t.over = false
		if w := t.state.Watch; w != nil {
			// Only what a turn that ended well left is pushed, once no other one waits. One its owner did not start, on its
			// helpers' results or for its lead, pushes nothing by itself: it goes with the next push (decision 0113). Nor
			// does the resume of such a turn.
			w.Push, t.lookDue = status == StatusDone && msg.startedBy() == "", true
		}
		m.untold(t)
		if status == StatusFailed {
			m.turnFailed(t)
		}
		number := t.state.Next
		if !written {
			m.emit(t, turnEntry(m.opts.Now(), status, failure))
			m.opts.Log("thread %s: turn %s", t.id, status)
		}
		if hit != nil && t.state.Next > number {
			m.limited(t, number, *hit, msg.startedBy())
		}
		t.state.At = m.opts.Now().UnixMilli()
		t.state.Due = t.state.Dir != ""
		m.report(t)
		// Stop emptied the queue: what is there came after it, and runs.
		t.stopping = false
		if status == StatusDone {
			m.dropSwitches(t)
		}
		if len(t.queue) == 0 {
			t.busy, t.queue, t.resuming = false, nil, false
			t.state.Running = false
			m.save(t)
			t.unparked = false
			m.ended(t, status, failure, loose, left, msg.back != nil, hit != nil)
			m.wake(t)
			m.clean(t)
			m.mu.Unlock()
			return
		}
		if next := t.queue[0]; next.back == nil && !t.unparked {
			// Written while the thread was to go back, and it did not.
			t.queue = append(t.unpark(next.mode, next.helpers), t.queue...)
		}
		// What it said before the next turn begins is still its report to the lead (decision 0127).
		if status == StatusStopped || msg.back != nil {
			t.state.Parts = nil
			t.forgetLong()
		} else {
			m.bank(t)
		}
		msg, t.queue = t.queue[0], t.queue[1:]
		// What was stopped without a word to the lead is over: how this one ends counts.
		t.mode, t.picked, t.turnModel, t.turnLevel, t.quiet = msg.mode, "", msg.model, msg.level, false
		t.rewinding = t.willRewind(msg)
		if w := t.state.Watch; w != nil {
			w.Turn = msg.watch
		}
		t.take(msg.command)
		m.save(t)
		m.tighten(t)
		m.mu.Unlock()
	}
}

// turn runs one turn: its prompt entry, its folder made ready if need be, then its agent's process. It
// says how the turn ended, and why if it failed.
func (m *Manager) turn(t *thread, msg message) (string, string) {
	m.mu.Lock()
	// A change of agent that waited for this turn: the thread is between turns now (decision 0131).
	if why := m.changeAt(t, msg); why != "" {
		if !m.closing {
			m.emit(t, m.promptEntry(t, msg))
		}
		m.mu.Unlock()
		return StatusFailed, why
	}
	refusal := m.fits(t)
	// The member, or its rules, may have changed it since the message was taken.
	msg.mode = t.mode
	st := t.state
	if msg.back == nil {
		m.noUndo(t)
	}
	m.mu.Unlock()
	// A switch at a usage limit: what the stopped agent changed is committed before the new one reads anything.
	m.saveWork(t)
	if msg.back != nil {
		if why := m.goBack(t, msg, refusal); why != "" {
			m.mu.Lock()
			defer m.mu.Unlock()
			if !m.closing {
				m.emit(t, m.promptEntry(t, msg))
			}
			if why == refusal {
				return StatusFailed, refusal
			}
			return StatusFailed, notBack
		}
		m.mu.Lock()
		st = t.state
		m.mu.Unlock()
	}
	// Until its copy is made, a continued thread's agent remembers only the terminal session, and the masker, in memory
	// alone, may be new: it learns from that session before anything is sent (decision 0099).
	if st.Resume != "" && !st.Started {
		m.learn(t, st.Resume)
	}
	// A continued session's last message and reply come before the member's first one here.
	var gone error
	if st.Resume != "" && st.Dir == "" {
		gone = m.takeUp(t, st, msg)
	}
	m.mu.Lock()
	// Read again: the rules may have lowered it since.
	refusal = m.fits(t)
	msg.mode = t.mode
	seq := t.state.Next
	t.asked = seq
	m.emit(t, m.promptEntry(t, msg))
	// Asked on its owner's own words, before anything joins them.
	command := isCommand(msg.text)
	st = t.state
	m.mu.Unlock()
	if st.Lost {
		return StatusFailed, notHere
	}
	if st.Agent != "" && !ValidAgent(st.Agent) {
		// A newer mima's thread, after this one was put back.
		return StatusFailed, unknownAgent
	}
	if gone != nil {
		return StatusFailed, gone.Error()
	}
	if refusal != "" {
		return StatusFailed, refusal
	}
	dir, failure := m.ready(t, st)
	if failure != "" {
		return StatusFailed, failure
	}
	var on bool
	if msg.trouble, on = m.setUp(t); !on {
		return StatusStopped, ""
	}
	// The agent it changed to reads the handover first (decision 0131): not in the prompt the thread shows.
	msg.text = m.handed(t, dir) + msg.text
	m.notes(t, msg, seq, dir)
	defer m.noted(t)
	msg.tools = m.giveTools(t, msg)
	defer m.takeTools(t, msg.tools)
	defer m.giveNotes(t, &msg, command)()
	for {
		status, failure := m.driver(t).turn(t, msg, dir)
		if status != statusOutruled {
			if status == StatusFailed && msg.front != "" {
				// They were in the message, which the agent may never have had.
				m.mu.Lock()
				t.notesLost()
				m.save(t)
				m.mu.Unlock()
			}
			if failure == noCopy {
				m.returned(t)
			}
			return status, failure
		}
		// The team's rules got stricter while it was made ready, and nothing was asked of the agent: it is made ready
		// again, in the mode they leave.
		m.mu.Lock()
		t.cmd, t.done, t.stdin, t.asks, t.acp = nil, nil, nil, nil, nil
		refusal = m.fits(t)
		msg.mode = t.mode
		m.mu.Unlock()
		if refusal != "" {
			return StatusFailed, refusal
		}
	}
}

// promptEntry is a message's prompt. Called with the lock held.
func (m *Manager) promptEntry(t *thread, msg message) Entry {
	prompt := Entry{Kind: KindPrompt, At: stamp(m.opts.Now()), Text: cut(t.masker.Text(msg.text), MaxText), Model: msg.model, Mode: msg.mode, Images: msg.images, Attached: msg.files, Watch: msg.watch, From: msg.from, Resume: msg.resume}
	if msg.now > 0 {
		// Sent now and run on its own: the page knows it by its id.
		prompt.Message = msg.command
	}
	return prompt
}

// ready is the folder the thread's turns run in: made before the first one, and again when its worktree was removed.
func (m *Manager) ready(t *thread, st state) (string, string) {
	t.tree.Lock()
	defer t.tree.Unlock()
	dir := st.Dir
	if dir == "" {
		var failure, made string
		_, err := os.Stat(m.treeOf(t.id))
		if dir, failure = m.prepare(t.id, st); failure != "" {
			return "", failure
		}
		if st.Worktree && errors.Is(err, os.ErrNotExist) {
			ctx, cancel := context.WithTimeout(m.ctx, gitTime)
			made = changes.Head(ctx, dir)
			cancel()
		}
		m.mu.Lock()
		t.state.Dir, t.state.SetupOwed, t.state.Made = dir, st.Worktree, made
		t.beginning = true
		m.save(t)
		m.mu.Unlock()
	} else if _, err := os.Stat(dir); st.Worktree && errors.Is(err, os.ErrNotExist) {
		if failure := m.restore(t.id, st); failure != "" {
			return "", failure
		}
		m.mu.Lock()
		t.state.SetupOwed, t.state.Made = true, ""
		m.save(t)
		m.mu.Unlock()
	}
	m.begins(t, dir)
	m.mu.Lock()
	defer m.mu.Unlock()
	if t.beginning {
		t.beginning = false
		if t.again {
			t.again = false
			m.report(t)
		}
	}
	return dir, ""
}

// restore makes the thread's worktree again, on its branch.
func (m *Manager) restore(id string, st state) string {
	folder, ok := m.linked(st.Path)
	if !ok {
		return notLinked
	}
	m.mu.Lock()
	branch := m.threads[id].state.Branch
	m.mu.Unlock()
	if branch == "" {
		branch = treeBranch(id)
	}
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	var err error
	if st.Lead != "" {
		changes.PruneWorktrees(ctx, folder)
		err = m.helperTree(id, folder, st.Dir, branch, "")
	} else {
		err = changes.AddWorktree(ctx, folder, st.Dir, branch)
	}
	if err != nil {
		return "could not make the worktree again: " + err.Error()
	}
	return ""
}

// prepare finds the thread's folder: the one linked at its path, or a new worktree made from it, at the folder's commit
// or, continued, at the branch fetched for it, or at the commit its lead was on.
func (m *Manager) prepare(id string, st state) (string, string) {
	folder, ok := m.linked(st.Path)
	if !ok {
		return "", notLinked
	}
	if !st.Worktree {
		return folder, ""
	}
	tree := m.treeOf(id)
	if info, err := os.Stat(tree); err == nil && info.IsDir() {
		return tree, ""
	}
	if err := os.MkdirAll(filepath.Dir(tree), 0o700); err != nil {
		return "", "could not make the worktree: " + err.Error()
	}
	if st.Lead != "" {
		// From the commit its lead was on.
		if err := m.helperTree(id, folder, tree, treeBranch(id), orElse(st.Commit, "HEAD")); err != nil {
			return "", err.Error()
		}
		return tree, ""
	}
	args := []string{"-C", folder, "worktree", "add", "-b", treeBranch(id), tree}
	if st.Continued {
		args = append(args, fetchedRef(id))
	}
	if st.Commit != "" {
		args = append(args, st.Commit)
	}
	if err := m.opts.Git(args...); err != nil {
		return "", err.Error()
	}
	if st.Continued {
		// Its branch holds it now.
		_ = m.opts.Git("-C", folder, "update-ref", "-d", fetchedRef(id))
	}
	return tree, ""
}

// emit numbers the entry, journals it, then offers it. Called with the lock held.
func (m *Manager) emit(t *thread, entry Entry) {
	switch entry.Kind {
	case KindTurn:
		entry.Back = m.closePoint(t)
		if entry.Error != nil {
			line := cut(t.masker.Text(firstLine(*entry.Error)), MaxTurnError)
			if line == "" {
				line = m.driver(t).noResult()
			}
			entry.Error = &line
		}
	case KindRewind:
		if entry.Error != nil {
			line := cmp.Or(cut(t.masker.Text(firstLine(*entry.Error)), MaxTurnError), backFiles)
			entry.Error = &line
		}
	case KindPrompt:
		if entry.Text == "" && len(entry.Images) == 0 && len(entry.Attached) == 0 {
			return
		}
	}
	if t.state.Lead != "" {
		// What its lead is told of the turn.
		switch entry.Kind {
		case KindPrompt:
			// One sent into the turn starts none: what the agent said before it may be its last word (decision 0114).
			if entry.Sent == "" {
				t.state.Reply, t.state.Banked = "", false
				t.forgetLong()
			}
		case KindText, KindPlan:
			t.spoke(entry.Text)
		}
	}
	if entry.Kind == KindToolResult {
		entry.Output = t.unread(entry.Output)
	}
	// The entry says it now.
	t.progress = nil
	if t.state.Next > MaxEntries {
		return
	}
	n := Numbered{Thread: t.id, Seq: t.state.Next, Entry: entry}
	t.state.Next++
	if err := m.appendJournal(t, n); err != nil {
		m.opts.Log("thread %s: could not journal entry %d: %v", t.id, n.Seq, pathless.Bare(err))
	}
	m.save(t)
	t.journal = append(t.journal, n)
	m.remember(t, n)
	m.signal()
}

func (m *Manager) signal() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

func turnEntry(now time.Time, status, failure string) Entry {
	entry := Entry{Kind: KindTurn, At: stamp(now), Status: status}
	if status == StatusFailed {
		entry.Error = &failure
	}
	return entry
}

// The thread's files.

type journalLine struct {
	Seq   int   `json:"seq"`
	Entry Entry `json:"entry"`
}

func (m *Manager) dir() string { return filepath.Join(credentials.Dir(m.opts.Home), "threads") }

func (m *Manager) statePath(id string) string   { return filepath.Join(m.dir(), id+".json") }
func (m *Manager) journalPath(id string) string { return filepath.Join(m.dir(), id+".journal") }

func (m *Manager) save(t *thread) {
	if t.unparked && !m.closing {
		t.keep()
	}
	// What waits for a turn, for the next daemon to show unsent; a daemon that closes leaves the file as it was.
	if !m.closing {
		t.state.Waiting = t.waitingParked()
	}
	raw, _ := json.Marshal(t.state)
	if err := writeAtomic(m.dir(), m.statePath(t.id), raw); err != nil {
		m.opts.Log("thread %s: could not save its state: %v", t.id, pathless.Bare(err))
	}
}

func (m *Manager) appendJournal(t *thread, n Numbered) error {
	raw, err := json.Marshal(journalLine{n.Seq, n.Entry})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(m.journalPath(t.id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(raw, '\n'))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (m *Manager) writeJournal(t *thread) error {
	var buf bytes.Buffer
	for _, n := range t.journal {
		raw, err := json.Marshal(journalLine{n.Seq, n.Entry})
		if err != nil {
			return err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return writeAtomic(m.dir(), m.journalPath(t.id), buf.Bytes())
}

func (m *Manager) readJournal(t *thread) []Numbered {
	raw, err := os.ReadFile(m.journalPath(t.id))
	if err != nil {
		return nil
	}
	var entries []Numbered
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var l journalLine
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &l) != nil || l.Seq < 0 || l.Seq >= t.state.Next {
			continue
		}
		entries = append(entries, Numbered{Thread: t.id, Seq: l.Seq, Entry: l.Entry})
	}
	return entries
}

// writeAtomic replaces path whole, in mode 0600, through a temporary file so a crash never leaves half of it.
func writeAtomic(dir, path string, raw []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Windows refuses to replace a file another process (a virus scanner) briefly holds: try again, then write it in
	// place.
	for range 10 {
		if err = os.Rename(tmp.Name(), path); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return os.WriteFile(path, raw, 0o600)
}

func runGit(args ...string) error {
	cmd := exec.Command("git", args...)
	detach(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if line := firstLine(stderr.String()); line != "" {
			return errors.New(line)
		}
		return err
	}
	return nil
}
