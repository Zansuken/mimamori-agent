package drive

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/changes"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// Where the work stands as a new agent takes it over (MIM-269, decision 0131 as amended): the last commit, whether
// something isn't committed, and what an earlier agent may have left running, each only when mima knows it. It is read as
// the new agent's first turn starts, once what the stopped one left is committed (switch.go) and the setup has run
// (setup.go). The agent alone is told: it is in no entry, no state file and no log.

const (
	// standsTime bounds Git's look.
	standsTime = 10 * time.Second
	// shortHash is how much of a commit's hash is told.
	shortHash = 10
)

// leftRunning is what a thread's turns left behind them, in memory only: after a restart of mima nothing is known of it.
type leftRunning struct {
	mu sync.Mutex
	// groups are the process groups that still had a process as their turn's own one ended (proc_unix.go).
	groups []int
	// tasks are the background tasks Claude Code had as its last process ended.
	tasks int
}

// processEnded notes a turn's process that just ended, when something it started is still there.
func (l *leftRunning) processEnded(pid int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
	if groupAlive(pid) && !slices.Contains(l.groups, pid) {
		l.groups = append(l.groups, pid)
	}
}

// look forgets the groups that ended, as each turn starts and ends: an id may be given to another program later.
func (l *leftRunning) look() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
}

// drop is look, with the list held.
func (l *leftRunning) drop() {
	l.groups = slices.DeleteFunc(l.groups, func(one int) bool { return !groupAlive(one) })
}

func (l *leftRunning) hadTasks(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tasks = n
}

// now says whether something a turn started is still there, and how many tasks Claude Code had.
func (l *leftRunning) now() (still bool, tasks int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
	return len(l.groups) > 0, l.tasks
}

// stands is the handover's part on where the work stands in dir, "" when nothing is known. Called without the lock.
func (m *Manager) stands(t *thread, dir string) string {
	ctx, cancel := context.WithTimeout(m.ctx, standsTime)
	defer cancel()
	var lines []string
	if head := changes.Head(ctx, dir); len(head) > shortHash {
		// Its hash alone: its message is words an agent may have written, and the new one has Git.
		lines = append(lines, "The last commit is "+head[:shortHash]+".")
	}
	if some, known := changes.Uncommitted(ctx, dir, credentials.Dir(m.opts.Home)); known && some {
		lines = append(lines, "Some changes in this folder are not committed.")
	} else if known {
		lines = append(lines, "No change in this folder is left uncommitted.")
	}
	still, tasks := t.left.now()
	if still {
		lines = append(lines, "Something an earlier turn of this thread started is still running on this computer.")
	}
	if tasks > 0 {
		lines = append(lines, fmt.Sprintf("Claude Code had %d background %s when it last ended: Mimamori doesn't know whether %s.",
			tasks, noun(tasks, "task", "tasks"), noun(tasks, "it still runs", "they still run")))
	}
	if lines == nil {
		return ""
	}
	return "## Where the work stands\n" + strings.Join(append(lines, "Mimamori doesn't know whether any check passed."), "\n")
}

// handed is the handover as the agent reads it before the owner's message, with where the work stands in dir as it is now,
// "" when the thread has none to give. Called without the lock.
func (m *Manager) handed(t *thread, dir string) string {
	m.mu.Lock()
	text := t.state.Handover
	m.mu.Unlock()
	if text == "" {
		return ""
	}
	if now := m.stands(t, dir); now != "" {
		text += "\n\n" + now
	}
	return text + handoverEnd
}
