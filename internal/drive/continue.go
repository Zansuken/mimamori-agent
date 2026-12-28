package drive

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// Continuing a teammate's thread (MIM-109, decision 0098): on the teammate's machine, its branch is fetched before the
// new thread exists, then that thread's worktree starts from it. On the owner's, the branch is committed and pushed when
// a teammate asks.

// fetchTime bounds a fetch: the server waits a little longer.
const fetchTime = time.Minute

const (
	notLinkedCode = "not-linked"
	shipTurning   = "A turn is running."
	shipNothing   = "This thread has no worktree on this machine: there is nothing to push."
)

// fetchedRef holds the branch a thread is about to start from. Its own namespace: no branch of the member's.
func fetchedRef(id string) string { return "refs/mimamori/from/" + short(id) }

// Fetched answers a fetch, by the command's id. An empty Failure says the branch is here.
type Fetched struct{ Thread, Command, Failure string }

// Fetch brings branch, and base when given, into the repository linked at path, for the thread id about to start. In the
// background: Fetched then holds the answer.
func (m *Manager) Fetch(command, id, path, branch, base string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || m.fetching[id] {
		return
	}
	m.fetching[id] = true
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		failure := notLinkedCode
		folder, ok := m.linked(path)
		if ok {
			ctx, cancel := context.WithTimeout(m.ctx, fetchTime)
			defer cancel()
			failure = ship.Fetch(ctx, folder, branch, base, fetchedRef(id))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.fetching, id)
		if m.closing {
			return
		}
		if failure == "" {
			m.brought[id] = folder
		}
		m.opts.Log("thread %s: fetch %s", id, orDone(failure))
		m.fetched = append(m.fetched, Fetched{Thread: id, Command: command, Failure: failure})
		m.signal()
	}()
}

func orDone(failure string) string {
	if failure == "" {
		return "done"
	}
	return failure
}

// Fetched is every answer not yet taken. One lost with the connection is asked for again by the server.
func (m *Manager) Fetched() []Fetched {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := m.fetched
	m.fetched = nil
	return all
}

// forget drops what was fetched for a thread that will not start. Called with the lock held.
func (m *Manager) forget(id string) {
	folder, ok := m.brought[id]
	if !ok {
		return
	}
	delete(m.brought, id)
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), gitTime)
		defer cancel()
		changes.Forget(ctx, folder, fetchedRef(id))
	}()
}

// PushOnce commits and pushes the thread's worktree on a teammate's ask: no pull request, never by force. Only while no
// turn runs, and only the branch they were shown. A command already taken, or one that comes while it ships, runs
// nothing.
func (m *Manager) PushOnce(command, id, branch, message string) {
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
		m.opts.Log("thread %s: push already taken", id)
		return
	}
	t.take(command)
	// No order: the owner's page offers no Retry for a push that was not theirs.
	next := Ship{Step: stepCommit, Unshipped: true}
	if last := t.state.Ship; last != nil {
		next.Pushed = last.Pushed
		if last.Pull != nil && last.Pull.State == "open" {
			next.Pull = last.Pull
		}
	}
	m.setShip(t, next)
	why := ""
	switch {
	case t.state.Lost:
		why = notHere
	case !t.state.Worktree:
		why = shipFolder
	case t.busy:
		why = shipTurning
	case t.state.Dir == "":
		why = shipNothing
	}
	if why != "" {
		next.Failure = &ShipFailure{ship.Failed, why}
		m.setShip(t, next)
		return
	}
	m.shipping(t, next, func(ctx context.Context) (Ship, *ship.Failure) { return m.push(ctx, t, next, branch, message) })
}

// push runs the two steps, holding the worktree: a turn that starts meanwhile waits.
func (m *Manager) push(ctx context.Context, t *thread, now Ship, expected, message string) (Ship, *ship.Failure) {
	m.mu.Lock()
	st := t.state
	m.mu.Unlock()
	dir, failure := m.ready(t, st)
	if failure != "" {
		return now, &ship.Failure{Code: ship.Failed, Detail: failure}
	}
	t.tree.Lock()
	defer t.tree.Unlock()
	m.mu.Lock()
	busy := t.busy
	m.mu.Unlock()
	if busy {
		return now, &ship.Failure{Code: ship.Failed, Detail: shipTurning}
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return now, &ship.Failure{Code: ship.Failed, Detail: shipNothing}
	}
	branch := changes.Branch(ctx, dir)
	switch {
	case branch == "":
		return now, &ship.Failure{Code: ship.Failed, Detail: shipNoBranch}
	case branch != expected:
		return now, &ship.Failure{Code: ship.Failed, Detail: "The worktree is on " + branch + ", not on " + expected + "."}
	case slices.Contains(changes.Into(ctx, dir, st.Base), branch):
		return now, &ship.Failure{Code: ship.Failed, Detail: "The worktree is on " + branch + " itself: it needs a branch of its own."}
	}
	commitCtx, cancel := context.WithTimeout(ctx, shipStep)
	defer cancel()
	hash, stopped := ship.Commit(commitCtx, dir, credentials.Dir(m.opts.Home), message)
	now.Commit = orNull(hash)
	if stopped != nil {
		return now, stopped
	}
	now.Step = stepPush
	m.offerShip(t, now)
	remote := changes.Remote(ctx, dir, branch)
	if remote == "" {
		return now, &ship.Failure{Code: ship.NoRemote}
	}
	pushCtx, done := context.WithTimeout(ctx, shipStep)
	defer done()
	pushed, stopped := ship.Push(pushCtx, dir, remote, branch)
	if stopped != nil {
		return now, stopped
	}
	now.Pushed = orNull(pushed)
	now.Unshipped = changes.Unshipped(ctx, dir, credentials.Dir(m.opts.Home), remote, branch, st.Base)
	return now, nil
}
