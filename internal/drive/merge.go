package drive

import (
	"context"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// Merging a thread's pull request (MIM-112, decision 0102), on its owner's order only.

// mergeStale is how late an order may still be taken: a frame a sleeping machine reads later does nothing.
const mergeStale = 3 * time.Minute

const (
	mergeTurning = "A turn is running: merge once it ends."
	mergeLate    = "The order reached this machine too late, so nothing was merged. Merge again, and check this machine's clock if it happens again."
	mergeNoPull  = "This machine no longer knows that pull request. Open the thread's changes, then merge again."
	mergeStopped = "mima serve stopped before the merge ended. Check the pull request on GitHub."
)

// MergeOrder is packages/protocol MergeOrder.
type MergeOrder struct {
	Number int    `json:"number"`
	Head   string `json:"head"`
	Into   string `json:"into"`
	Method string `json:"method"`
}

// ShipMerge is packages/protocol ThreadMerge: a merge on its way, or why one stopped.
type ShipMerge struct {
	MergeOrder
	Failure *ShipFailure `json:"failure"`
}

func (s *Ship) merging() bool { return s != nil && s.Merge != nil && s.Merge.Failure == nil }

// seenPull is a pull request and the commit it was on.
type seenPull struct {
	Number int    `json:"number"`
	Head   string `json:"head,omitempty"`
}

func seen(pull *ShipPull) *seenPull {
	if pull == nil {
		return nil
	}
	return &seenPull{pull.Number, pull.Head}
}

// settle is what is left of a merge once the pull request says where it is. Why one failed stays until the pull request
// changes after the failure: its commit is compared with the one known then, not with the order's, which a moved head
// already differs from. Unknown then, the first reading is what it is compared with. Called with the lock held.
func (m *Manager) settle(t *thread, merge *ShipMerge, pull *ShipPull) *ShipMerge {
	if merge == nil || pull == nil || pull.State != "open" || pull.Queued {
		return nil
	}
	then := &seenPull{merge.Number, merge.Head}
	if merge.Failure != nil {
		if t.state.MergeSeen == nil || t.state.MergeSeen.Head == "" && t.state.MergeSeen.Number == pull.Number {
			t.state.MergeSeen = seen(pull)
			m.save(t)
		}
		then = t.state.MergeSeen
	}
	if pull.Number != then.Number || pull.Head != "" && pull.Head != then.Head {
		return nil
	}
	return merge
}

// keepMergeFields keeps what was last known of a pull request whose merge state can't be read now.
func keepMergeFields(shown *ShipPull, read *ship.Pull, last *Ship) {
	if read.Merging != nil || shown.State != "open" || last == nil || last.Pull == nil || last.Pull.Number != shown.Number {
		return
	}
	p := last.Pull
	shown.Head, shown.Draft, shown.Queued, shown.Queue, shown.Methods = p.Head, p.Draft, p.Queued, p.Queue, p.Methods
}

// readMerging adds to an open pull request what a merge needs. What can't be read is left out.
func (m *Manager) readMerging(ctx context.Context, dir string, pull *ship.Pull) {
	gh, err := m.opts.Gh()
	if err != nil {
		return
	}
	if state, failure := (ship.Gh{Path: gh}).Merging(ctx, dir, pull.URL); failure == nil {
		pull.Merging = state
	}
}

// MergeOnce merges the thread's pull request, in the background. A command already taken, or one that comes while the
// thread ships or merges, runs nothing.
func (m *Manager) MergeOnce(command, id string, order MergeOrder, at time.Time) {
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
		m.opts.Log("thread %s: merge already taken", id)
		return
	}
	t.take(command)
	next := Ship{Step: stepDone}
	if t.state.Ship != nil {
		next = *t.state.Ship
	}
	next.Merge = &ShipMerge{MergeOrder: order}
	t.state.MergeSeen = nil
	var url string
	if next.Pull != nil && next.Pull.Number == order.Number {
		url = next.Pull.URL
	}
	why := ""
	switch {
	case m.opts.Now().Sub(at) > mergeStale:
		why = mergeLate
	case t.state.Lost:
		why = notHere
	case t.busy:
		why = mergeTurning
	case url == "":
		why = mergeNoPull
	}
	if why != "" {
		next.Merge.Failure = &ShipFailure{ship.Failed, why}
		t.state.MergeSeen = seen(next.Pull)
		m.setShip(t, next)
		return
	}
	m.setShip(t, next)
	st := t.state
	t.shipping = true
	ctx, cancel := context.WithCancel(m.ctx)
	t.stopShip = cancel
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		defer cancel()
		pull, failure := m.merge(ctx, st, url, order)
		m.mu.Lock()
		defer m.mu.Unlock()
		t.shipping, t.stopShip = false, nil
		if m.closing {
			// Left running: the next daemon ends it failed, then reads GitHub again.
			return
		}
		last := *t.state.Ship
		if pull != nil {
			last.Pull = m.shown(t, pull)
		}
		if failure != nil {
			merge := *last.Merge
			// GitHub says why it refuses first.
			merge.Failure = &ShipFailure{failure.Code, firstLines(t.masker.Text(failure.Detail), MaxShipDetail)}
			last.Merge = &merge
			// Unread, the next reading says what it is on.
			if pull != nil {
				t.state.MergeSeen = seen(last.Pull)
			}
			m.opts.Log("thread %s: merge stopped: %s", id, failure.Code)
		} else {
			last.Merge = nil
			m.opts.Log("thread %s: merge done", id)
		}
		m.setShip(t, last)
		m.report(t)
		m.clean(t)
	}()
}

// merge runs gh in the thread's worktree, or in its linked folder once that is gone: it names the repository itself.
func (m *Manager) merge(ctx context.Context, st state, url string, order MergeOrder) (*ship.Pull, *ship.Failure) {
	dir := st.Dir
	if !isDir(dir) {
		folder, ok := m.linked(st.Path)
		if !ok {
			return nil, &ship.Failure{Code: ship.Failed, Detail: notLinked}
		}
		dir = folder
	}
	gh, err := m.opts.Gh()
	if err != nil {
		return nil, &ship.Failure{Code: ship.GhMissing}
	}
	ctx, cancel := context.WithTimeout(ctx, shipStep)
	defer cancel()
	return ship.Gh{Path: gh}.Merge(ctx, dir, url, ship.Order{Head: order.Head, Into: order.Into, Method: order.Method})
}
