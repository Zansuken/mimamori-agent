package drive

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// Shipping a thread (MIM-76, decision 0088): its worktree committed, pushed and its pull request opened, on its owner's
// order, beside its turns. Then the pull request is read again after each turn and each look.

// The bounds of packages/protocol ship.ts, in UTF-16 units.
const (
	MaxCommitMessage = 10_000
	MaxPullTitle     = 256
	MaxShipDetail    = 1_000
	MaxBranch        = 255
)

// shipStep bounds each step: the repository's own hooks may run its tests.
const shipStep = 5 * time.Minute

const (
	stepCommit = "commit"
	stepPush   = "push"
	stepPull   = "pull-request"
	stepDone   = "done"
)

const (
	shipStopped  = "mima serve stopped before it ended."
	shipFolder   = "This thread works in the project's folder: only a thread in its own worktree can be shipped."
	shipBack     = "The thread was going back, or undoing it. Ship again now."
	shipNoBranch = "The worktree is on no branch, or in the middle of a rebase."
)

// ShipOrder is packages/protocol ShipOrder.
type ShipOrder struct {
	Message string `json:"message"`
	Title   string `json:"title"`
	Into    string `json:"into"`
}

// ShipFailure is packages/protocol ShipFailure.
type ShipFailure struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// ShipPull is packages/protocol ShipPull.
type ShipPull struct {
	Number   int    `json:"number"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Checks   string `json:"checks"`
	Into     string `json:"into"`
	Conflict bool   `json:"conflict"`
	// What a merge needs, of an open pull request (MIM-112, decision 0102).
	Head    string   `json:"head,omitempty"`
	Draft   bool     `json:"draft,omitempty"`
	Queued  bool     `json:"queued,omitempty"`
	Queue   bool     `json:"queue,omitempty"`
	Methods []string `json:"methods,omitempty"`
}

// Ship is packages/protocol ThreadShip. What its pointers hold never changes: a new state has new ones.
type Ship struct {
	Step      string       `json:"step"`
	Commit    *string      `json:"commit"`
	Pushed    *string      `json:"pushed"`
	Failure   *ShipFailure `json:"failure"`
	Order     *ShipOrder   `json:"order"`
	Pull      *ShipPull    `json:"pull"`
	Unshipped bool         `json:"unshipped"`
	Merge     *ShipMerge   `json:"merge,omitempty"`
}

func (s *Ship) running() bool { return s != nil && s.Step != stepDone && s.Failure == nil }

// ShipReport is a thread's latest ship, not yet acked.
type ShipReport struct {
	Thread string
	Rev    int
	Ship   Ship
}

// setShip keeps the thread's new ship and offers it. Called with the lock held.
func (m *Manager) setShip(t *thread, next Ship) {
	t.state.Ship = &next
	if t.state.Lost && t.state.ShipRev == 0 {
		// The room may hold a later one, from before its state was lost here: the clock is above any.
		t.state.ShipRev = int(m.opts.Now().UnixMilli())
	}
	t.state.ShipRev++
	t.state.ShipDue = true
	m.save(t)
	m.signal()
}

// Ships is each thread's latest ship the room has not acked.
func (m *Manager) Ships() []ShipReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []ShipReport
	for _, id := range m.ids() {
		if st := m.threads[id].state; st.Ship != nil && st.ShipDue {
			all = append(all, ShipReport{Thread: id, Rev: st.ShipRev, Ship: *st.Ship})
		}
	}
	return all
}

// AckShip says the room stored the ship rev.
func (m *Manager) AckShip(id string, rev int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.threads[id]; ok && rev >= t.state.ShipRev && t.state.ShipDue {
		t.state.ShipDue = false
		m.save(t)
	}
}

// ShipOnce ships the thread's worktree, in the background. A command already taken, or one that comes while it ships,
// runs nothing.
func (m *Manager) ShipOnce(command, id string, order ShipOrder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if !ok {
		t = &thread{id: id, state: state{Lost: true, At: m.opts.Now().UnixMilli()}}
		m.threads[id] = t
	}
	if t.handled(command) || t.shipping {
		m.opts.Log("thread %s: ship already taken", id)
		return
	}
	t.take(command)
	next := Ship{Step: stepCommit, Order: &order, Unshipped: true}
	if last := t.state.Ship; last != nil && last.Pull != nil && last.Pull.State == "open" {
		next.Pull = last.Pull
	}
	m.setShip(t, next)
	why := ""
	switch {
	case t.state.Lost:
		why = notHere
	case !t.state.Worktree:
		why = shipFolder
	case t.rewinding:
		why = shipBack
	}
	if why != "" {
		next.Failure = &ShipFailure{ship.Failed, why}
		m.setShip(t, next)
		return
	}
	m.shipping(t, next, func(ctx context.Context) (Ship, *ship.Failure) { return m.ship(ctx, t, next, order) })
}

// shipping runs a ship or a push in the background and keeps how it ended. Called with the lock held.
func (m *Manager) shipping(t *thread, next Ship, run func(context.Context) (Ship, *ship.Failure)) {
	id := t.id
	t.shipping = true
	ctx, cancel := context.WithCancel(m.ctx)
	t.stopShip = cancel
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		defer cancel()
		last, failure := run(ctx)
		m.mu.Lock()
		defer m.mu.Unlock()
		t.shipping, t.stopShip = false, nil
		if m.closing {
			// Left running: the next daemon ends it failed.
			return
		}
		if failure != nil {
			last.Failure = &ShipFailure{failure.Code, lastLines(t.masker.Text(failure.Detail), MaxShipDetail)}
			m.opts.Log("thread %s: ship stopped at %s: %s", id, last.Step, failure.Code)
		} else {
			last.Step = stepDone
			m.opts.Log("thread %s: shipped", id)
		}
		m.setShip(t, last)
		// Its changes against the base may have moved, and it may be at rest.
		m.report(t)
		m.clean(t)
	}()
}

// offerShip keeps a running ship's state as the thread's.
func (m *Manager) offerShip(t *thread, now Ship) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closing {
		m.setShip(t, now)
	}
}

// ship runs the steps, offering the state after each, and says the last one.
func (m *Manager) ship(ctx context.Context, t *thread, now Ship, order ShipOrder) (Ship, *ship.Failure) {
	offer := func() { m.offerShip(t, now) }
	step := func(act func(ctx context.Context) *ship.Failure) *ship.Failure {
		ctx, cancel := context.WithTimeout(ctx, shipStep)
		defer cancel()
		return act(ctx)
	}
	m.mu.Lock()
	st := t.state
	m.mu.Unlock()
	dir, failure := m.ready(t, st)
	if failure != "" {
		return now, &ship.Failure{Code: ship.Failed, Detail: failure}
	}
	branch := changes.Branch(ctx, dir)
	into := intoOf(ctx, dir, st)
	switch {
	case branch == "":
		return now, &ship.Failure{Code: ship.Failed, Detail: shipNoBranch}
	case slices.Contains(into, branch), branch == order.Into:
		// Its changes go through a pull request, never straight to the branch they are for.
		return now, &ship.Failure{Code: ship.Failed, Detail: "The worktree is on " + branch + " itself: it needs a branch of its own."}
	}

	if failure := step(func(ctx context.Context) (failure *ship.Failure) {
		var hash string
		hash, failure = ship.Commit(ctx, dir, credentials.Dir(m.opts.Home), order.Message)
		now.Commit = orNull(hash)
		return failure
	}); failure != nil {
		return now, failure
	}
	now.Step = stepPush
	offer()

	remote := changes.Remote(ctx, dir, branch)
	if remote == "" {
		return now, &ship.Failure{Code: ship.NoRemote}
	}
	if failure := step(func(ctx context.Context) (failure *ship.Failure) {
		var hash string
		hash, failure = ship.Push(ctx, dir, remote, branch)
		now.Pushed = orNull(hash)
		return failure
	}); failure != nil {
		return now, failure
	}
	now.Unshipped = changes.Unshipped(ctx, dir, credentials.Dir(m.opts.Home), remote, branch, st.Base)
	if !changes.OnGitHub(ctx, dir, remote) {
		return now, nil
	}
	now.Step = stepPull
	offer()

	if !slices.Contains(into, order.Into) {
		return now, &ship.Failure{Code: ship.BaseMissing}
	}
	gh, err := m.opts.Gh()
	if err != nil {
		return now, &ship.Failure{Code: ship.GhMissing}
	}
	return now, step(func(ctx context.Context) *ship.Failure {
		_, body, _ := strings.Cut(strings.TrimSpace(order.Message), "\n")
		at, failure := ship.Gh{Path: gh}.At(ctx, dir, remote)
		if failure != nil {
			return failure
		}
		pull, failure := at.Open(ctx, dir, branch, order.Title, strings.TrimSpace(body), order.Into)
		if failure == nil {
			now.Pull = m.shown(t, pull)
		}
		return failure
	})
}

// shown is the pull request as it leaves the machine.
func (m *Manager) shown(t *thread, p *ship.Pull) *ShipPull {
	shown := &ShipPull{Number: p.Number, Title: cut(t.masker.Text(p.Title), MaxPullTitle), URL: p.URL, State: p.State, Checks: p.Checks,
		Into: p.Into, Conflict: p.Conflict}
	if m := p.Merging; m != nil && p.State == "open" {
		shown.Head, shown.Draft, shown.Queued, shown.Queue, shown.Methods = m.Head, m.Draft, m.Queued, m.Queue, m.Methods
	}
	return shown
}

// follow reads again what of the thread's branch is pushed, whether its worktree has something left to ship, and its
// branch's pull request, whoever pushed or opened it. What can't be read stays as it was. It says the pull request it
// read, why gh could not, and whether gh was asked at all. into is where a pull request may go, as the comparison found it
// (nil: found here).
func (m *Manager) follow(t *thread, st state, into []string) (pull *ship.Pull, failure *ship.Failure, asked bool) {
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	if !st.Worktree || !isDir(st.Dir) {
		return
	}
	branch := changes.Branch(ctx, st.Dir)
	if branch == "" {
		return
	}
	// Without a remote, nothing is pushed, which is said too (decision 0098).
	if into == nil {
		into = intoOf(ctx, st.Dir, st)
	}
	remote := changes.Remote(ctx, st.Dir, branch)
	pushed := changes.RemoteHead(ctx, st.Dir, remote, branch)
	// Never pushed, it has no pull request, and GitHub is not asked. Once merged, its remote branch is often deleted.
	known := st.Ship != nil && st.Ship.Pull != nil
	if remote != "" && (known || pushed != "") && !slices.Contains(into, branch) && changes.OnGitHub(ctx, st.Dir, remote) {
		asked = true
		pull, failure = m.view(ctx, st.Dir, remote, branch)
		if pull != nil && pull.State == "open" {
			m.readMerging(ctx, st.Dir, pull)
		}
	}
	// Read after each comparison, which nobody clicked for (decision 0113).
	unshipped := changes.UnshippedUnasked(ctx, st.Dir, credentials.Dir(m.opts.Home), remote, branch, st.Base)
	if pull != nil && pull.State == "merged" && pull.Head == changes.Head(ctx, st.Dir) &&
		changes.CleanUnasked(ctx, st.Dir, credentials.Dir(m.opts.Home)) {
		unshipped = false
	}
	if ctx.Err() != nil {
		return pull, &ship.Failure{Code: ship.Failed}, asked
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	last := t.state.Ship
	if t.shipping || m.closing {
		return
	}
	defer func() {
		if t.state.Watch != nil && t.claim == nil && !t.looking {
			// Read for another reason: the watch may have something to do about it.
			t.lookDue = t.lookDue || (pull != nil && pull.State != "open")
		}
	}()
	next := Ship{Step: stepDone}
	if last != nil {
		next = *last
	}
	next.Unshipped = unshipped
	// A branch deleted once merged keeps the last commit known to have been pushed.
	if pushed != "" && (next.Pushed == nil || *next.Pushed != pushed) {
		next.Pushed = &pushed
	}
	if pull != nil {
		next.Pull = m.shown(t, pull)
		keepMergeFields(next.Pull, pull, last)
		next.Merge = m.settle(t, next.Merge, next.Pull)
		if pull.State == "open" && next.Step == stepPull {
			// Opened since, by hand or by the agent.
			next.Step, next.Failure = stepDone, nil
		}
	}
	if last == nil || !reflect.DeepEqual(*last, next) {
		m.setShip(t, next)
	}
	return
}

// view is the pull request of a branch pushed to remote; nil without one, or why gh can't say.
func (m *Manager) view(ctx context.Context, dir, remote, branch string) (*ship.Pull, *ship.Failure) {
	gh, err := m.opts.Gh()
	if err != nil {
		return nil, &ship.Failure{Code: ship.GhMissing}
	}
	at, failure := ship.Gh{Path: gh}.At(ctx, dir, remote)
	if failure != nil {
		return nil, failure
	}
	return at.View(ctx, dir, branch)
}

// merged tells whether everything in the worktree went in with its pull request, however it was merged.
func (m *Manager) merged(ctx context.Context, st state) bool {
	if st.Ship == nil || st.Ship.Pull == nil || !changes.CleanUnasked(ctx, st.Dir, credentials.Dir(m.opts.Home)) {
		return false
	}
	branch := changes.Branch(ctx, st.Dir)
	pull, _ := m.view(ctx, st.Dir, changes.Remote(ctx, st.Dir, branch), branch)
	return pull != nil && pull.State == "merged" && pull.Head != "" && pull.Head == changes.Head(ctx, st.Dir)
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// printed is what a program said, without colours or carriage returns.
func printed(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(ansi.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), ""), "\r", "\n"))
}

// firstLines is the beginning of what a program said, at most max UTF-16 units, cut after a line, else after a word,
// with an ellipsis where something is missing.
func firstLines(s string, max int) string {
	s = printed(s)
	if Length(s) <= max {
		return s
	}
	kept := cut(s, max-1)
	// A line end too far back would drop most of what fits.
	if at := strings.LastIndexByte(kept, '\n'); at >= len(kept)/2 {
		kept = kept[:at+1]
	} else if at := strings.LastIndexByte(kept, ' '); at >= len(kept)/2 {
		kept = kept[:at+1]
	}
	return kept + "\u2026"
}

// lastLines is the end of what a program said, at most max UTF-16 units, from the start of a line when it has one.
func lastLines(s string, max int) string {
	s = printed(s)
	runes := []rune(s)
	at, n := len(runes), 0
	for at > 0 && n+units(runes[at-1]) <= max {
		at--
		n += units(runes[at])
	}
	if at == 0 {
		return s
	}
	kept := string(runes[at:])
	if _, rest, found := strings.Cut(kept, "\n"); found && runes[at-1] != '\n' {
		return rest
	}
	return kept
}
