package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Going back in a thread (MIM-138, decision 0116). Before each prompt that begins a turn, mima notes where its agent's
// conversation is and, in a worktree, takes a snapshot of the files. To go back, the agent copies its conversation up to
// such a place and the thread goes on in the copy: what it leaves stays as it was, which is what Undo returns to.

// rewindTime bounds a copy made by an agent, and each move of the files.
const rewindTime = 2 * time.Minute

// Why a thread did not go back, as it says it.
const (
	backNoPlace  = "mima kept no place to go back to before that message"
	backAgent    = "This agent can't go back to an earlier message"
	backBusy     = "The thread was working, so it did not go back"
	backShipping = "The thread was being shipped, so it did not go back"
	backHelped   = "One of its helpers was working, so it did not go back"
	backStopped  = "It was stopped before it went back"
	backNoCopy   = "The agent could not copy its conversation up to that message"
	backTooNew   = "mima can't drive the version of this agent on this machine yet, so the thread did not go back"
	backFiles    = "The files could not be put back, so nothing was changed. A program may be holding one of them open."
	backHalfway  = "Some files could not be put back, and some were. Mimamori's documentation says how to get back the ones that were there."
	backCut      = "mima serve stopped while the thread was going back. Mimamori's documentation says how to get back the files that were there."
	backTooLate  = "This can't be undone any more"
	// notBack ends the turn of a message that came with an order to go back, when the thread did not.
	notBack = "The thread did not go back, so the agent did not get this message"
)

// place is a point in an agent's conversation: right after At, which the agent named, or the start of a new one.
type place struct {
	Session string `json:"session,omitempty"`
	At      string `json:"at,omitempty"`
	Fresh   bool   `json:"fresh,omitempty"`
}

func (p place) known() bool { return p.Fresh || p.At != "" }

// point is what the thread goes back to: right before the prompt numbered Seq.
type point struct {
	Seq   int   `json:"seq"`
	Place place `json:"place"`
	// Tree is the snapshot of the worktree's files, "" without one.
	Tree string `json:"tree,omitempty"`
	// OnDisk says that Tree holds the files under a filter that is off as their bytes on disk (decision 0113).
	OnDisk bool `json:"onDisk,omitempty"`
	// LevelModel and LevelWas are the state's.
	LevelModel string `json:"levelModel,omitempty"`
	LevelWas   string `json:"levelWas,omitempty"`
	// Open says its turn has not ended, and Theirs that its owner did not write its prompt: nothing goes back to that one.
	Open   bool `json:"open,omitempty"`
	Theirs bool `json:"theirs,omitempty"`
}

// left is what the thread was before it went back: what Undo returns to.
type left struct {
	// Seq is the rewind's entry.
	Seq        int     `json:"seq"`
	Session    string  `json:"session,omitempty"`
	Started    bool    `json:"started,omitempty"`
	Fork       *place  `json:"fork,omitempty"`
	LevelModel string  `json:"levelModel,omitempty"`
	LevelWas   string  `json:"levelWas,omitempty"`
	Here       place   `json:"here"`
	Points     []point `json:"points"`
	// Last is how a helper's last turn had ended (helpers.go).
	Last *helperResult `json:"last,omitempty"`
	// Tree is the snapshot of its files, "" without one, and OnDisk as a point's.
	Tree   string `json:"tree,omitempty"`
	OnDisk bool   `json:"onDisk,omitempty"`
	// Late says another message came: the member can't undo it any more. It is kept while the copy is still to be made, for
	// mima to return to if it can't be.
	Late bool `json:"late,omitempty"`
	// Before is what the thread was still to return to itself when it went back.
	Before *left `json:"before,omitempty"`
}

// going is a move under way: a daemon that starts and finds one says that it did not end.
type going struct {
	To    int  `json:"to"`
	Undo  bool `json:"undo,omitempty"`
	Files bool `json:"files,omitempty"`
	// Prompt is the message that came with it.
	Prompt *Entry `json:"prompt,omitempty"`
}

// points are a thread's, ~/.mimamori/threads/<id>.points.json: apart from its state, which is written at each entry.
type points struct {
	List []point `json:"list,omitempty"`
	// Here is where the conversation is, for an agent that names its places as it goes.
	Here place `json:"here"`
	// Left is what Undo returns to, nil once another message came.
	Left  *left  `json:"left,omitempty"`
	Going *going `json:"going,omitempty"`
	// Repo is the repository the snapshots are in, once one was made.
	Repo string `json:"repo,omitempty"`
}

// backOrder is a message's order to go back first. late says why it can't be followed any more.
type backOrder struct {
	to    int
	files bool
	late  string
}

// rewinder is a driver whose agent can copy its conversation up to a place.
type rewinder interface {
	// here is where the conversation is before a turn: unknown when the agent did not say. Called off the lock.
	here(t *thread, st state, noted place) place
	// fork copies the conversation up to p, in a process of its own, and returns the copy's session. now is false for an
	// agent that makes the copy as its next turn starts. It proves that the agent knows p.
	fork(ctx context.Context, t *thread, dir string, p place) (session string, now bool, err error)
}

func turnRefs(id string) string { return "refs/mimamori/turn/" + short(id) + "/" }
func backRefs(id string) string { return "refs/mimamori/back/" + short(id) + "/" }

func (m *Manager) pointsPath(id string) string { return filepath.Join(m.dir(), id+".points.json") }

func (m *Manager) loadPoints(t *thread) {
	raw, err := os.ReadFile(m.pointsPath(t.id))
	if err == nil && json.Unmarshal(raw, &t.points) != nil {
		m.opts.Log("thread %s: unreadable points", t.id)
		t.points = points{}
	}
}

// savePoints is called with the lock held.
func (m *Manager) savePoints(t *thread) {
	raw, _ := json.Marshal(t.points)
	if err := writeAtomic(m.dir(), m.pointsPath(t.id), raw); err != nil {
		m.opts.Log("thread %s: could not save its points: %v", t.id, pathless.Bare(err))
	}
}

// RewindOnce takes the thread back to before the prompt numbered to, with its worktree's files if files, then runs the
// message. When it can't, nothing is changed and the thread says so, the message with it.
func (at Turns) RewindOnce(command, id string, to int, files bool, text, model, mode string, images ...Image) {
	at.send(command, id, message{text: text, model: model, mode: mode, images: images, files: at.files,
		back: &backOrder{to: to, files: files}})
}

// noUndo ends the member's Undo, as another message came. What it would return to is forgotten once the copy is made.
// Called with the lock held.
func (m *Manager) noUndo(t *thread) {
	was := t.points.Left
	switch {
	case was == nil:
		return
	case t.state.Fork == nil:
		t.points.Left = nil
	case was.Late:
		return
	default:
		late := *was
		late.Late = true
		t.points.Left = &late
	}
	m.savePoints(t)
}

// willRewind says whether files may be put back in msg's turn before its agent works: nothing ships until then. Called with
// the lock held.
func (t *thread) willRewind(msg message) bool {
	return msg.back != nil && msg.back.late == "" || t.points.Left != nil && t.state.Fork != nil
}

// plain is why a folder could not be made ready, without what Git said: it names paths.
func plain(failure string) string {
	failure, _, _ = strings.Cut(failure, ": ")
	return failure
}

// bound is a context for a move of the thread, which Stop and Close end.
func (m *Manager) bound(t *thread) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(m.ctx, rewindTime)
	m.mu.Lock()
	t.cancel = cancel
	if t.stopping || m.closing {
		cancel()
	}
	m.mu.Unlock()
	return ctx, func() {
		cancel()
		m.mu.Lock()
		t.cancel = nil
		m.mu.Unlock()
	}
}

// goBack follows msg's order, before its prompt is written, and writes the rewind's entry. It returns why it could not,
// "" when the thread went back.
func (m *Manager) goBack(t *thread, msg message, refusal string) string {
	m.mu.Lock()
	st, order := t.state, *msg.back
	prompt := m.promptEntry(t, msg)
	m.noUndo(t)
	t.went = false
	t.points.Going = &going{To: order.to, Prompt: &prompt}
	m.savePoints(t)
	m.mu.Unlock()
	why := m.moveBack(t, st, order, refusal)
	m.mu.Lock()
	defer m.mu.Unlock()
	t.rewinding = t.points.Left != nil && t.state.Fork != nil
	if m.closing {
		// Left under way: the next daemon says so.
		return why
	}
	t.points.Going = nil
	if why != "" {
		m.opts.Log("thread %s: did not go back", t.id)
		m.emit(t, Entry{Kind: KindRewind, At: stamp(m.opts.Now()), To: order.to, Files: FilesKept, Error: &why})
	}
	m.savePoints(t)
	return why
}

func (m *Manager) moveBack(t *thread, st state, order backOrder, refusal string) string {
	r, can := m.driver(t).(rewinder)
	switch {
	case order.late != "":
		return order.late
	case st.Lost:
		return notHere
	case st.Agent != "" && !ValidAgent(st.Agent):
		return unknownAgent
	case !can:
		return backAgent
	case refusal != "":
		return refusal
	}
	m.mu.Lock()
	i := slices.IndexFunc(t.points.List, func(p point) bool { return p.Seq == order.to && !p.Open && p.Place.known() })
	var to point
	if i >= 0 {
		to = t.points.List[i]
	}
	m.mu.Unlock()
	if i < 0 || (order.files && to.Tree == "") {
		return backNoPlace
	}
	dir, failure := m.ready(t, st)
	if failure != "" {
		return plain(failure)
	}
	next, now := "", false
	if to.Place.Fresh {
		if st.Agent == "" {
			// Its own would be the thread's id, which its first conversation has.
			next = newUUID()
		}
	} else {
		ctx, done := m.bound(t)
		var err error
		next, now, err = r.fork(ctx, t, dir, to.Place)
		stopped := ctx.Err() != nil && m.stopped(t)
		done()
		switch {
		case stopped:
			return backStopped
		case errors.Is(err, errTooNew):
			return backTooNew
		case err != nil:
			m.opts.Log("thread %s: no copy of its conversation: %v", t.id, codeOf(err))
			return backNoCopy
		}
	}
	m.mu.Lock()
	if t.stopping || m.closing {
		m.mu.Unlock()
		return backStopped
	}
	// The rules may have changed meanwhile: they are asked again right before anything moves.
	if refusal := m.fits(t); refusal != "" {
		m.mu.Unlock()
		return refusal
	}
	// So are a ship and a helper.
	if t.shipping || m.helped(t) {
		busy := backHelped
		if t.shipping {
			busy = backShipping
		}
		m.mu.Unlock()
		return busy
	}
	seq := t.state.Next
	t.points.Going.Files = order.files
	m.savePoints(t)
	m.mu.Unlock()
	kept, onDisk, why := m.moveFiles(t, st, dir, seq, order.files, to.Tree, to.OnDisk)
	if why != "" {
		return why
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// What waited for the reset of a usage limit came after the point too.
	m.takenBack(t)
	// Another entry may have come meanwhile: Undo names the one written now.
	t.points.Left = &left{Seq: t.state.Next, Session: t.state.Session, Started: t.state.Started, Fork: t.state.Fork,
		LevelModel: t.state.LevelModel, LevelWas: t.state.LevelWas, Here: t.points.Here, Points: t.points.List, Last: t.state.Last, Tree: kept,
		OnDisk: onDisk, Before: t.points.Left}
	t.went = true
	t.points.List = slices.Clone(t.points.List[:i])
	t.points.Here, t.points.Going = to.Place, nil
	t.state.Session, t.state.Started, t.state.Fork = next, false, nil
	t.notesLost()
	t.state.LevelModel, t.state.LevelWas = to.LevelModel, to.LevelWas
	if !to.Place.Fresh && !now {
		t.state.Fork = &place{Session: to.Place.Session, At: to.Place.At}
	}
	m.unwatch(t)
	done := FilesKept
	if order.files {
		done = FilesRestored
	}
	m.savePoints(t)
	m.emit(t, Entry{Kind: KindRewind, At: stamp(m.opts.Now()), To: order.to, Files: done})
	m.opts.Log("thread %s: went back, files %s", t.id, done)
	return ""
}

func (m *Manager) stopped(t *thread) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return t.stopping || m.closing
}

// moveFiles keeps the worktree's files as they are under the entry seq, and puts tree back if restore, by onDisk (a
// point's). It returns the snapshot of what was there, whether it holds the bytes on disk, and why nothing moved, or not
// all of it. Outside a worktree it does nothing.
func (m *Manager) moveFiles(t *thread, st state, dir string, seq int, restore bool, tree string, onDisk bool) (kept string, keptOnDisk bool, why string) {
	if !st.Worktree {
		return "", false, ""
	}
	t.tree.Lock()
	defer t.tree.Unlock()
	// Neither Stop nor the daemon's end cuts it: half of the files would be there.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), rewindTime)
	defer cancel()
	ref := backRefs(t.id) + fmt.Sprint(seq)
	if !restore {
		kept, err := changes.SnapshotWorktree(ctx, dir, credentials.Dir(m.opts.Home), ref)
		if err != nil {
			m.opts.Log("thread %s: no snapshot of its files as it goes back", t.id)
		}
		return kept, true, ""
	}
	kept, err := changes.Restore(ctx, dir, credentials.Dir(m.opts.Home), ref, tree, onDisk)
	switch {
	case errors.Is(err, changes.ErrHalfway):
		m.opts.Log("thread %s: its files were put back in part", t.id)
		return "", false, backHalfway
	case err != nil:
		m.opts.Log("thread %s: its files were not put back", t.id)
		return "", false, backFiles
	}
	return kept, onDisk, ""
}

// UndoOnce returns the thread to what it was before the rewind numbered to, its worktree's files with it, as long as no
// other message came. It starts no agent.
func (m *Manager) UndoOnce(command, id string, to int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if !ok {
		t = &thread{id: id, state: state{Lost: true}}
		m.threads[id] = t
	}
	if t.handled(command) {
		m.opts.Log("thread %s: undo already taken", id)
		return
	}
	t.take(command)
	// It would go on with what is undone (resume.go).
	m.unplan(t)
	running, waiting := t.pending()
	why := ""
	switch {
	case t.state.Lost:
		why = notHere
	case running || waiting > 0:
		why = backBusy
	case t.shipping:
		why = backShipping
	case m.helped(t):
		why = backHelped
	case t.points.Left == nil || t.points.Left.Late || t.points.Left.Seq != to || len(t.state.Parked) > 0:
		why = backTooLate
	}
	if why != "" {
		m.emit(t, Entry{Kind: KindRewind, At: stamp(m.opts.Now()), To: to, Files: FilesKept, Undo: true, Error: &why})
		return
	}
	t.busy, t.rewinding, t.stopping = true, true, false
	t.state.Rest = ""
	t.state.Limit, t.state.LimitOut = nil, nil
	was := *t.points.Left
	t.points.Going = &going{To: to, Undo: true, Files: was.Tree != ""}
	m.savePoints(t)
	m.save(t)
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		m.undo(t, was)
		m.mu.Lock()
		defer m.mu.Unlock()
		t.rewinding, t.barred = false, false
		if m.closing {
			return
		}
		m.settleSent(t)
		if t.stopping {
			// The room counted it working for a message that came meanwhile, which the stop dropped.
			t.stopping = false
			m.emit(t, turnEntry(m.opts.Now(), StatusStopped, ""))
		}
		t.state.Due = t.state.Dir != ""
		m.report(t)
		t.busy = false
		if len(t.queue) > 0 {
			var msg message
			msg, t.queue = t.queue[0], t.queue[1:]
			t.take(msg.command)
			m.begin(t, msg)
			return
		}
		m.save(t)
		m.wake(t)
		m.clean(t)
	}()
}

// returned undoes going back when the copy the next turn makes could not be made: the thread is as it was. That turn is
// the one it went back for or, when its agent never started, a later one's. Called off the lock, by that turn.
func (m *Manager) returned(t *thread) {
	m.mu.Lock()
	was := t.points.Left
	// A ship that began before the turn commits what is there: the next turn returns to it.
	owed := was != nil && t.state.Fork != nil && !t.shipping
	m.mu.Unlock()
	if owed {
		m.undo(t, *was)
	}
}

// undo returns the thread to what it was, and writes the entry that says so. Called off the lock, t busy.
func (m *Manager) undo(t *thread, was left) {
	m.mu.Lock()
	st := t.state
	m.mu.Unlock()
	why, files := "", FilesKept
	if was.Tree != "" {
		dir, failure := m.ready(t, st)
		why = plain(failure)
		if why == "" {
			m.mu.Lock()
			seq := t.state.Next
			m.mu.Unlock()
			files = FilesRestored
			_, _, why = m.moveFiles(t, st, dir, seq, true, was.Tree, was.OnDisk)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := Entry{Kind: KindRewind, At: stamp(m.opts.Now()), To: was.Seq, Files: files, Undo: true}
	t.points.Going = nil
	if why != "" {
		entry.Files, entry.Error = FilesKept, &why
	} else {
		t.state.Session, t.state.Started, t.state.Fork = was.Session, was.Started, was.Fork
		t.notesLost()
		t.state.LevelModel, t.state.LevelWas = was.LevelModel, was.LevelWas
		t.points.List, t.points.Here, t.points.Left = was.Points, was.Here, was.Before
		t.went = false
		if t.state.Lead != "" {
			t.state.Last = was.Last
			m.retell(t)
		}
	}
	m.savePoints(t)
	m.emit(t, entry)
	m.opts.Log("thread %s: undid going back: %t", t.id, why == "")
}

// notes records the point of a prompt about to be given to the agent: where the conversation is, and the files.
// Best effort: a turn never waits on more than a snapshot, nor fails for it.
func (m *Manager) notes(t *thread, msg message, seq int, dir string) {
	r, can := m.driver(t).(rewinder)
	if !can {
		return
	}
	m.mu.Lock()
	st, noted := t.state, t.points.Here
	m.mu.Unlock()
	p := point{Seq: seq, Place: r.here(t, st, noted), LevelModel: st.LevelModel, LevelWas: st.LevelWas, Open: true,
		Theirs: msg.watch || msg.from != ""}
	repo := ""
	if st.Worktree && !p.Theirs {
		ctx, cancel := context.WithTimeout(m.ctx, gitTime)
		defer cancel()
		tree, err := changes.SnapshotWorktree(ctx, dir, credentials.Dir(m.opts.Home), turnRefs(t.id)+fmt.Sprint(seq))
		if err != nil {
			m.opts.Log("thread %s: no snapshot of its files", t.id)
		} else {
			p.Tree, p.OnDisk = tree, true
			repo = repositoryOf(ctx, dir).common
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.points.List = append(t.points.List, p)
	t.points.Here = place{}
	if repo != "" {
		t.points.Repo = repo
	}
	t.moved = false
	m.savePoints(t)
}

// noted ends the point of a turn whose process is over: one the agent never got holds nothing to go back to, and leaves
// the conversation where it was.
func (m *Manager) noted(t *thread) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := len(t.points.List) - 1
	if i < 0 || !t.points.List[i].Open {
		return
	}
	if !t.moved {
		t.points.Here = t.points.List[i].Place
	}
	if t.cmd == nil {
		t.points.List = t.points.List[:i]
	}
	m.savePoints(t)
}

// said notes where the conversation now is, for an agent that names its places as it goes: "" when what it did has no
// name. Called with the lock held.
func (t *thread) said(at string) { t.points.Here = place{Session: t.state.Session, At: at} }

// closePoint says what the turn that ends can be gone back to, and closes its point. Called with the lock held.
func (m *Manager) closePoint(t *thread) string {
	i := len(t.points.List) - 1
	if i < 0 || !t.points.List[i].Open {
		return ""
	}
	p := &t.points.List[i]
	p.Open = false
	defer m.savePoints(t)
	switch {
	case p.Theirs, !p.Place.known():
		t.points.List = t.points.List[:i]
		return ""
	case p.Tree != "":
		return BackFiles
	}
	return BackTalk
}

// cutGoing says that a move did not end, as the daemon it ran in stopped, and whether there was one. Called with the lock
// held, by Open.
func (m *Manager) cutGoing(t *thread) bool {
	g := t.points.Going
	if g == nil {
		return false
	}
	t.points.Going = nil
	m.savePoints(t)
	why := backStopped
	if g.Files {
		why = backCut
	}
	m.emit(t, Entry{Kind: KindRewind, At: stamp(m.opts.Now()), To: g.To, Files: FilesKept, Undo: g.Undo, Error: &why})
	if g.Prompt != nil {
		m.emit(t, *g.Prompt)
	}
	return true
}

// forgetPoints removes the snapshots of a thread that is gone.
func (m *Manager) forgetPoints(ctx context.Context, id string) {
	m.mu.Lock()
	dir := ""
	if t, ok := m.threads[id]; ok {
		dir = t.points.Repo
	}
	m.mu.Unlock()
	if dir == "" {
		return
	}
	changes.ForgetUnder(ctx, dir, turnRefs(id))
	changes.ForgetUnder(ctx, dir, backRefs(id))
}
