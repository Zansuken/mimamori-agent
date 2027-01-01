package drive

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// claude drives Claude Code (decision 0072): one `claude --print` process per turn, on the thread's id as its session.
type claude struct{ m *Manager }

func (d claude) noResult() string { return noResultError }

func (d claude) interrupt(t *thread) { go killTree(t.cmd, t.done) }

func (d claude) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	path, err := m.opts.Claude()
	if err != nil {
		return StatusFailed, notInstalled
	}
	m.mu.Lock()
	st := t.state
	m.mu.Unlock()
	args := []string{"--print", "--output-format", "stream-json", "--verbose", "--replay-user-messages"}
	if msg.model != "default" {
		args = append(args, "--model", msg.model)
	}
	// Only a level the machine reported for the model comes this far: Claude Code ignores any other without a word.
	if msg.level != "" {
		args = append(args, "--effort", msg.level)
	}
	args = append(args, "--permission-mode", claudeMode(msg.mode), "--input-format", "stream-json", "--permission-prompt-tool", "stdio")
	if os.Geteuid() != 0 && st.Rules.refusal(AgentClaude, "accept-all") == "" {
		// Allows a later change to "Accept everything" during the turn, and turns nothing on by itself. Claude Code refuses
		// to start with it as root.
		args = append(args, "--allow-dangerously-skip-permissions")
	}
	settings, err := m.claudeSettings(t.id, st.Path, m.closure(t, dir))
	if err != nil {
		m.opts.Log("thread %s: its settings were not written: %v", t.id, pathless.Bare(err))
		return StatusFailed, notClosed
	}
	args = append(args, settings...)
	if msg.tools != nil {
		// Beside the member's own servers, for this process only. Its tools ask nobody (decision 0113).
		args = append(args, "--mcp-config", msg.tools.file, "--allowedTools", strings.Join(msg.tools.mcpTools(), ","))
	}
	if m.claudeSnapshot(t) {
		// What a conversation began with may hold Claude Code's own notes, or earlier ones of the member's (0132, 0133).
		args = append(args, claudeSnapshotFlag, "off")
	}
	// Only its path: other programs of the machine can read a command line.
	if n := msg.notes; n != nil && n.file != "" {
		args = append(args, "--append-system-prompt-file", n.file)
	}
	session, from := claudeSession(t, st), m.claudeSource(t, st)
	copies := from != nil
	switch {
	case copies:
		// Noted before the copy holds a line: nothing from before may be shared or counted.
		if err := floor.Set(m.opts.Home, session, m.opts.Now()); err != nil {
			m.opts.Log("thread %s: could not note the copy: %v", t.id, pathless.Bare(err))
			return StatusFailed, noCopy
		}
		args = append(args, "--resume", from.Session, "--fork-session", "--session-id", session)
		if from.At != "" {
			args = append(args, "--resume-session-at", from.At)
		}
	case st.Started || m.transcript(session) != "":
		args = append(args, "--resume", session)
	default:
		args = append(args, "--session-id", session)
	}
	prompt, err := m.userLine(t, msg, "")
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	cmd := exec.Command(path, args...)
	env := []string{DrivenEnv + "=" + t.id}
	if session != t.id {
		// The thread went back: its hooks name another session than the thread's.
		env = append(env, ThreadEnv+"="+t.id, SessionEnv+"="+session)
	}
	cmd.Dir, cmd.Env = dir, claudeEnv(msg.level, env...)
	var listen *listener
	// gives are the messages sent into the turn, written in order once their images are here.
	var gives lane
	port := func(s *steering) {
		stdin := t.stdin
		gives.run(func() {
			line, err := m.userLine(t, s.msg, s.msg.command)
			m.mu.Lock()
			defer m.mu.Unlock()
			if !m.dispatch(t, s, err, func() bool { return stdin.try(line) }) {
				listen.shutIfDone()
			}
		})
	}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "Claude Code", func() {
		t.live = msg.mode
		m.prompted(t)
		t.stdin.send(prompt)
		if t.mode != msg.mode {
			// Changed while the turn was being set up.
			t.stdin.send(modeLine(t.mode))
		}
		listen = &listener{stdin: t.stdin, linger: m.linger, mu: &m.mu, held: t.awaits}
		m.listens(t, port)
	})
	if status != "" {
		return status, failure
	}
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		t.left.hadTasks(listen.tasks)
		listen.end()
	}()

	s := newStream(dir, m.opts.Now, &t.masker)
	s.offer = msg.tools.offerNamed("mcp__", "__")
	seen, results := false, 0
	for {
		line, err := out.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var entries []Entry
			if !m.control(t, line) {
				entries = s.read(line)
			}
			m.mu.Lock()
			listen.line(line)
			if sent := t.sent(takenID(line)); sent != nil {
				// Before its first word: another message that does not go in must not close stdin on it.
				listen.again()
				if t.over {
					m.began(t, sent)
				} else {
					m.taken(t, sent)
				}
			}
			// A copy exists once a line names it: what Claude Code says of one it could not make names another.
			if !seen && (!copies || sessionNamed(line) == session) {
				seen = true
				t.state.Started, t.state.Fork, t.rewinding = true, nil, false
				m.save(t)
			}
			for _, entry := range entries {
				m.emit(t, entry)
			}
			if s.results > results {
				// The agent's own result: the text that stands is its report, or a later answer (decision 0127).
				results = s.results
				t.closes()
				m.bank(t)
			}
			// A message given in the agent's last words runs as a turn of its own in this process: this one is over. Not one
			// its usage limit ended: the message meets the same limit, and what is said of it waits for the end (resume.go).
			if s.result != nil && t.awaits() && !t.stopping && !s.limited() {
				status, failure := StatusDone, ""
				if !s.result.ok {
					status, failure = StatusFailed, s.result.error
				}
				m.over(t, status, failure)
				s.result = nil
			}
			m.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	waitErr := <-exited
	m.mu.Lock()
	t.port = nil
	m.mu.Unlock()
	gives.wait()
	m.mu.Lock()
	// Ended well after its result without taking a message: it does not have it.
	over := t.over && s.result == nil && waitErr == nil
	if waitErr == nil && !t.stopping && (over || s.result != nil && s.result.ok) {
		for _, sent := range slices.Clone(t.sending) {
			m.refused(t, sent)
		}
	}
	if s.limited() {
		// What Claude Code wrote of it is dropped: it names the limit and its reset (decision 0115).
		m.mu.Unlock()
		m.hitLimit(t, s.limit.resets())
		return StatusFailed, noResultError
	}
	for _, entry := range s.release() {
		m.emit(t, entry)
	}
	m.mu.Unlock()
	switch {
	case over:
		return StatusDone, ""
	case s.result != nil && s.result.ok && waitErr == nil:
		return StatusDone, ""
	case copies && !seen:
		// Before its own words, which do not say it: "error_during_execution".
		return StatusFailed, noCopy
	case s.result != nil && !s.result.ok && s.result.error != "":
		return StatusFailed, s.result.error
	case waitErr != nil:
		return StatusFailed, exitFailure("claude", waitErr)
	}
	return StatusFailed, noResultError
}

// effortVar is the variable by which a machine sets how hard Claude Code thinks: it wins over --effort.
const effortVar = "CLAUDE_CODE_EFFORT_LEVEL"

// claudeEnv is the environment of a run of Claude Code: the machine's own, without effortVar when the turn has a level,
// and with its own memory off.
func claudeEnv(level string, more ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.EqualFold(name, claudeMemoryVar) || level != "" && strings.EqualFold(name, effortVar)
	})
	return append(append(env, claudeMemoryVar+"=1"), more...)
}

// claudeMemoryVar turns off the notes Claude Code keeps for itself: it neither reads nor writes them (decision 0133). A
// version that doesn't know it ignores it.
const claudeMemoryVar = "CLAUDE_CODE_DISABLE_AUTO_MEMORY"

// withoutMemory says the same in the settings of one run, over what is there: the member's settings or the project's may
// set the variable too, and win over the environment, never over these. Only a file of mima's own is given them.
func withoutMemory(settings map[string]any) {
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	env[claudeMemoryVar] = "1"
	settings["env"], settings["autoMemoryEnabled"] = env, false
}

// takenID is the id of a message a line says Claude Code took: the message replayed (--replay-user-messages), or its
// command started.
func takenID(line []byte) string {
	var taken struct {
		Type    string `json:"type"`
		Replay  bool   `json:"isReplay"`
		UUID    string `json:"uuid"`
		Command string `json:"command_uuid"`
		State   string `json:"state"`
	}
	_ = json.Unmarshal(line, &taken)
	switch {
	case taken.Type == "user" && taken.Replay:
		return taken.UUID
	case taken.Type == "command_lifecycle" && taken.State == "started":
		return taken.Command
	}
	return ""
}

// sessionNamed is the session a line of the stream says it belongs to.
func sessionNamed(line []byte) string {
	var named struct {
		Session string `json:"session_id"`
	}
	_ = json.Unmarshal(line, &named)
	return named.Session
}

// userLine makes the line Claude Code reads its prompt from (--input-format stream-json): a user message with its
// images, downloaded now, then the text if any. A message sent into the turn has an id, which Claude Code names when it
// takes it.
func (m *Manager) userLine(t *thread, msg message, id string) ([]byte, error) {
	images, err := m.download(t, msg)
	if err != nil {
		return nil, err
	}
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
	text := m.told(t.id, msg).text
	blocks := make([]block, 0, len(images)+1)
	for i, raw := range images {
		blocks = append(blocks, block{Type: "image", Source: &source{"base64", msg.images[i].Type, raw}})
	}
	if text != "" {
		blocks = append(blocks, block{Type: "text", Text: text})
	}
	line, err := json.Marshal(struct {
		Type    string  `json:"type"`
		UUID    string  `json:"uuid,omitempty"`
		Message content `json:"message"`
	}{"user", id, content{"user", blocks}})
	return append(line, '\n'), err
}

// answer sends the member's answer to the approval. `always` approves the commands it covers too, for the turn and for
// every later one in the project's folder.
func (d claude) answer(t *thread, a ask, approve, always bool) string {
	m := d.m
	if !approve {
		words := deniedByMember
		if a.plan != "" {
			words = planDenied
		}
		t.stdin.send(controlAnswer(a.id, nil, words))
		return AnswerDenied
	}
	var keep []any
	switch {
	case a.plan != "":
		// The plan goes ahead, one approval at a time, unless the member already picked another mode.
		next := t.mode
		if next == "plan" {
			next = "ask"
		}
		if t.state.Rules.lowered(AgentClaude, next) == "plan" {
			t.stdin.send(controlAnswer(a.id, nil, planOnly))
			return AnswerDenied
		}
		t.mode = next
		for _, msg := range t.waiting() {
			if msg.mode == "plan" {
				msg.mode = t.mode
			}
		}
		t.live = t.mode
		keep = append(keep, map[string]string{"type": "setMode", "mode": claudeMode(t.mode), "destination": "session"})
	case always && a.rule != "":
		if err := m.allow(t.state.Path, a.tool, a.rule); err != nil {
			m.opts.Log("thread %s: could not keep a lasting approval: %v", t.id, pathless.Bare(err))
		}
		keep = append(keep, map[string]any{"type": "addRules", "behavior": "allow", "destination": "session",
			"rules": []map[string]string{{"toolName": a.tool, "ruleContent": a.rule}}})
	}
	t.stdin.send(controlAnswer(a.id, a.input, "", keep...))
	return AnswerApproved
}

// reply gives the questions back with their answers, each named by its question's text.
func (d claude) reply(t *thread, a ask, _ []Reply, answers []string) bool {
	var input map[string]any
	if json.Unmarshal(a.input, &input) != nil {
		return false
	}
	named := map[string]string{}
	for i, answer := range answers {
		named[a.questions[i].Question] = answer
	}
	input["answers"] = named
	raw, _ := json.Marshal(input)
	t.stdin.send(controlAnswer(a.id, raw, ""))
	return true
}

// mode changes the running turn's mode from its next action, and the waiting messages'.
func (d claude) mode(t *thread, mode string) {
	t.mode = mode
	for _, msg := range t.waiting() {
		msg.mode = mode
	}
	if t.stdin != nil {
		t.stdin.send(modeLine(mode))
	}
}
