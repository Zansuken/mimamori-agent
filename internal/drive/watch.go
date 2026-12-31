package drive

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/ship"
)

// Watching a thread's pull request (MIM-137, decision 0110), on its owner's order. While the daemon reaches the room,
// the pull request is read with the member's own gh; a failure of the latest commit's checks, or a conflict, asks the
// room for a turn, and a turn that ended well asks to push the branch. Nothing starts and nothing is pushed without
// the room's yes, so that a stop given while the machine was away holds.

const (
	// watchRunning and watchIdle are the wait between two looks: while checks run, else.
	watchRunning = 2 * time.Minute
	watchIdle    = 10 * time.Minute
	// watchTurns is how many turns in a row without the checks passing the watch gives.
	watchTurns = 3
	// maxSeen bounds the events already answered, kept per thread so that none gives two turns.
	maxSeen = 50
	// claimLost forgets a claim the room never answered.
	claimLost = time.Minute
	// maxComments is the most a report says: packages/protocol MAX_WATCH_COMMENTS, and the room refuses more.
	maxComments = 1_000
)

// watchPace shortens both waits for a real trial: set with -ldflags -X only, never by the member.
var watchPace = ""

// Why mima ends a watch by itself: packages/protocol WatchStop.
const (
	watchMerged    = "merged"
	watchClosed    = "closed"
	watchLimit     = "limit"
	watchExpired   = "expired"
	watchPushed    = "push-failed"
	watchNoGh      = "gh-missing"
	watchSignedOut = "gh-signed-out"
	watchLost      = "lost"
)

const (
	stepTurnClaim = "turn"
	stepPushClaim = "push"
	eventChecks   = "checks"
	eventConflict = "conflict"
)

// watchState is a watch that is on, in the thread's file.
type watchState struct {
	ID      string `json:"id"`
	Branch  string `json:"branch"`
	Message string `json:"message"`
	// Until is when it ends by itself, and Since the time of the last comment counted, in milliseconds.
	Until int64 `json:"until"`
	Since int64 `json:"since"`
	// Turns are the turns it started since the checks last passed, and Head the commit the last one answered.
	Turns int    `json:"turns,omitempty"`
	Head  string `json:"head,omitempty"`
	// Push says a turn ended well and its work is not pushed yet.
	Push bool `json:"push,omitempty"`
	// Turn says the running turn, or else the last one, is the watch's own.
	Turn bool `json:"turn,omitempty"`
}

// watchReport is what the room has not stored of a thread's watch.
type watchReport struct {
	Watch    string `json:"watch"`
	Stopped  string `json:"stopped,omitempty"`
	Comments int    `json:"comments,omitempty"`
}

// WatchOrder is packages/protocol RunnerThreadWatch.
type WatchOrder struct {
	Watch           string
	On              bool
	Branch, Message string
	Until           time.Time
}

// WatchClaim asks the room for a turn or a push.
type WatchClaim struct{ Thread, Watch, Step, Event string }

// WatchGo is the room's answer: packages/protocol RunnerThreadWatchGo.
type WatchGo struct {
	Watch, Step       string
	OK                bool
	Text, Model, Mode string
	// Rules are the team's for that turn (rules.go), nil for none.
	Rules *Rules
	// Helpers says the turn's agent may ask for helpers (helpers.go).
	Helpers bool
	// Notes are the member's, nil from a server that doesn't know them (memory.go).
	Notes []string
}

// WatchReport is a thread's watch, on or why it ended, not yet acked. Stopped is empty while it is on.
type WatchReport struct {
	Thread, Watch string
	Rev           int
	Stopped       string
	Comments      int
}

// claimed is a claim the room has not answered.
type claimed struct {
	step, key, head string
	at              time.Time
	sent            bool
	event           string
}

// WatchOnce turns the thread's watch on or off. A command already taken changes nothing.
func (m *Manager) WatchOnce(command, id string, order WatchOrder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if !ok {
		if !order.On {
			return
		}
		t = &thread{id: id, state: state{Lost: true, At: m.opts.Now().UnixMilli()}}
		m.threads[id] = t
	}
	if t.handled(command) {
		m.opts.Log("thread %s: watch already taken", id)
		return
	}
	t.take(command)
	if !order.On {
		if t.state.Watch != nil && t.state.Watch.ID == order.Watch {
			m.unwatch(t)
		}
		m.save(t)
		return
	}
	m.unwatch(t)
	now := m.opts.Now()
	t.state.Watch = &watchState{ID: order.Watch, Branch: order.Branch, Message: order.Message, Until: order.Until.UnixMilli(),
		Since: now.UnixMilli()}
	t.lookAt = time.Time{}
	if t.state.Lost || !t.state.Worktree {
		m.endWatch(t, watchLost)
		return
	}
	m.save(t)
	m.signal()
}

// unwatch ends the watch without a word: the room asked, or already knows. A push of the watch's stops with it.
// Called with the lock held.
func (m *Manager) unwatch(t *thread) {
	if t.state.Watch == nil {
		return
	}
	t.state.Watch, t.claim = nil, nil
	t.state.WatchOut, t.state.WatchDue = nil, false
	if t.watchPushing && t.stopShip != nil {
		t.stopShip()
	}
	m.save(t)
}

// endWatch ends a watch by itself and says why. Called with the lock held.
func (m *Manager) endWatch(t *thread, reason string) {
	w := t.state.Watch
	if w == nil {
		return
	}
	id, comments := w.ID, 0
	if out := t.state.WatchOut; out != nil && out.Watch == id {
		comments = out.Comments
	}
	t.state.Watch, t.claim = nil, nil
	m.sayWatch(t, watchReport{Watch: id, Stopped: reason, Comments: comments})
	m.opts.Log("thread %s: watch stopped: %s", t.id, reason)
}

// sayWatch keeps what the room has to learn of the watch. Called with the lock held.
func (m *Manager) sayWatch(t *thread, out watchReport) {
	out.Comments = min(out.Comments, maxComments)
	t.state.WatchOut, t.state.WatchDue = &out, true
	if t.state.Lost && t.state.WatchRev == 0 {
		// As setShip: the room may hold a later one, the clock is above any.
		t.state.WatchRev = int(m.opts.Now().UnixMilli())
	}
	t.state.WatchRev++
	m.save(t)
	m.signal()
}

// Watches are the reports the room has not acked.
func (m *Manager) Watches() []WatchReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []WatchReport
	for _, id := range m.ids() {
		if st := m.threads[id].state; st.WatchDue && st.WatchOut != nil {
			out := st.WatchOut
			all = append(all, WatchReport{Thread: id, Watch: out.Watch, Rev: st.WatchRev, Stopped: out.Stopped, Comments: out.Comments})
		}
	}
	return all
}

// AckWatch says the room stored the watch's report rev.
func (m *Manager) AckWatch(id string, rev int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.threads[id]; ok && rev >= t.state.WatchRev && t.state.WatchDue {
		t.state.WatchOut, t.state.WatchDue = nil, false
		m.save(t)
	}
}

// Reconnected says every watch that is on again, and drops the claims of the connection lost: the room answers a watch
// it stopped meanwhile.
func (m *Manager) Reconnected() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.ids() {
		t := m.threads[id]
		m.reconnected(t)
		t.claim = nil
		if t.setting != nil {
			t.setting.sent = false
		}
		t.resumeAsked, t.resumeNext = time.Time{}, time.Time{}
		if w := t.state.Watch; w != nil && !t.state.WatchDue {
			m.sayWatch(t, watchReport{Watch: w.ID})
		}
	}
}

// Claims are the claims not yet sent.
func (m *Manager) Claims() []WatchClaim {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []WatchClaim
	for _, id := range m.ids() {
		t := m.threads[id]
		if c := t.claim; c != nil && !c.sent && t.state.Watch != nil {
			c.sent = true
			all = append(all, WatchClaim{Thread: id, Watch: t.state.Watch.ID, Step: c.step, Event: c.event})
		}
	}
	return all
}

// LookWatches looks, in the background, at each pull request a watch is on and due: called only while the room is
// reached.
func (m *Manager) LookWatches() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	now := m.opts.Now()
	for _, id := range m.ids() {
		t := m.threads[id]
		w := t.state.Watch
		if w == nil || t.looking {
			continue
		}
		if now.UnixMilli() >= w.Until {
			m.endWatch(t, watchExpired)
			continue
		}
		if t.claim != nil && now.Sub(t.claim.at) > claimLost {
			t.claim = nil
		}
		// A look waits for the thread to be idle: there is nothing to start or push before. After a turn it is due at once.
		// Nor does it start one in a thread whose usage limit has not reset, or that is to resume (resume.go).
		if t.claim != nil || !m.idle(t) || m.held(t) || (now.Before(t.lookAt) && !t.lookDue) {
			continue
		}
		t.looking, t.lookDue = true, false
		m.turns.Add(1)
		go m.lookAtPull(t, t.state, w.ID)
	}
}

// idle says no turn runs, no message waits and nothing is being pushed. Called with the lock held.
func (m *Manager) idle(t *thread) bool {
	running, waiting := t.pending()
	return !running && waiting == 0 && !t.shipping && !t.reporting
}

func pace(wait time.Duration) time.Duration {
	if short, err := time.ParseDuration(watchPace); err == nil && short > 0 {
		return short
	}
	return wait
}

// lookAtPull reads the pull request of a watched thread and does what it calls for.
func (m *Manager) lookAtPull(t *thread, st state, watch string) {
	defer m.turns.Done()
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	wait := pace(watchIdle)
	defer func() {
		m.mu.Lock()
		t.looking, t.lookAt = false, m.opts.Now().Add(wait)
		m.mu.Unlock()
	}()
	end := func(reason string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if t.state.Watch != nil && t.state.Watch.ID == watch {
			m.endWatch(t, reason)
		}
	}
	if _, err := os.Stat(st.Dir); st.Dir == "" || err != nil {
		end(watchLost)
		return
	}
	if branch := changes.Branch(ctx, st.Dir); ctx.Err() != nil {
		return
	} else if branch != st.Watch.Branch {
		end(watchLost)
		return
	}
	pull, failure, asked := m.follow(t, st, nil)
	switch {
	case failure != nil && failure.Code == ship.GhMissing:
		end(watchNoGh)
		return
	case failure != nil && failure.Code == ship.GhSignedOut:
		end(watchSignedOut)
		return
	case failure != nil || ctx.Err() != nil:
		// A rate limit, the network: the next look may do better.
		return
	case pull == nil:
		if asked {
			end(watchLost)
		}
		return
	case pull.State == "merged":
		end(watchMerged)
		return
	case pull.State != "open":
		end(watchClosed)
		return
	}
	if pull.Checks == "running" || pull.Running {
		wait = pace(watchRunning)
	}
	count, latest := m.newComments(ctx, st, pull)
	m.mu.Lock()
	defer m.mu.Unlock()
	w := t.state.Watch
	if w == nil || w.ID != watch || m.closing {
		return
	}
	if latest > w.Since {
		w.Since = latest
		if count > 0 {
			if out := t.state.WatchOut; out != nil && out.Watch == watch {
				count += out.Comments
			}
			m.sayWatch(t, watchReport{Watch: watch, Comments: count})
		}
	}
	if pull.Checks == "passed" && !pull.Running {
		w.Turns = 0
	}
	m.save(t)
	if !m.idle(t) {
		return
	}
	if w.Push {
		if ship := t.state.Ship; ship != nil && ship.Unshipped {
			t.claim = &claimed{step: stepPushClaim, at: m.opts.Now()}
			m.signal()
			return
		}
		// Nothing to push: the agent changed nothing, or pushed by itself.
		hash := ""
		if last := t.state.Ship; last != nil && last.Pushed != nil {
			hash = *last.Pushed
		}
		m.pushed(t, hash)
		return
	}
	event := ""
	switch {
	case pull.Checks == "failed" && !pull.Running && !slices.Contains(t.state.Watched, pull.Head+":"+eventChecks):
		event = eventChecks
	case pull.Conflict && !slices.Contains(t.state.Watched, pull.Head+":"+eventConflict):
		event = eventConflict
	}
	if event == "" || pull.Head == "" {
		return
	}
	if w.Turns >= watchTurns {
		m.endWatch(t, watchLimit)
		return
	}
	t.claim = &claimed{step: stepTurnClaim, event: event, key: pull.Head + ":" + event, head: pull.Head, at: m.opts.Now()}
	m.signal()
}

// newComments counts the comments others left since the last one counted, and the time of the newest. Their text and
// authors stay where they are.
func (m *Manager) newComments(ctx context.Context, st state, pull *ship.Pull) (int, int64) {
	since := time.UnixMilli(st.Watch.Since)
	gh, err := m.opts.Gh()
	if err != nil {
		return 0, 0
	}
	times, failure := ship.Gh{Path: gh}.CommentTimes(ctx, st.Dir, pull.URL, since)
	if failure != nil {
		return 0, 0
	}
	latest := int64(0)
	for _, at := range times {
		latest = max(latest, at.UnixMilli())
	}
	return len(times), latest
}

// turnFailed ends the watch whose last turn failed. Nothing is left to push and its event is answered, so no look would
// say it. The owner's own failed turn says nothing of the checks. Called with the lock held.
func (m *Manager) turnFailed(t *thread) {
	if w := t.state.Watch; w != nil && w.Turn && w.Turns >= watchTurns {
		m.endWatch(t, watchLimit)
	}
}

// pushed ends the push a watch owed: hash is the branch's pushed commit, shortened, empty when unknown. Three turns that brought no new
// commit can't turn the checks green. Called with the lock held.
func (m *Manager) pushed(t *thread, hash string) {
	w := t.state.Watch
	if w == nil {
		return
	}
	w.Push = false
	if w.Turns >= watchTurns && w.Head != "" && (hash == "" || strings.HasPrefix(w.Head, hash)) {
		m.endWatch(t, watchLimit)
		return
	}
	m.save(t)
}

// Allow is the room's answer to a claim: on a yes, the turn begins or the push runs.
func (m *Manager) Allow(id string, answer WatchGo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.closing {
		return
	}
	w, c := t.state.Watch, t.claim
	if w == nil || c == nil || w.ID != answer.Watch || c.step != answer.Step {
		return
	}
	t.claim = nil
	// A message or a ship that came meanwhile goes first: the next look claims again.
	if running, waiting := t.pending(); !answer.OK || running || waiting > 0 || t.shipping || m.held(t) {
		return
	}
	if c.step == stepTurnClaim {
		t.state.Watched = append(t.state.Watched, c.key)
		if extra := len(t.state.Watched) - maxSeen; extra > 0 {
			t.state.Watched = slices.Delete(t.state.Watched, 0, extra)
		}
		w.Turns++
		w.Head = c.head
		m.opts.Log("thread %s: watch turn (%s)", id, c.event)
		m.rule(t, answer.Rules)
		// begin saves the event with the turn's start: a crash loses both or neither.
		m.learnNotes(answer.Notes)
		m.begin(t, message{text: answer.Text, model: answer.Model, mode: answer.Mode, watch: true, helpers: answer.Helpers})
		return
	}
	m.watchPush(t, w)
}

// watchPush commits and pushes by the owner's push path. Called with the lock held.
func (m *Manager) watchPush(t *thread, w *watchState) {
	next := Ship{Step: stepCommit, Unshipped: true}
	if last := t.state.Ship; last != nil {
		next.Pushed, next.Order = last.Pushed, last.Order
		if last.Pull != nil && last.Pull.State == "open" {
			next.Pull = last.Pull
		}
	}
	m.setShip(t, next)
	t.watchPushing = true
	watch, branch, message := w.ID, w.Branch, w.Message
	m.shipping(t, next, func(ctx context.Context) (Ship, *ship.Failure) {
		last, failure := m.push(ctx, t, next, branch, message)
		m.mu.Lock()
		defer m.mu.Unlock()
		t.watchPushing = false
		on := t.state.Watch != nil && t.state.Watch.ID == watch
		switch {
		case m.closing:
		case !on:
			// Stopped meanwhile: nothing to report of a push it cut.
			failure = nil
		case failure != nil:
			m.endWatch(t, watchPushed)
		default:
			t.lookAt = m.opts.Now().Add(pace(watchRunning))
			hash := ""
			if last.Pushed != nil {
				hash = *last.Pushed
			}
			m.pushed(t, hash)
		}
		return last, failure
	})
}
