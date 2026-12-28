package drive

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/cmdline"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// A project's commands in a thread (MIM-166, decision 0123): the last run of each, started by the thread's owner, and
// what the room is told of them. The setup before the agent is in setup.go. Nothing here starts without agreed.

const (
	// setupTime and runTime are the longest a setup and any other command run.
	setupTime = 15 * time.Minute
	runTime   = 8 * time.Hour
	// runPulse is how often a run is looked at, for its time and for what it printed.
	runPulse = time.Second
	// What it printed is told every outputSoon in its first minute, then every outputLater.
	outputSoon  = 5 * time.Second
	outputLater = 15 * time.Second

	// maxRuns, maxRunLines and maxRunOutput are packages/protocol's (commands.ts).
	maxRuns      = 12
	maxRunLines  = 200
	maxRunOutput = 20_000
	// beside the setup, a project has namedRuns commands: past them, those it no longer has go first.
	namedRuns = 5
)

// KeySetup names the project's setup among its commands; the others go by their id.
const KeySetup = "setup"

// How a run stands (packages/protocol RunState).
const (
	RunAsking  = "asking"
	RunRunning = "running"
	RunPassed  = "passed"
	RunFailed  = "failed"
	RunStopped = "stopped"
	RunSkipped = "skipped"
)

// Why it did not end by itself, or did not run (packages/protocol RunWhy).
const (
	whyTimeout     = "timeout"
	whyHours       = "hours"
	whyNotStarted  = "not-started"
	whyDaemon      = "daemon"
	whyRest        = "rest"
	whyDrivingOff  = "driving-off"
	whyNotAgreed   = "not-agreed"
	whyLeadChanged = "lead-changed"
	whyNoAnswer    = "no-answer"
	whyNoFolder    = "no-folder"
	whySetupFirst  = "setup-first"
)

// CommandRun is packages/protocol CommandRun.
type CommandRun struct {
	ID  string `json:"id"`
	Key string `json:"key"`
	// Name is nil for the setup, Text nil when the room did not say it.
	Name      *string `json:"name"`
	Text      *string `json:"text"`
	Place     string  `json:"place"`
	State     string  `json:"state"`
	Why       *string `json:"why"`
	Code      *int    `json:"code"`
	StartedAt *string `json:"startedAt"`
	EndedAt   *string `json:"endedAt"`
	Output    string  `json:"output"`
	Cut       bool    `json:"cut"`
}

func (r CommandRun) text() string {
	if r.Text == nil {
		return ""
	}
	return *r.Text
}

// RunsReport is the last run of each command of a thread, not yet acked.
type RunsReport struct {
	Thread string
	Rev    int
	Runs   []CommandRun
}

// CommandTexts are a command's texts, "" where a system has none.
type CommandTexts struct{ Windows, Unix string }

// here is the text for this system.
func (c CommandTexts) here() string {
	if windows {
		return c.Windows
	}
	return c.Unix
}

// RunOrder is a command the thread's owner starts, as the project's settings hold it.
type RunOrder struct {
	Key, Name string
	// Project is the one these texts are of, as the room says it: they run in no thread of another (follow).
	Project string
	Texts   CommandTexts
}

// RunAnswer is what the owner says of a run: "agree" to Text, "skip" it, or "stop" it.
type RunAnswer struct{ Run, Do, Text string }

// kept is a run on disk, with the processes it started: the next `mima` ends them after a crash.
type kept struct {
	CommandRun
	// Asked is all a yes to it would be to, as it was when its owner was asked (agreeTo).
	Asked     *agreement       `json:"asked,omitempty"`
	Processes []cmdline.Member `json:"processes,omitempty"`
}

// runs is a thread's, in ~/.mimamori/commands/threads/<id>.json.
type runs struct {
	Rev  int    `json:"rev"`
	Due  bool   `json:"due"`
	List []kept `json:"runs"`
}

// live is a run whose command is there.
type live struct {
	run     string
	process *cmdline.Process
	limit   time.Duration
	began   time.Time
	// as and why are how it ends when it is ended, "" while nobody ended it.
	as, why string
	done    chan struct{}
}

var errEnded = errors.New("ended before it started")

// ended writes on run how it was ended. Called with the lock held.
func (l *live) ended(run *kept) {
	run.State, run.Code = l.as, nil
	if l.why != "" {
		run.Why = &l.why
	}
}

func (m *Manager) runsPath(id string) string {
	return filepath.Join(m.commandsDir(), "threads", id+".json")
}

// loadRuns reads a thread's runs as the daemon starts, and returns the processes an earlier one left: what ran then is
// stopped, and a setup that waited for its owner asks again with the next message.
func (m *Manager) loadRuns(t *thread) []cmdline.Member {
	raw, err := os.ReadFile(m.runsPath(t.id))
	if err != nil || json.Unmarshal(raw, &t.runs) != nil {
		return nil
	}
	var left []cmdline.Member
	changed := false
	list := t.runs.List[:0]
	for _, run := range t.runs.List {
		left = append(left, run.Processes...)
		run.Processes = nil
		switch {
		case run.State == RunRunning:
			run.State, run.Why, run.EndedAt = RunStopped, ptr(whyDaemon), ptr(stamp(m.opts.Now()))
			changed = true
			m.opts.Log("thread %s: a command ended with the daemon", t.id)
		case run.State == RunAsking && run.Key == KeySetup:
			changed = true
			continue
		}
		list = append(list, run)
	}
	t.runs.List = list
	if changed {
		m.offerRuns(t)
	}
	return left
}

func ptr[T any](v T) *T { return &v }

// saveRuns writes the thread's runs. Called with the lock held.
func (m *Manager) saveRuns(t *thread) error {
	raw, err := json.Marshal(t.runs)
	if err != nil {
		return err
	}
	path := m.runsPath(t.id)
	if err := pathless.Bare(writeAtomic(filepath.Dir(path), path, raw)); err != nil {
		m.opts.Log("thread %s: could not save its commands: %v", t.id, pathless.Bare(err))
		return err
	}
	return nil
}

// offerRuns has the room told of the thread's runs. Called with the lock held.
func (m *Manager) offerRuns(t *thread) {
	t.runs.Rev++
	t.runs.Due = true
	_ = m.saveRuns(t)
	m.signal()
}

// Runs is each thread's runs the room has not stored.
func (m *Manager) Runs() []RunsReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []RunsReport
	for _, id := range m.ids() {
		t := m.threads[id]
		if !t.runs.Due {
			continue
		}
		report := RunsReport{Thread: id, Rev: t.runs.Rev, Runs: []CommandRun{}}
		for _, run := range t.runs.List {
			report.Runs = append(report.Runs, run.CommandRun)
		}
		all = append(all, report)
	}
	return all
}

// AckRuns says the room stored the report rev.
func (m *Manager) AckRuns(id string, rev int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.threads[id]; ok && t.runs.Due && rev >= t.runs.Rev {
		t.runs.Due = false
		_ = m.saveRuns(t)
	}
}

// forgetRuns forgets a thread's commands and what they printed, once it is deleted. Called with the lock held.
func (m *Manager) forgetRuns(t *thread) {
	t.runs = runs{Rev: t.runs.Rev}
	m.removeRuns(t.id)
}

// removeRuns removes what is kept of a thread's commands.
func (m *Manager) removeRuns(id string) {
	if err := os.Remove(m.runsPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.opts.Log("thread %s: its commands could not be removed: %v", id, pathless.Bare(err))
	}
}

// runOf is the thread's last run of a command, and runAt the one with that id, nil for none. With the lock held.
func (t *thread) runOf(key string) *kept {
	return t.findRun(func(run kept) bool { return run.Key == key })
}

func (t *thread) runAt(id string) *kept {
	return t.findRun(func(run kept) bool { return run.ID == id })
}

func (t *thread) findRun(is func(kept) bool) *kept {
	if i := slices.IndexFunc(t.runs.List, is); i >= 0 {
		return &t.runs.List[i]
	}
	return nil
}

// newRun is a run of order in the thread, in that state.
func (m *Manager) newRun(t *thread, order RunOrder, state, why string) CommandRun {
	run := CommandRun{ID: newUUID(), Key: order.Key, Place: placeOf(t.state), State: state}
	if order.Key != KeySetup {
		run.Name = &order.Name
	}
	if text := order.Texts.here(); text != "" {
		run.Text = &text
	}
	if why != "" {
		run.Why = &why
	}
	if state != RunRunning && state != RunAsking {
		run.EndedAt = ptr(stamp(m.opts.Now()))
	}
	return run
}

// putRun makes run the last of its command, and tells the room. Called with the lock held.
func (m *Manager) putRun(t *thread, run CommandRun) {
	t.runs.List = slices.DeleteFunc(t.runs.List, func(old kept) bool { return old.Key == run.Key })
	next := kept{CommandRun: run}
	if run.State == RunAsking {
		next.Asked = ptr(m.agreementTo(t.state, run.Key, run.text()))
	}
	t.runs.List = append(t.runs.List, next)
	// The oldest of those that are over go, once there are more than a project has.
	for over := len(t.runs.List) - (namedRuns + 1); over > 0; over-- {
		i := slices.IndexFunc(t.runs.List[:len(t.runs.List)-1], func(old kept) bool {
			return old.State != RunRunning && old.State != RunAsking && old.Key != KeySetup
		})
		if i < 0 {
			break
		}
		t.runs.List = slices.Delete(t.runs.List, i, i+1)
	}
	for len(t.runs.List) > maxRuns {
		// All of them run or ask: the oldest that asks gives its place.
		i := slices.IndexFunc(t.runs.List, func(old kept) bool { return old.State == RunAsking })
		t.runs.List = slices.Delete(t.runs.List, max(i, 0), max(i, 0)+1)
	}
	m.offerRuns(t)
}

// RunOnce is the owner's order to start a command in the thread's folder (decision 0086: once for its id). One they did
// not agree to asks them; one that runs already is left as it is.
func (m *Manager) RunOnce(id, thread string, order RunOrder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[thread]
	if !ok || m.closing || t.state.Rest == restGone {
		m.opts.Log("thread %s: no such thread to run a command in", thread)
		return
	}
	if t.handled(id) {
		m.opts.Log("thread %s: command already taken", thread)
		return
	}
	t.take(id)
	// Its owner uses it: an archive this machine still believes in is over.
	t.state.Rest, t.state.At = "", m.opts.Now().UnixMilli()
	t.follow(order.Project)
	m.save(t)
	if order.Texts.here() == "" || (order.Key == KeySetup && !t.state.Worktree) {
		m.opts.Log("thread %s: nothing to run here", thread)
		return
	}
	if t.lives[order.Key] != nil || (order.Key == KeySetup && t.setting != nil) {
		m.opts.Log("thread %s: this command runs already", thread)
		return
	}
	if len(t.lives) >= maxRuns-1 {
		m.opts.Log("thread %s: too many commands run", thread)
		return
	}
	m.tryRun(t, order)
}

// tryRun starts order in the thread, or says what is in its way. Called with the lock held.
func (m *Manager) tryRun(t *thread, order RunOrder) {
	switch {
	case t.setting != nil || t.lives[KeySetup] != nil:
		m.putRun(t, m.newRun(t, order, RunFailed, whySetupFirst))
	case order.Project != t.state.Project || !m.standing(t):
		m.putRun(t, m.newRun(t, order, RunFailed, whyNoFolder))
	case !m.agreed(m.agreementTo(t.state, order.Key, order.Texts.here())):
		m.putRun(t, m.newRun(t, order, RunAsking, ""))
	default:
		m.launchRun(t, m.newRun(t, order, RunRunning, ""))
	}
}

// standing says whether the thread's folder is there, and still linked to its project here.
func (m *Manager) standing(t *thread) bool {
	if t.state.Dir == "" || t.cleaning || !isDir(t.state.Dir) || m.projectOf(t.state) == "" {
		return false
	}
	if t.state.Worktree {
		// Never through a link put in its place: the yes was to the worktree, not to where that leads. A junction of
		// Windows has another type too.
		info, err := os.Lstat(t.state.Dir)
		return err == nil && info.Mode().Type() == fs.ModeDir
	}
	folder, ok := m.linked(t.state.Path)
	return ok && folder == t.state.Dir
}

// AnswerRunOnce is what the owner says of a run (decision 0086: once for its id).
func (m *Manager) AnswerRunOnce(id, thread string, answer RunAnswer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.threads[thread]
	if !ok || m.closing || t.handled(id) {
		return
	}
	t.take(id)
	m.save(t)
	run := t.runAt(answer.Run)
	if run == nil {
		m.opts.Log("thread %s: an answer to a run that is no more", thread)
		return
	}
	switch {
	case answer.Do == "agree" && run.State == RunAsking:
		m.agreeTo(t, run, answer.Text)
	case answer.Do != "agree" && run.State == RunAsking:
		if run.Key == KeySetup && t.setting != nil {
			t.setting.skip = true
			t.setting.poke()
			return
		}
		m.dropRun(t, answer.Run)
	case answer.Do == "skip" && run.State == RunRunning && run.Key == KeySetup && t.setting != nil:
		m.endRun(t, KeySetup, RunSkipped, "")
	case answer.Do == "stop" && run.State == RunRunning && run.Key == KeySetup && t.setting != nil:
		// The agent waits for it: nothing goes on without it unless its owner skips it.
		m.stop(t)
	case answer.Do == "stop" && run.State == RunRunning:
		m.endRun(t, run.Key, RunStopped, "")
	}
}

// agreeTo writes the owner's yes down, when it is to all this machine asked about, then starts it. Called with the lock
// held.
func (m *Manager) agreeTo(t *thread, run *kept, text string) {
	if text == "" || run.text() != text {
		m.opts.Log("thread %s: a yes to another text than the one asked about", t.id)
		return
	}
	yes := m.agreementTo(t.state, run.Key, text)
	if run.Asked == nil || *run.Asked != yes || yes.Project == "" {
		// The folder was linked to another project since. Nothing is written, nothing runs, and the question goes.
		m.opts.Log("thread %s: a yes to what is no longer there", t.id)
		m.dropRun(t, run.ID)
		if t.setting != nil {
			t.setting.poke()
		}
		return
	}
	if err := m.agree(yes); err != nil {
		m.opts.Log("thread %s: the agreement could not be kept: %v", t.id, pathless.Bare(err))
		return
	}
	// Other threads may wait for the same one.
	for _, id := range m.ids() {
		if s := m.threads[id].setting; s != nil {
			s.poke()
		}
	}
	if run.Key == KeySetup && t.setting != nil {
		return
	}
	order := RunOrder{Key: run.Key, Project: yes.Project, Texts: CommandTexts{Windows: text, Unix: text}}
	if run.Name != nil {
		order.Name = *run.Name
	}
	m.tryRun(t, order)
}

// dropRun forgets a run. Called with the lock held.
func (m *Manager) dropRun(t *thread, id string) {
	t.runs.List = deleteRun(t.runs.List, id)
	m.offerRuns(t)
}

// launchRun starts run in the thread's folder, once more only if that stands and it was agreed to: this is the one place a
// project's command starts. Called with the lock held.
func (m *Manager) launchRun(t *thread, run CommandRun) *live {
	now := m.opts.Now()
	l := &live{run: run.ID, limit: m.runTime, began: now, done: make(chan struct{})}
	if run.Key == KeySetup {
		l.limit = m.setupTime
	}
	no := ""
	switch {
	case !m.agreed(m.agreementTo(t.state, run.Key, run.text())):
		no = whyNotAgreed
	case !m.standing(t):
		no = whyNoFolder
	}
	if no != "" {
		run.State, run.Why, run.EndedAt = RunFailed, &no, ptr(stamp(now))
		m.putRun(t, run)
		close(l.done)
		return l
	}
	run.StartedAt = ptr(stamp(now))
	if t.lives == nil {
		t.lives = map[string]*live{}
	}
	t.lives[run.Key] = l
	m.putRun(t, run)
	m.opts.Log("thread %s: a command started", t.id)
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		m.play(t, l, run)
	}()
	return l
}

// play runs a command to its end, off the lock.
func (m *Manager) play(t *thread, l *live, run CommandRun) {
	m.mu.Lock()
	dir, over := t.state.Dir, l.as != ""
	m.mu.Unlock()
	if over {
		m.finishRun(t, l, l.ended)
		return
	}
	process, err := cmdline.Start(run.text(), dir, cmdline.Env(os.Environ()), func(all []cmdline.Member) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if l.process == nil && l.as != "" {
			// Ended while its process was made: its text never runs.
			return errEnded
		}
		if kept := t.runAt(l.run); kept != nil {
			kept.Processes = all
			return m.saveRuns(t)
		}
		return nil
	})
	if errors.Is(err, errEnded) {
		m.finishRun(t, l, l.ended)
		return
	}
	if err != nil {
		m.opts.Log("thread %s: a command could not start: %v", t.id, pathless.Bare(err))
		m.finishRun(t, l, func(run *kept) { run.State, run.Why = RunFailed, ptr(whyNotStarted) })
		return
	}
	m.mu.Lock()
	l.process = process
	if l.as != "" {
		process.Stop()
	}
	m.mu.Unlock()
	pulse := time.NewTicker(m.runPulse)
	defer pulse.Stop()
	wrote, told := 0, m.opts.Now()
	for ended := false; !ended; {
		select {
		case <-process.Done():
			ended = true
		case <-pulse.C:
			now := m.opts.Now()
			if now.Sub(l.began) >= l.limit {
				m.mu.Lock()
				if run.Key == KeySetup {
					m.endRun(t, run.Key, RunFailed, whyTimeout)
				} else {
					m.endRun(t, run.Key, RunStopped, whyHours)
				}
				m.mu.Unlock()
				continue
			}
			every := outputLater
			if now.Sub(l.began) < time.Minute {
				every = outputSoon
			}
			if n := process.Tail.Wrote(); n != wrote && now.Sub(told) >= every {
				wrote, told = n, now
				text, cut := shownOutput(t, process.Tail)
				m.mu.Lock()
				if kept := t.runAt(l.run); kept != nil {
					kept.Output, kept.Cut = text, cut
					m.offerRuns(t)
				}
				m.mu.Unlock()
			}
		}
	}
	text, cut := shownOutput(t, process.Tail)
	m.finishRun(t, l, func(run *kept) {
		run.Output, run.Cut, run.Code = text, cut, process.Code()
		switch {
		case l.as != "":
			l.ended(run)
		case run.Code != nil && *run.Code == 0:
			run.State = RunPassed
		default:
			run.State = RunFailed
		}
	})
}

// finishRun writes how a run ended.
func (m *Manager) finishRun(t *thread, l *live, how func(run *kept)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run := t.runAt(l.run); run != nil {
		how(run)
		run.EndedAt, run.Processes = ptr(stamp(m.opts.Now())), nil
		m.opts.Log("thread %s: a command %s", t.id, run.State)
		if run.Key == KeySetup && run.State == RunPassed && t.state.SetupOwed {
			// Run again by its owner after a stop: the next message has nothing left to wait for.
			t.state.SetupOwed = false
			m.save(t)
		}
		m.offerRuns(t)
	}
	for key, one := range t.lives {
		if one == l {
			delete(t.lives, key)
		}
	}
	close(l.done)
}

// endRun ends the thread's run of a command, as and why say how it is told. The first to end it says. Called with the
// lock held; the live's done says when it is over.
func (m *Manager) endRun(t *thread, key, as, why string) {
	l := t.lives[key]
	if l == nil || l.as != "" {
		return
	}
	l.as, l.why = as, why
	if l.process != nil {
		l.process.Stop()
	}
}

// endRuns ends all of a thread's runs. Called with the lock held.
func (m *Manager) endRuns(t *thread, why string) {
	for key := range t.lives {
		m.endRun(t, key, RunStopped, why)
	}
}

// awaitRuns ends a thread's runs and waits for them, before its folder goes. Called off the lock.
func (m *Manager) awaitRuns(t *thread, why string) {
	m.mu.Lock()
	m.endRuns(t, why)
	var all []*live
	for _, l := range t.lives {
		all = append(all, l)
	}
	m.mu.Unlock()
	for _, l := range all {
		<-l.done
	}
}

// shownOutput is a run's last lines, masked whole before they are cut.
func shownOutput(t *thread, tail *cmdline.Tail) (string, bool) {
	text, cut := tail.Read()
	return shownLines(t.masker.Text(text), maxRunLines, maxRunOutput, cut)
}

// shownLines is the end of text: at most that many lines and characters, whole lines but for one too long by itself.
func shownLines(text string, lines, limit int, cut bool) (string, bool) {
	all := strings.Split(text, "\n")
	if len(all) > lines {
		all, cut = all[len(all)-lines:], true
	}
	size := 0
	for i := len(all) - 1; i >= 0; i-- {
		size += Length(all[i]) + 1
		if size-1 <= limit {
			continue
		}
		if i == len(all)-1 {
			return cutMarked(all[i], limit), true
		}
		return strings.Join(all[i+1:], "\n"), true
	}
	return strings.Join(all, "\n"), cut
}

// ValidKey, ValidLine and ValidName check a command as the room sends it (packages/protocol commands.ts).
func ValidKey(key string) bool   { return key == KeySetup || ValidID(key) }
func ValidLine(text string) bool { return cmdline.Shown(text, cmdline.MaxText) }
func ValidName(name string) bool { return cmdline.Shown(name, cmdline.MaxName) }

func (r CommandRun) why() string {
	if r.Why == nil {
		return ""
	}
	return *r.Why
}
