package drive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// stopGrace is how long a stopped turn gets to end on an interrupt before it is killed (Unix).
const stopGrace = 2 * time.Second

// waitTurns bounds how long StopAll and Close wait for the turns to end.
const waitTurns = 10 * time.Second

// Options are the manager's inputs. Links, Claude, Git, Now and Log are seams for the tests; zero values mean the
// real ones, except Links.
type Options struct {
	Home string
	// Links are the home-relative folders linked to a project on this machine (serve.LoadLinks): a thread starts in
	// one of them only.
	Links func() []string
	// Claude finds the `claude` executable. Default: on the PATH, else where its installers put it.
	Claude func() (string, error)
	// Image downloads an image of a thread's prompt (decision 0073), until ctx ends. Nil: no image can be had.
	Image func(ctx context.Context, thread, image string) ([]byte, error)
	// Git runs git with args; its error is git's first line on stderr.
	Git func(args ...string) error
	Now func() time.Time
	// Log says what happened, with thread ids and codes only. Nil: nothing.
	Log func(format string, args ...any)
}

// state is a thread's file, ~/.mimamori/threads/<id>.json.
type state struct {
	// Path is the home-relative folder the thread was started in, as the room sent it.
	Path     string `json:"path,omitempty"`
	Worktree bool   `json:"worktree"`
	// Dir is the folder its turns run in, once ready: the linked folder or its worktree.
	Dir string `json:"dir,omitempty"`
	// Next is the number of its next entry.
	Next int `json:"next"`
	// Running says a turn was running: found so at start, it ended with the daemon.
	Running bool `json:"running"`
	// Started says Claude Code's session exists: the next turn resumes it.
	Started bool `json:"started"`
	// Lost is a thread this machine did not know when a message came for it.
	Lost bool `json:"lost,omitempty"`
}

type message struct {
	text, model, mode string
	images            []Image
}

type thread struct {
	id      string
	state   state
	journal []Numbered
	queue   []message
	// busy is a turn running, or being set up.
	busy     bool
	stopping bool
	cmd      *exec.Cmd
	done     chan struct{}
	// mode is the running turn's permission mode, as the member last set it. live is the one Claude Code is known to be
	// in, and refused a turn stopped because it would not take a stricter one.
	mode, live string
	refused    bool
	// stdin is the running turn's, and asks the requests it waits on, the first one shown (approvals.go).
	stdin *feeder
	asks  []ask
	// cancel ends the download of the turn's images, while one runs.
	cancel context.CancelFunc
	// masker remembers what was masked in the thread, so a value masked once never leaves later (kept in memory only).
	masker mask.Masker
}

// Manager runs the machine's driven threads. It lives as long as the daemon, across connections: its entries wait in
// the journal until the room acks them.
type Manager struct {
	opts    Options
	mu      sync.Mutex
	threads map[string]*thread
	changed chan struct{}
	turns   sync.WaitGroup
	closing bool
}

// Open loads the machine's threads, and ends `failed` each turn the daemon was running when it stopped.
func Open(opts Options) (*Manager, error) {
	if opts.Links == nil {
		opts.Links = func() []string { return nil }
	}
	if opts.Claude == nil {
		home := opts.Home
		opts.Claude = func() (string, error) { return findClaude(home) }
	}
	if opts.Image == nil {
		opts.Image = func(context.Context, string, string) ([]byte, error) { return nil, errors.New("no download") }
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
	m := &Manager{opts: opts, threads: map[string]*thread{}, changed: make(chan struct{}, 1)}
	dir := m.dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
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
		t.journal = m.readJournal(t)
		m.threads[id] = t
		if t.state.Running {
			t.state.Running = false
			m.emit(t, turnEntry(m.opts.Now(), StatusFailed, serveStopped))
			opts.Log("thread %s: turn ended with the daemon", id)
		}
	}
	return m, nil
}

// Changed is signalled when an entry is added: Pending then holds it.
func (m *Manager) Changed() <-chan struct{} { return m.changed }

// Pending is every entry not yet acked, each thread's in order.
func (m *Manager) Pending() []Numbered {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.threads))
	for id := range m.threads {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var all []Numbered
	for _, id := range ids {
		all = append(all, m.threads[id].journal...)
	}
	return all
}

// Idle tells whether no turn runs and no message waits for one, in any thread.
func (m *Manager) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.threads {
		if t.busy {
			return false
		}
	}
	return true
}

// Start begins a thread in the folder linked at path (home-relative), or in a new worktree made from it, with its
// first prompt. A thread already on this machine is left as it is.
func (m *Manager) Start(id, path string, worktree bool, prompt, model, mode string, images ...Image) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	if _, ok := m.threads[id]; ok {
		m.opts.Log("thread %s: already started", id)
		return
	}
	t := &thread{id: id, state: state{Path: path, Worktree: worktree}}
	m.threads[id] = t
	m.begin(t, message{prompt, model, mode, images})
}

// Send is the member's next message: it waits for the running turn if any, else starts a turn.
func (m *Manager) Send(id, text, model, mode string, images ...Image) {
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
	if t.busy {
		t.queue = append(t.queue, message{text, model, mode, images})
		return
	}
	m.begin(t, message{text, model, mode, images})
}

// Stop ends the thread's running turn, `stopped`, and drops the messages waiting after it.
// With nothing running, a start or a message may have been lost on the way while the room counts the thread working:
// the thread is told its turn stopped, so the member can always end it.
func (m *Manager) Stop(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	t, ok := m.threads[id]
	if ok && t.busy {
		m.stop(t)
		return
	}
	if !ok {
		t = &thread{id: id, state: state{Lost: true}}
		m.threads[id] = t
	}
	m.emit(t, turnEntry(m.opts.Now(), StatusStopped, ""))
}

func (m *Manager) stop(t *thread) {
	if t == nil || !t.busy {
		return
	}
	t.stopping = true
	t.queue = nil
	if t.cancel != nil {
		t.cancel()
	}
	if t.cmd != nil {
		go killTree(t.cmd, t.done)
	}
}

// StopAll stops every running turn and waits for them to end: driving was turned off on this machine.
func (m *Manager) StopAll() {
	m.mu.Lock()
	for _, t := range m.threads {
		m.stop(t)
	}
	m.mu.Unlock()
	m.wait()
}

// Close kills the running turns without ending them: the daemon is stopping, and the next one marks them failed.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	for _, t := range m.threads {
		t.queue = nil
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
		m.opts.Log("thread %s: could not trim the journal: %v", t.id, err)
	}
}

// begin starts the turns of t with msg first. Called with the lock held.
func (m *Manager) begin(t *thread, msg message) {
	t.busy = true
	t.mode = msg.mode
	t.stopping = false
	t.state.Running = true
	m.save(t)
	m.turns.Add(1)
	go m.run(t, msg)
}

// run plays turns until the thread's queue is empty.
func (m *Manager) run(t *thread, msg message) {
	defer m.turns.Done()
	for {
		status, failure := m.turn(t, msg)
		m.mu.Lock()
		t.cmd, t.done, t.stdin, t.asks = nil, nil, nil, nil
		if t.refused {
			t.refused = false
			status, failure = StatusFailed, modeRefused
		}
		if m.closing {
			// Left running: the next daemon ends it failed.
			m.mu.Unlock()
			return
		}
		if t.stopping {
			status, failure = StatusStopped, ""
		}
		m.emit(t, turnEntry(m.opts.Now(), status, failure))
		m.opts.Log("thread %s: turn %s", t.id, status)
		if len(t.queue) == 0 || t.stopping {
			t.busy, t.stopping, t.queue = false, false, nil
			t.state.Running = false
			m.save(t)
			m.mu.Unlock()
			return
		}
		msg, t.queue = t.queue[0], t.queue[1:]
		t.mode = msg.mode
		m.mu.Unlock()
	}
}

// turn runs one turn: its prompt entry, its folder made ready if need be, then one claude process. It says how the
// turn ended, and why if it failed.
func (m *Manager) turn(t *thread, msg message) (string, string) {
	m.mu.Lock()
	// The member may have changed it since the message was taken.
	msg.mode = t.mode
	m.emit(t, Entry{Kind: KindPrompt, At: stamp(m.opts.Now()), Text: cut(t.masker.Text(msg.text), MaxText), Model: msg.model, Mode: msg.mode, Images: msg.images})
	st := t.state
	m.mu.Unlock()
	if st.Lost {
		return StatusFailed, notHere
	}
	dir := st.Dir
	if dir == "" {
		var failure string
		if dir, failure = m.prepare(t.id, st.Path, st.Worktree); failure != "" {
			return StatusFailed, failure
		}
		m.mu.Lock()
		t.state.Dir = dir
		m.save(t)
		m.mu.Unlock()
	}
	claude, err := m.opts.Claude()
	if err != nil {
		return StatusFailed, notInstalled
	}
	args := []string{"--print", "--output-format", "stream-json", "--verbose"}
	if msg.model != "default" {
		args = append(args, "--model", msg.model)
	}
	args = append(args, "--permission-mode", claudeMode(msg.mode), "--input-format", "stream-json", "--permission-prompt-tool", "stdio")
	if os.Geteuid() != 0 {
		// Allows a later change to "Accept everything" during the turn, and turns nothing on by itself. Claude Code refuses
		// to start with it as root.
		args = append(args, "--allow-dangerously-skip-permissions")
	}
	args = append(args, m.lastingArgs(st.Path)...)
	if st.Started {
		args = append(args, "--resume", t.id)
	} else {
		args = append(args, "--session-id", t.id)
	}
	prompt, err := m.userLine(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, err)
		return StatusFailed, noImage
	}
	cmd := exec.Command(claude, args...)
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return StatusFailed, "could not start Claude Code: " + err.Error()
	}
	out, in := io.Pipe()
	cmd.Stdout = in
	cmd.WaitDelay = 5 * time.Second
	detach(cmd)

	m.mu.Lock()
	if t.stopping || m.closing {
		m.mu.Unlock()
		return StatusStopped, ""
	}
	if err := cmd.Start(); err != nil {
		m.mu.Unlock()
		return StatusFailed, "could not start Claude Code: " + err.Error()
	}
	afterStart(cmd)
	done := make(chan struct{})
	t.cmd, t.done, t.stdin, t.live = cmd, done, feed(stdin), msg.mode
	t.stdin.send(prompt)
	if t.mode != msg.mode {
		// Changed while the turn was being set up.
		t.stdin.send(modeLine(t.mode))
	}
	listen := &listener{stdin: t.stdin, linger: lingerAfterTasks}
	m.mu.Unlock()
	defer listen.end()

	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		release(cmd)
		close(done)
		_ = in.Close()
		exited <- err
	}()
	s := newStream(dir, m.opts.Now, &t.masker)
	reader := bufio.NewReader(out)
	seen := false
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			listen.line(line)
			var entries []Entry
			if !m.control(t, line) {
				entries = s.read(line)
			}
			m.mu.Lock()
			if !seen {
				seen = true
				t.state.Started = true
				m.save(t)
			}
			for _, entry := range entries {
				m.emit(t, entry)
			}
			m.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	waitErr := <-exited
	switch {
	case s.result != nil && s.result.ok && waitErr == nil:
		return StatusDone, ""
	case s.result != nil && !s.result.ok && s.result.error != "":
		return StatusFailed, s.result.error
	case waitErr != nil:
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			return StatusFailed, fmt.Sprintf("claude exited with status %d", exit.ExitCode())
		}
		return StatusFailed, waitErr.Error()
	}
	return StatusFailed, noResultError
}

// userLine makes the line Claude Code reads its prompt from (--input-format stream-json): a user message with its
// images, downloaded now, then the text if any. Stop and Close end the download.
func (m *Manager) userLine(t *thread, msg message) ([]byte, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mu.Lock()
	if t.stopping || m.closing {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	t.cancel = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		t.cancel = nil
		m.mu.Unlock()
	}()
	type source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      []byte `json:"data"`
	}
	type block struct {
		Type   string  `json:"type"`
		Text   string  `json:"text,omitempty"`
		Source *source `json:"source,omitempty"`
	}
	type content struct {
		Role    string  `json:"role"`
		Content []block `json:"content"`
	}
	blocks := make([]block, 0, len(msg.images)+1)
	for _, image := range msg.images {
		raw, err := m.opts.Image(ctx, t.id, image.ID)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block{Type: "image", Source: &source{"base64", image.Type, raw}})
	}
	if msg.text != "" {
		blocks = append(blocks, block{Type: "text", Text: msg.text})
	}
	line, err := json.Marshal(struct {
		Type    string  `json:"type"`
		Message content `json:"message"`
	}{"user", content{"user", blocks}})
	return append(line, '\n'), err
}

// prepare finds the thread's folder: the one linked at path, or a new worktree made from it.
func (m *Manager) prepare(id, path string, worktree bool) (string, string) {
	linked := false
	for _, link := range m.opts.Links() {
		if link == path {
			linked = true
			break
		}
	}
	if !linked || path == "" {
		return "", notLinked
	}
	folder := m.opts.Home
	if path != "~" {
		folder = filepath.Join(m.opts.Home, filepath.FromSlash(strings.TrimPrefix(path, "~/")))
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "", notLinked
	}
	if !worktree {
		return folder, ""
	}
	short := id[:8]
	tree := filepath.Join(credentials.Dir(m.opts.Home), "worktrees", short)
	if info, err := os.Stat(tree); err == nil && info.IsDir() {
		return tree, ""
	}
	if err := os.MkdirAll(filepath.Dir(tree), 0o700); err != nil {
		return "", "could not make the worktree: " + err.Error()
	}
	if err := m.opts.Git("-C", folder, "worktree", "add", "-b", "mimamori/"+short, tree); err != nil {
		return "", err.Error()
	}
	return tree, ""
}

// emit numbers the entry, journals it, then offers it. Called with the lock held.
func (m *Manager) emit(t *thread, entry Entry) {
	switch entry.Kind {
	case KindTurn:
		if entry.Error != nil {
			line := cut(t.masker.Text(firstLine(*entry.Error)), MaxTurnError)
			if line == "" {
				line = noResultError
			}
			entry.Error = &line
		}
	case KindPrompt:
		if entry.Text == "" && len(entry.Images) == 0 {
			return
		}
	}
	if t.state.Next > MaxEntries {
		return
	}
	n := Numbered{Thread: t.id, Seq: t.state.Next, Entry: entry}
	t.state.Next++
	if err := m.appendJournal(t, n); err != nil {
		m.opts.Log("thread %s: could not journal entry %d: %v", t.id, n.Seq, err)
	}
	m.save(t)
	t.journal = append(t.journal, n)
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
	raw, _ := json.Marshal(t.state)
	if err := writeAtomic(m.dir(), m.statePath(t.id), raw); err != nil {
		m.opts.Log("thread %s: could not save its state: %v", t.id, err)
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

// findClaude is the member's own `claude`: on the PATH, else where its installers put it (a service's PATH is short).
func findClaude(home string) (string, error) {
	if path, err := exec.LookPath("claude"); err == nil {
		return path, nil
	}
	candidates := []string{
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".claude", "local", "claude"),
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin/claude", "/usr/local/bin/claude")
	} else {
		candidates = append(candidates, filepath.Join(home, "AppData", "Roaming", "npm", "claude"))
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New("claude not found")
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
