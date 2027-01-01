package drive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// A thread's changes and its worktree's clean-up (MIM-76, decision 0088). After each turn the thread's folder is
// compared with where the thread started, off the turn's path: a failure here never fails a turn.

const (
	// gitTime bounds each comparison, snapshot or clean-up.
	gitTime = 30 * time.Second
	// removeWait is how long a worktree waits for the others of its repository to go: one that waited in vain goes at the
	// next sweep.
	removeWait = 2 * time.Minute
	// treeTime bounds the making of a helper's worktree: a filter of the member's may download its files.
	treeTime = 5 * time.Minute
	// lookEvery is how often a thread-look may compare again.
	lookEvery = 15 * time.Second
	// A thread without a turn for idleTree loses its worktree; a week later, when the room has deleted it too (90 days
	// after its last message), what this machine kept of it.
	idleTree = 90 * 24 * time.Hour
	idleGone = 97 * 24 * time.Hour
)

// What became of a thread: the state's Rest.
const (
	restArchived = "archived"
	restGone     = "gone"
)

// Why nothing could be compared.
const (
	reasonNoGit  = "no-git"
	reasonFailed = "failed"
	// reasonNoStart: the project's clone was on no branch, and no branch of origin's shares a commit with the thread's: where
	// its changes start can't be told, and showing the files of others as its own would be false (MIM-244).
	reasonNoStart = "no-start"
)

// ChangedFile is packages/protocol ChangedFile.
type ChangedFile struct {
	Path    string  `json:"path"`
	From    *string `json:"from"`
	State   string  `json:"state"`
	Added   int     `json:"added"`
	Removed int     `json:"removed"`
	Patch   *string `json:"patch"`
	Omitted *string `json:"omitted"`
}

// Changes is packages/protocol ThreadChanges.
type Changes struct {
	At     string   `json:"at"`
	Place  string   `json:"place"`
	Branch *string  `json:"branch"`
	Base   *string  `json:"base"`
	Into   []string `json:"into"`
	// Pulls says its branch's remote is on GitHub, where a pull request can be opened.
	Pulls   bool          `json:"pulls"`
	Files   []ChangedFile `json:"files"`
	More    int           `json:"more"`
	Added   int           `json:"added"`
	Removed int           `json:"removed"`
	Masked  bool          `json:"masked"`
	Reason  *string       `json:"reason"`
	// Unsure says that files under a filter that is off were left out, as mima can't tell whether they changed (decision
	// 0113). Sent only to a server that takes it (serve's daemon).
	Unsure bool `json:"unsure,omitempty"`
}

// Report is a thread's latest changes, not yet acked.
type Report struct {
	Thread  string
	Rev     int
	Changes Changes
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// short names a thread's worktree, branch and snapshot.
func short(id string) string { return id[:8] }

func snapshotRef(id string) string { return "refs/mimamori/" + short(id) }

func treeBranch(id string) string { return "mimamori/" + short(id) }

func (m *Manager) treeOf(id string) string {
	return filepath.Join(credentials.Dir(m.opts.Home), "worktrees", short(id))
}

// begins records where the thread starts, before its first turn: what its changes are compared with. Best effort: a
// thread without it says its changes can't be read.
func (m *Manager) begins(t *thread, dir string) {
	m.mu.Lock()
	st := t.state
	m.mu.Unlock()
	if st.From != "" {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	if !changes.InRepository(ctx, dir) {
		return
	}
	base, from := st.Base, ""
	if st.Worktree {
		if base == "" {
			// Made before its base was kept: the linked folder's branch is the best there is.
			if folder, ok := m.linked(st.Path); ok {
				base = changes.Branch(ctx, folder)
			}
		}
		from = countedFrom(ctx, dir, st, base, changes.Head(ctx, dir))
	} else {
		var err error
		if from, err = changes.Snapshot(ctx, dir, credentials.Dir(m.opts.Home), snapshotRef(t.id)); err != nil {
			m.opts.Log("thread %s: no snapshot of its folder", t.id)
			return
		}
	}
	m.mu.Lock()
	t.state.Base, t.state.From, t.state.OnDisk = base, from, !st.Worktree
	m.save(t)
	m.mu.Unlock()
}

// intoOf lists the branches a pull request of the thread's branch may go into: the panel offers them, and a ship or a
// continued thread is checked against the same. A worktree made from a clone on no branch has no base to start from
// (MIM-244): it is offered the branch of origin's it was put on, then the default branch.
func intoOf(ctx context.Context, dir string, st state) []string {
	if st.Worktree && st.Base == "" {
		start, _ := detachedStart(ctx, dir, st)
		return changes.DetachedInto(ctx, dir, start)
	}
	return changes.Into(ctx, dir, st.Base)
}

// detachedStart is where the changes of a worktree made from a clone on no branch start: the latest commit its branch
// shares with origin (MIM-244), or, when origin has no branch to share one with, the commit the worktree was made from.
// "" when origin has branches and none shares a commit with the thread's: it can't be told.
func detachedStart(ctx context.Context, dir string, st state) (string, bool) {
	start, branches := changes.DetachedStart(ctx, dir, changes.Branch(ctx, dir))
	if start == "" && branches == 0 {
		return st.From, st.From != ""
	}
	return start, start != ""
}

// countedFrom is the commit a worktree thread's changes are counted from. A continued thread's base was fetched from the
// remote that had its branch, origin or not (decision 0098): it is looked for on every one.
func countedFrom(ctx context.Context, dir string, st state, base, fallback string) string {
	var remotes []string
	if st.Continued {
		remotes = changes.Remotes(ctx, dir)
	}
	return changes.Start(ctx, dir, base, fallback, remotes...)
}

// report compares the thread's folder again, in the background: one comparison at a time, and one more after it when
// asked meanwhile, or while the thread begins. Called with the lock held.
func (m *Manager) report(t *thread) {
	if m.closing || t.cleaning || t.state.Dir == "" {
		return
	}
	if t.reporting || t.beginning {
		t.again = true
		return
	}
	t.reporting = true
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		for {
			m.mu.Lock()
			st := t.state
			m.mu.Unlock()
			got, ok := m.compare(st, &t.masker)
			m.mu.Lock()
			t.comparedAt = m.opts.Now()
			if m.closing {
				// Due stays in the state: the next daemon compares again.
				t.reporting = false
				m.mu.Unlock()
				return
			}
			if ok {
				m.offer(t, got)
			}
			if !t.shipping {
				m.mu.Unlock()
				// What the comparison found of where a pull request may go, which it needn't find again.
				var into []string
				if ok && got.Reason == nil {
					into = got.Into
				}
				m.follow(t, st, into)
				m.mu.Lock()
			}
			if !t.again {
				t.reporting = false
				m.clean(t)
				m.mu.Unlock()
				return
			}
			t.again = false
			m.mu.Unlock()
		}
	}()
}

// offer keeps the changes as the thread's latest, unless they are the ones already there. Called with the lock held.
func (m *Manager) offer(t *thread, got Changes) {
	if t.changes != nil {
		same := *t.changes
		same.At = got.At
		if reflect.DeepEqual(same, got) {
			t.state.Due = t.state.Rev > t.acked
			m.save(t)
			return
		}
	}
	t.changes = &got
	t.state.Rev++
	t.state.Due = true
	m.save(t)
	m.signal()
}

// Reports is each thread's latest changes the room has not acked.
func (m *Manager) Reports() []Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Report
	for _, id := range m.ids() {
		if t := m.threads[id]; t.changes != nil && t.state.Due {
			all = append(all, Report{Thread: id, Rev: t.state.Rev, Changes: *t.changes})
		}
	}
	return all
}

// AckChanges says the room stored the report rev.
func (m *Manager) AckChanges(id string, rev int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || rev < t.state.Rev {
		return
	}
	t.acked = rev
	t.state.Due = false
	m.save(t)
}

// ReportAgain offers the thread's latest changes once more, under a new rev, when they say that files were left out or
// that their start can't be told: the report went without it to a server that had not yet said it takes it.
func (m *Manager) ReportAgain(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || t.changes == nil || !t.changes.Unsure && (t.changes.Reason == nil || *t.changes.Reason != reasonNoStart) {
		return
	}
	t.state.Rev++
	t.state.Due = true
	m.save(t)
	m.signal()
}

// Look compares the thread's folder again: its owner looks at its changes.
func (m *Manager) Look(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok || m.opts.Now().Sub(t.comparedAt) < lookEvery {
		return
	}
	m.report(t)
}

// compare says what changed, and false when there is nothing to say: the worktree is gone, its last report stands.
func (m *Manager) compare(st state, masker *mask.Masker) (Changes, bool) {
	c := Changes{At: stamp(m.opts.Now()), Place: "folder", Into: []string{}, Files: []ChangedFile{}}
	if st.Worktree {
		c.Place = "worktree"
	}
	if !isDir(st.Dir) {
		return Changes{}, false
	}
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	if !changes.InRepository(ctx, st.Dir) {
		reason := reasonNoGit
		if ctx.Err() != nil {
			reason = reasonFailed
		}
		c.Reason = &reason
		return c, true
	}
	branch := changes.Branch(ctx, st.Dir)
	c.Branch = orNull(masker.Text(branch))
	from := st.From
	if st.Worktree {
		c.Base = orNull(st.Base)
		c.Pulls = changes.OnGitHub(ctx, st.Dir, changes.Remote(ctx, st.Dir, branch))
		if st.Base == "" {
			// The clone was on no branch, and the thread's branch may have moved to the latest of another since (MIM-244):
			// it starts where it still shares a commit with origin, its own pushed branch left out.
			from, _ = detachedStart(ctx, st.Dir, st)
			c.Into = changes.DetachedInto(ctx, st.Dir, from)
			if from == "" && ctx.Err() == nil {
				reason := reasonNoStart
				c.Reason = &reason
				return c, true
			}
		} else {
			c.Into = changes.Into(ctx, st.Dir, st.Base)
			from = countedFrom(ctx, st.Dir, st, st.Base, st.From)
		}
	}
	failed := reasonFailed
	if from == "" {
		c.Reason = &failed
		return c, true
	}
	found, err := changes.Compare(ctx, st.Dir, credentials.Dir(m.opts.Home), from, !st.Worktree && st.OnDisk, masker)
	if err != nil {
		c.Reason = &failed
		return c, true
	}
	c.More, c.Added, c.Removed, c.Masked, c.Unsure = found.More, found.Added, found.Removed, found.Masked, found.Unsure
	for _, f := range found.Files {
		c.Files = append(c.Files, ChangedFile{Path: f.Path, From: orNull(f.From), State: f.State, Added: f.Added, Removed: f.Removed,
			Patch: f.Patch, Omitted: orNull(f.Omitted)})
	}
	return c, true
}

// Rest says the thread was archived, or deleted (gone): what it left on the machine goes, when nothing would be lost.
func (m *Manager) Rest(id string, gone bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[id]
	if !ok {
		if gone {
			m.forget(id)
			m.removeFiles(id)
			m.removeRuns(id)
		}
		return
	}
	// An archived or deleted thread is not watched (MIM-137), nor resumed.
	m.unwatch(t)
	m.forgetResume(t)
	// Nor does a command run in it, or a turn wait for its setup.
	if t.setting != nil {
		m.stop(t)
	}
	m.endRuns(t, whyRest)
	if gone {
		t.state.Rest = restGone
		// Its helpers go on as ordinary threads; a helper's own lead no longer has it (MIM-135).
		m.resolveAll(t, leadHalted)
		m.alone(id)
		if lead := m.lead(t); lead != nil {
			m.drop(lead, t.state.Number)
			t.state.Lead, t.state.Number = "", 0
		}
	} else {
		m.halt(t)
		if t.state.Rest == "" {
			t.state.Rest = restArchived
		}
	}
	m.save(t)
	m.clean(t)
}

// Sweep cleans up after the threads at rest, or left alone for long: once a day, a worktree kept for its unpushed work is
// looked at again.
func (m *Manager) Sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.opts.Now()
	for _, id := range m.ids() {
		t := m.threads[id]
		if t.busy || t.shipping {
			continue
		}
		switch idle := now.Sub(time.UnixMilli(t.state.At)); {
		case idle > idleGone:
			t.state.Rest = restGone
		case idle > idleTree && t.state.Rest == "":
			t.state.Rest = restArchived
		}
		m.clean(t)
	}
	m.sweepFiles()
}

// clean removes what a thread at rest left on the machine, in the background, unless it works, ships or is being
// compared: each ends by calling it again. Called with the lock held.
func (m *Manager) clean(t *thread) {
	if t.state.Rest == "" || t.busy || t.shipping || t.reporting || t.cleaning || m.closing {
		return
	}
	t.cleaning = true
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		// A turn that starts meanwhile waits here, then makes the worktree again.
		t.tree.Lock()
		defer t.tree.Unlock()
		m.mu.Lock()
		st, rests := t.state, !t.busy && !t.shipping && t.state.Rest != ""
		m.mu.Unlock()
		if rests {
			// A folder a command runs in can't be removed on Windows, nor should it be anywhere.
			m.awaitRuns(t, whyRest)
		}
		tidied := rests && m.tidy(t.id, st)
		// Its files go with it, where its worktree stays for what it holds too (decision 0119).
		if rests && st.Rest == restGone {
			m.removeFiles(t.id)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if rests && st.Rest == restGone {
			m.forgetRuns(t)
		}
		t.cleaning = false
		if !tidied || t.busy || t.shipping || t.state.Rest != restGone {
			return
		}
		delete(m.threads, t.id)
		for _, path := range []string{m.statePath(t.id), m.journalPath(t.id), m.knownPath(t.id), m.pointsPath(t.id), m.reportsPath(t.id)} {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				m.opts.Log("thread %s: could not delete its files: %v", t.id, pathless.Bare(err))
			}
		}
	}()
}

// tidy removes the thread's worktree, or its snapshot once it is gone. It says whether nothing is left to remove.
func (m *Manager) tidy(id string, st state) bool {
	if st.Dir == "" {
		return true
	}
	// The daemon's stop waits for it: a worktree half removed would look like unsaved work.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), gitTime)
	defer cancel()
	if !st.Worktree {
		if st.Rest == restGone && st.From != "" {
			changes.Forget(ctx, st.Dir, snapshotRef(id))
		}
		return true
	}
	gone := func() bool {
		if st.Rest == restGone {
			// The wait for its turn may have used up ctx.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), gitTime)
			defer cancel()
			m.forgetPoints(ctx, id)
		}
		return true
	}
	if _, err := os.Stat(st.Dir); errors.Is(err, os.ErrNotExist) {
		return gone()
	}
	if !changes.SettledUnasked(ctx, st.Dir, credentials.Dir(m.opts.Home), st.Base) && !m.merged(ctx, st) {
		m.opts.Log("thread %s: its worktree stays: it holds work that is nowhere else", id)
		return false
	}
	branch := changes.Branch(ctx, st.Dir)
	// The daemon's stop ends this wait, never a removal.
	turn, leave := context.WithTimeout(m.ctx, removeWait)
	defer leave()
	if err := changes.RemoveWorktree(turn, st.Dir, credentials.Dir(m.opts.Home), gitTime); err != nil {
		m.opts.Log("thread %s: its worktree could not be removed: %v", id, pathless.Bare(err))
		return false
	}
	m.mu.Lock()
	if t, ok := m.threads[id]; ok && branch != "" {
		t.state.Branch = branch
		m.save(t)
	}
	m.mu.Unlock()
	m.opts.Log("thread %s: its worktree was removed", id)
	return gone()
}

// linked is the folder linked at that home-relative path, if it is one and still there.
func (m *Manager) linked(path string) (string, bool) {
	if path == "" || !oneOf(path, m.opts.Links()) {
		return "", false
	}
	folder := m.opts.Home
	if path != "~" {
		folder = filepath.Join(m.opts.Home, filepath.FromSlash(strings.TrimPrefix(path, "~/")))
	}
	info, err := os.Stat(folder)
	return folder, err == nil && info.IsDir()
}
