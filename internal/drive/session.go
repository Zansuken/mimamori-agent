package drive

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/chat"
)

// A terminal's Claude Code session continued from Mimamori (decision 0099): found by its id in the machine's own
// transcripts, never by a path from the server, and copied into the thread's session.

// Why a session can't be continued, as the room is told (packages/protocol SessionFindFailure).
const (
	sessionNotLinked  = "not-linked"
	sessionGone       = "session-gone"
	sessionFolderGone = "folder-gone"
)

// synthetic is the model Claude Code writes on a reply it made itself: no agent said it.
const synthetic = "<synthetic>"

// interrupted is the line Claude Code writes when its turn was stopped: no message of the member's.
const interrupted = "[Request interrupted"

// Found answers a Find: the home-relative folder linked to a project that covers the session's, or why not.
type Found struct {
	Command string
	Path    string
	Failure string
}

// Find looks for the session, in the background: Found then holds the answer.
func (m *Manager) Find(command, session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	m.finding++
	m.turns.Add(1)
	go func() {
		defer m.turns.Done()
		found := Found{Command: command}
		if _, _, linked, failure := m.locate(session); failure != "" {
			found.Failure = failure
		} else {
			found.Path = linked
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.finding--
		m.found = append(m.found, found)
		m.signal()
	}()
}

// Found is every answer not yet taken.
func (m *Manager) Found() []Found {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := m.found
	m.found = nil
	return found
}

// StartSession begins the thread that continues the terminal's session, in the folder that session was in, inside the
// one linked at path. It makes no worktree.
func (m *Manager) StartSession(id, path, session, prompt, model, mode string, images ...Image) {
	m.At("").StartSession(id, path, session, prompt, model, mode, images...)
}

func (t Turns) StartSession(id, path, session, prompt, model, mode string, images ...Image) {
	t.m.start(id, state{Path: path, Resume: session, Rules: t.rules}, message{text: prompt, model: model, mode: mode, level: t.level, images: images, files: t.files})
}

// said is one message of a transcript, and where it sits in it.
type said struct {
	at, text, model, message string
	line                     int
}

// terminalSession is what the machine reads of a transcript: the folder the session was started in, the last one it
// worked in, the member's last message and the agent's last text reply.
type terminalSession struct {
	start, last   string
	prompt, reply said
}

// transcript is where Claude Code keeps the session's, the newest if it has several; empty if it has none. Only an id
// names a file.
func (m *Manager) transcript(session string) string {
	if !ValidID(session) {
		return ""
	}
	projects := filepath.Join(m.opts.ClaudeConfig(), "projects")
	folders, _ := os.ReadDir(projects)
	var newest string
	var changed int64
	for _, folder := range folders {
		path := filepath.Join(projects, folder.Name(), session+".jsonl")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && (newest == "" || info.ModTime().UnixNano() > changed) {
			newest, changed = path, info.ModTime().UnixNano()
		}
	}
	return newest
}

// encodeFolder is how Claude Code names the folder of a project's transcripts.
func encodeFolder(dir string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, dir)
}

func readSession(file string) (terminalSession, error) {
	var s terminalSession
	var first string
	name := filepath.Base(filepath.Dir(file))
	line := 0
	err := chat.EachLine(file, func(raw []byte) {
		line++
		var l struct {
			CWD         string `json:"cwd"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				ID    string `json:"id"`
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &l) != nil || l.IsSidechain {
			return
		}
		if l.CWD != "" {
			if first == "" {
				first = l.CWD
			}
			if s.start == "" && encodeFolder(l.CWD) == name {
				s.start = l.CWD
			}
			s.last = l.CWD
		}
		for _, m := range chat.ParseUpTo(raw, MaxText) {
			switch {
			case m.Role == chat.RolePrompt && !strings.HasPrefix(m.Text, interrupted):
				s.prompt = said{at: m.At, text: m.Text, line: line}
			case m.Role == chat.RoleReply && l.Message.Model != synthetic:
				// Claude Code writes a line per block of a message.
				if l.Message.ID != "" && l.Message.ID == s.reply.message {
					s.reply.text = cut(s.reply.text+"\n\n"+m.Text, MaxText)
					continue
				}
				s.reply = said{at: m.At, text: m.Text, model: l.Message.Model, message: l.Message.ID, line: line}
			}
		}
	})
	if s.start == "" {
		s.start = first
	}
	return s, err
}

// locate finds the session, the folder its copy runs in and the linked folder that covers it, or says why not.
func (m *Manager) locate(session string) (s terminalSession, dir, linked, failure string) {
	file := m.transcript(session)
	if file == "" {
		return s, "", "", sessionGone
	}
	s, err := readSession(file)
	if err != nil {
		return s, "", "", sessionGone
	}
	if !isDir(s.start) {
		return s, "", "", sessionFolderGone
	}
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	dir = s.start
	// A later `cd` is not followed; work moved into another worktree of the repository is.
	if s.last != s.start && isDir(s.last) {
		from, to := repositoryOf(ctx, s.start), repositoryOf(ctx, s.last)
		if from.common != "" && samePath(from.common, to.common) && !samePath(from.top, to.top) {
			dir = to.top
		}
	}
	linked, ok := m.linkedOver(ctx, dir)
	if !ok {
		return s, "", "", sessionNotLinked
	}
	return s, dir, linked, ""
}

// linkedOver is the linked folder that covers dir: dir is it, inside it, or the same in another worktree of its
// repository. The deepest one, when several do.
func (m *Manager) linkedOver(ctx context.Context, dir string) (string, bool) {
	var best, deepest string
	for _, link := range m.opts.Links() {
		folder, ok := m.linked(link)
		if !ok || !covers(ctx, folder, dir) {
			continue
		}
		if real := resolve(folder); len(real) > len(deepest) {
			best, deepest = link, real
		}
	}
	return best, best != ""
}

func covers(ctx context.Context, folder, dir string) bool {
	folder, dir = resolve(folder), resolve(dir)
	if under(folder, dir) {
		return true
	}
	linked, at := repositoryOf(ctx, folder), repositoryOf(ctx, dir)
	if linked.common == "" || !samePath(linked.common, at.common) || samePath(linked.top, at.top) {
		return false
	}
	// The same place in the other worktree: a folder linked inside a repository covers no more there.
	in, err := filepath.Rel(linked.top, folder)
	if err != nil {
		return false
	}
	return under(filepath.Join(at.top, in), dir)
}

// repository is where Git says a folder is: its worktree's top, and the repository all its worktrees share.
type repository struct{ top, common string }

func repositoryOf(ctx context.Context, dir string) repository {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	detach(cmd)
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 2 {
		return repository{}
	}
	return repository{top: resolve(strings.TrimSpace(lines[0])), common: resolve(strings.TrimSpace(lines[1]))}
}

// gitRoots are the top of the worktree a folder is in and that of its repository's main one, if any.
func gitRoots(ctx context.Context, dir string) []string {
	at := repositoryOf(ctx, dir)
	if at.top == "" {
		return nil
	}
	roots := []string{at.top}
	if filepath.Base(at.common) == ".git" {
		roots = append(roots, filepath.Dir(at.common))
	}
	return roots
}

// resolve is the folder with its symlinks followed, or as given when it can't be.
func resolve(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func under(folder, dir string) bool {
	rel, err := filepath.Rel(folder, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func samePath(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

// learn gives the thread's masker what the terminal session read and was told, as a thread driven from the start would
// have it: the agent of a copy remembers it all, and may quote it (decision 0099). Its subagents' transcripts too, whose
// lines a turn also streams. The lines are read as a turn's are and dropped: nothing is kept but the values to mask.
func (m *Manager) learn(t *thread, session string) {
	file := m.transcript(session)
	if file == "" {
		return
	}
	subagents, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(file, ".jsonl"), "subagents", "*.jsonl"))
	for _, path := range append([]string{file}, subagents...) {
		s := newStream("", m.opts.Now, &t.masker)
		// A file that can't be read is one the copy won't have either.
		_ = chat.EachLine(path, func(raw []byte) {
			s.read(raw)
			// A turn's stream has no prompt: the member's are learned as theirs are when sent from Mimamori.
			var l streamLine
			if json.Unmarshal(raw, &l) == nil && l.Type == "user" {
				t.masker.Text(resultText(l.Message.Content))
			}
		})
	}
}

// takeUp makes a continued thread ready for its first turn: the folder it runs in, and the session's last message and
// reply as its first entries, the only ones that leave the machine (decision 0099). It says why it can't.
func (m *Manager) takeUp(t *thread, st state, msg message) error {
	folder, linked := m.linked(st.Path)
	if !linked {
		return shownError(notLinked)
	}
	s, dir, _, failure := m.locate(st.Resume)
	switch failure {
	case sessionGone:
		return shownError(noSession)
	case sessionFolderGone:
		return shownError(noSessionFolder)
	case sessionNotLinked:
		return shownError(notLinked)
	}
	ctx, cancel := context.WithTimeout(m.ctx, gitTime)
	defer cancel()
	if !covers(ctx, folder, dir) {
		return shownError(notLinked)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	last := []said{s.prompt, s.reply}
	if s.reply.line < s.prompt.line {
		slices.Reverse(last)
	}
	for _, one := range last {
		text := cut(t.masker.Text(one.text), MaxText)
		switch {
		case text == "":
		case one.model != "":
			m.emit(t, Entry{Kind: KindText, At: one.at, Text: text, Model: one.model})
		case one == s.prompt:
			m.emit(t, Entry{Kind: KindPrompt, At: one.at, Text: text, Model: msg.model, Mode: msg.mode})
		}
	}
	m.emit(t, Entry{Kind: KindContinued, At: stamp(m.opts.Now())})
	t.state.Dir = dir
	// Its changes are not counted yet: a comparison asked for meanwhile runs after.
	t.beginning = true
	m.save(t)
	return nil
}
