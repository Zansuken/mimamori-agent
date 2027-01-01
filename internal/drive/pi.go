package drive

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Pi (decision 0080), driven through the RPC mode of the member's own `pi`: one `pi --mode rpc` process per turn, on
// the thread's id as its session, as Claude Code. Pi asks before nothing by itself: mima loads its own extension, which
// holds every call of a tool until mima answers. mima lets it go ahead by the thread's mode, or asks the member.

const (
	piMissing  = "Pi is not installed on this machine"
	piNoResult = "Pi ended without a result"
	piNoMode   = "Pi has no such permission mode"
	// piAsk starts the title of the select our extension opens for a call.
	piAsk   = "mimamori:approval "
	piAllow = "allow"
	// piLimit starts the notification by which our extension says a provider's answer was a plan's limit, then the time it
	// resets in milliseconds, 0 when the provider didn't say (decision 0115).
	piLimit = "mimamori:limit "
	// piClosed starts mima's own refusal, whose reason follows for the model.
	piClosed = "closed:"
)

//go:embed pi/mimamori.ts
var piExtension []byte

// piClosedExtension keeps a subagent's own process out of `mima`'s files (decision 0121).
//
//go:embed pi/closed.ts
var piClosedExtension []byte

// piCompat lets Pi use the repository's .claude/ setup: skills, hooks, agents, questions (decision 0081).
//
//go:embed pi/claude-compat.ts
var piCompat []byte

// piReadOnly are Pi's tools that change nothing: they never wait for the member. TodoWrite is claude-compat's to-do
// list (MIM-99): it only says where the agent is.
var piReadOnly = map[string]bool{"read": true, "grep": true, "find": true, "ls": true, "TodoWrite": true}

// piEdits are its tools that change a file: Accept edits lets them go ahead inside the thread's folder.
var piEdits = map[string]bool{"edit": true, "write": true}

// piModes are the modes Pi is driven in. It has no plan mode of its own.
var piModes = []string{"ask", "accept-edits", "accept-all"}

type pi struct{ m *Manager }

func (d pi) noResult() string { return piNoResult }

// mode takes effect at once: mima answers each call by the mode as it is when the call comes.
func (d pi) mode(t *thread, mode string) {
	t.mode = mode
	for _, msg := range t.waiting() {
		msg.mode = mode
	}
}

// interrupt answers what waits, asks Pi to abort the run, then kills what is left of it. Pi's abort waits for a dialog
// still open, so the answers go first.
func (d pi) interrupt(t *thread) {
	cmd, done := t.cmd, t.done
	if t.stdin == nil || !t.prompting {
		go killTree(cmd, done)
		return
	}
	for _, a := range t.asks {
		t.stdin.send(piCancel(a.rpc))
	}
	t.stdin.send(piLine(map[string]string{"type": "abort"}))
	go func() {
		select {
		case <-done:
		case <-time.After(stopGrace):
			killTree(cmd, done)
		}
	}()
}

func (d pi) answer(t *thread, a ask, approve, _ bool) string {
	if approve {
		t.stdin.send(piLine(map[string]any{"type": "extension_ui_response", "id": json.RawMessage(a.rpc), "value": piAllow}))
		return AnswerApproved
	}
	t.stdin.send(piCancel(a.rpc))
	return AnswerDenied
}

// reply answers another extension's dialog: a choice by its label, a confirmation by yes, else the member's words.
func (d pi) reply(t *thread, a ask, replies []Reply, answers []string) bool {
	response := map[string]any{"type": "extension_ui_response", "id": json.RawMessage(a.rpc)}
	reply := replies[0]
	switch {
	case a.dialog == "confirm":
		response["confirmed"] = len(reply.Choices) == 1 && reply.Choices[0] == 0
	case a.dialog == "select" && len(reply.Choices) == 1 && reply.Text == "":
		response["value"] = a.questions[0].Options[reply.Choices[0]].Label
	default:
		response["value"] = answers[0]
	}
	t.stdin.send(piLine(response))
	return true
}

// piToolsEnv gives mima's extension the MCP server of a turn (helpers.go). It takes it out of the environment, so that no
// command of the turn inherits it; on Linux another process of the member's can still read it in /proc (decision 0113).
const piToolsEnv = "MIMA_PI_HELPERS"

// piLimitsEnv gives the extension piLimits, when there are some.
const piLimitsEnv = "MIMA_PI_LIMITS"

// piLimitRule says when a provider's answer, as Pi reports it to an extension (`after_provider_response`: a status and
// the headers, lowercased, and no body), is a plan's usage limit for sure and not a short rate limit: the provider Pi
// names for the model, the status, a header with the value that says the plan is exhausted, and the header with the
// reset, in `Unit` "epoch" (seconds since 1970) or "seconds" (from now).
type piLimitRule struct {
	Provider string `json:"provider"`
	Status   int    `json:"status"`
	Header   string `json:"header"`
	Equals   string `json:"equals"`
	Reset    string `json:"reset,omitempty"`
	Unit     string `json:"unit,omitempty"`
}

// piLimits is the list of providers whose limit is recognized (decision 0115). It is empty: tried with Pi 1.10.0, none
// of the plans Pi documents says its limit in a status and headers. A bare 429 is not enough, the codes are in bodies
// the extension is not given, and an error inside a started stream gives no event at all. A sentence is never read.
// A local model has no plan, so no rule names one.
var piLimits = []piLimitRule{}

func piLine(v any) []byte {
	raw, _ := json.Marshal(v)
	return append(raw, '\n')
}

func piCancel(id json.RawMessage) []byte {
	return piLine(map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true})
}

// FindPi is the member's own `pi`, which npm puts beside node.
func FindPi(home string) (string, error) {
	var candidates []string
	if runtime.GOOS != "windows" {
		candidates = []string{
			filepath.Join(home, ".local", "bin", "pi"),
			filepath.Join(home, ".npm-global", "bin", "pi"),
			"/opt/homebrew/bin/pi", "/usr/local/bin/pi", "/usr/bin/pi",
		}
	} else {
		candidates = []string{filepath.Join(home, "AppData", "Roaming", "npm", "pi.cmd")}
	}
	return findProgram("pi", candidates...)
}

// piExtensionPaths writes mima's extensions where the turn loads them from, and returns their paths in load order:
// the .claude/ layer first, so a project hook refuses a call before the member is asked about it.
func (m *Manager) piExtensionPaths() ([]string, error) {
	dir := filepath.Join(credentials.Dir(m.opts.Home), "pi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	compat := filepath.Join(dir, "claude-compat.ts")
	if err := writeAtomic(dir, compat, piCompat); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "mimamori.ts")
	return []string{compat, path}, writeAtomic(dir, path, piExtension)
}

// piGateEnv tells the `subagent` tool what its own process is kept out of `mima`'s files with (decision 0121).
const piGateEnv = "MIMA_PI_GATE"

// piGate writes the extension a subagent's process loads, and returns what the environment says of it.
func (c closure) piGate(dir string) (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "closed.ts")
	raw, _ := json.Marshal(map[string]string{"extension": path, "program": program, "word": c.word()})
	return piGateEnv + "=" + string(raw), writeAtomic(dir, path, piClosedExtension)
}

func (d pi) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	path, err := m.opts.Pi()
	if err != nil {
		return StatusFailed, piMissing
	}
	if !oneOf(msg.mode, piModes) {
		return StatusFailed, piNoMode
	}
	extensions, err := m.piExtensionPaths()
	if err != nil {
		return StatusFailed, "could not start Pi: " + pathless.Bare(err).Error()
	}
	gate, err := m.closure(t, dir).piGate(filepath.Dir(extensions[0]))
	if err != nil {
		return StatusFailed, "could not start Pi: " + pathless.Bare(err).Error()
	}
	images, err := m.download(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	// The member's own extensions load too: only ours are added. --session-id opens the thread's session in its folder,
	// or makes it.
	// A thread that changed to Pi has a session of its own (decision 0131).
	args := []string{"--mode", "rpc", "--session-id", m.piSession(t)}
	for _, extension := range extensions {
		args = append(args, "--extension", extension)
	}
	if msg.model != "default" {
		args = append(args, "--model", msg.model)
	}
	if msg.notes != nil && msg.notes.file != "" {
		args = append(args, "--append-system-prompt", msg.notes.file)
	}
	prompt := piPrompt("prompt", "prompt", m.told(t.id, msg), images)
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), ThreadEnv+"="+t.id, gate)
	play := &piTurn{m: m, t: t, dir: dir, calls: map[string]*piCall{}}
	if msg.tools != nil {
		server := msg.tools.config()
		server["name"] = msg.tools.name
		raw, _ := json.Marshal(server)
		cmd.Env = append(cmd.Env, piToolsEnv+"="+string(raw))
		play.tools = msg.tools.mcpTools()
	}
	// Nobody else gives the extension its rules.
	cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool { return strings.HasPrefix(v, piLimitsEnv+"=") })
	if len(piLimits) > 0 {
		raw, _ := json.Marshal(piLimits)
		cmd.Env = append(cmd.Env, piLimitsEnv+"="+string(raw))
	}
	// gives are the messages sent into the turn, written in order once their images are here.
	var gives lane
	port := func(s *steering) {
		stdin := t.stdin
		gives.run(func() {
			images, err := m.download(t, s.msg)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.dispatch(t, s, err, func() bool { return stdin.try(piLine(piPrompt(s.msg.command, "steer", m.told(t.id, s.msg), images))) })
		})
	}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "Pi", func() {
		t.live = msg.mode
		t.prompting = true
		m.prompted(t)
		t.stdin.send(piLine(prompt))
		m.listens(t, port)
	})
	if status != "" {
		return status, failure
	}
	left := hold(cmd)
	defer t.stdin.close()
	for {
		line, err := out.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && play.line(line) {
			// Pi will not go on by itself: closing its stdin ends it.
			t.stdin.close()
		}
		if err != nil {
			break
		}
	}
	ended := <-exited
	m.mu.Lock()
	t.port = nil
	m.mu.Unlock()
	gives.wait()
	m.mu.Lock()
	t.prompting = false
	stopping := t.stopping || m.closing
	m.mu.Unlock()
	// A turn that settled has no subagent left.
	left(stopping || !play.settled)

	switch {
	case play.refused != "":
		return StatusFailed, play.refused
	// The plan's limit ended the turn: our extension said so, and Pi was told to stop trying (decision 0115).
	case play.limit != nil && !stopping:
		m.hitLimit(t, *play.limit)
		return StatusFailed, piNoResult
	case play.settled && (play.aborted || stopping):
		return StatusStopped, ""
	case play.settled && play.failure != "":
		return StatusFailed, play.failure
	case play.settled:
		return StatusDone, ""
	case stopping:
		return StatusStopped, ""
	case ended != nil:
		return StatusFailed, exitFailure("pi", ended)
	}
	return StatusFailed, piNoResult
}

// piPrompt is a message as Pi's `prompt` and `steer` take it (decisions 0080 and 0114).
func piPrompt(id, kind string, msg message, images [][]byte) map[string]any {
	type image struct {
		Type     string `json:"type"`
		Data     []byte `json:"data"`
		MimeType string `json:"mimeType"`
	}
	prompt := map[string]any{"id": id, "type": kind, "message": msg.text}
	if len(images) > 0 {
		var list []image
		for i, raw := range images {
			list = append(list, image{Type: "image", Data: raw, MimeType: msg.images[i].Type})
		}
		prompt["images"] = list
	}
	return prompt
}

// piTurn reads one turn's records into entries, and holds what Pi asks for the member.
type piTurn struct {
	m     *Manager
	t     *thread
	dir   string
	calls map[string]*piCall
	// settled: Pi will not go on by itself; aborted: because it was stopped. failure is why its last reply failed,
	// refused why it did not take the prompt.
	settled, aborted bool
	failure, refused string
	// limit is when the plan's limit resets, the zero time when nobody knows, once our extension said it is reached.
	limit *time.Time
	// parts are those of the reply being written, by their place in it: Pi may write them in turn.
	parts map[int]*piPart
	// tools are the helper tools by their names, none when the turn has none (helpers.go).
	tools []string
	// prompted says the turn's own prompt showed in Pi's run, and unknown counts the user messages that showed after it,
	// while one was sent into the turn, that were none mima could tell.
	prompted bool
	unknown  int
}

// piPart is a text, a thought or a call being written.
type piPart struct {
	progress Progress
	// args is the start of a call's arguments, until they name its file.
	args []byte
}

type piCall struct {
	name string
	path string
}

// piRecord is a line Pi writes, of any kind: the fields of those mima reads.
type piRecord struct {
	Type    string          `json:"type"`
	ID      json.RawMessage `json:"-"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    struct {
		Disposition string `json:"disposition"`
	} `json:"data"`
	Aborted bool      `json:"aborted"`
	Message piMessage `json:"-"`
	// A tool's execution.
	Call    string          `json:"toolCallId"`
	Tool    string          `json:"toolName"`
	Args    json.RawMessage `json:"args"`
	Result  json.RawMessage `json:"result"`
	IsError bool            `json:"isError"`
	// What a reply being written adds (message_update): a piece of text, of a thought or of a call's arguments.
	Update struct {
		Type  string `json:"type"`
		Index int    `json:"contentIndex"`
		Tool  string `json:"toolName"`
		Delta string `json:"delta"`
	} `json:"assistantMessageEvent"`
	// An extension's dialog.
	Method  string   `json:"method"`
	Title   string   `json:"title"`
	Text    string   `json:"-"`
	Options []string `json:"options"`
}

func (r *piRecord) UnmarshalJSON(raw []byte) error {
	type plain piRecord
	var v struct {
		ID      json.RawMessage `json:"id"`
		Message json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, (*plain)(r)); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	r.ID = v.ID
	// `message` is a message in session events, and a dialog's text in an extension's.
	if len(v.Message) > 0 && v.Message[0] == '"' {
		_ = json.Unmarshal(v.Message, &r.Text)
	} else if len(v.Message) > 0 {
		_ = json.Unmarshal(v.Message, &r.Message)
	}
	return nil
}

type piMessage struct {
	Role    string `json:"role"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Stop     string `json:"stopReason"`
	Error    string `json:"errorMessage"`
}

// line reads one record, and says whether Pi is done.
func (p *piTurn) line(raw []byte) bool {
	var r piRecord
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	m, t := p.m, p.t
	closed := ""
	if r.Type == "extension_ui_request" {
		closed = p.closes(r)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch r.Type {
	case "response":
		if r.Command == "steer" {
			p.steered(r)
		}
		if r.Command != "prompt" {
			return false
		}
		if !r.Success {
			p.refused = cut(t.masker.Text(strings.TrimSpace(r.Error)), MaxTurnError)
			if p.refused == "" {
				p.refused = piNoResult
			}
			return true
		}
		if r.Data.Disposition == "handled" {
			// An extension's command took it: no run follows.
			p.settled = true
			return true
		}
	case "turn_start":
		// Pi asks its model: nothing comes until it has read the whole context.
		p.parts = nil
		m.writing(t, Progress{Doing: DoingReading})
	case "message_update":
		p.update(r.Update.Type, r.Update.Index, r.Update.Tool, r.Update.Delta)
	case "message_start":
		p.delivered(r.Message)
	case "message_end":
		p.message(r.Message)
	case "tool_execution_start":
		p.start(r)
	case "tool_execution_end":
		p.end(r)
	case "extension_ui_request":
		// With no rule given, no notification is a limit, whichever extension sends it.
		if r.Method == "notify" && len(piLimits) > 0 && strings.HasPrefix(r.Text, piLimit) {
			p.limited(strings.TrimPrefix(r.Text, piLimit))
			return false
		}
		p.dialog(r, closed)
	case "agent_settled":
		p.settled, p.aborted = true, r.Aborted
		// What it did not deliver by now it never will, whatever its answer to `steer` said (seen with 1.11.0).
		t.port = nil
		for _, s := range slices.Clone(t.sending) {
			switch {
			case !s.given:
			case s.sent && p.unknown > 0:
				// It may be one mima could not tell: it is left unsure, never sent again.
				p.unknown--
			default:
				m.refused(t, s)
			}
		}
		return true
	}
	return false
}

// limited takes our extension's word that a provider's answer was the plan's limit: a number, the time it resets in
// milliseconds, 0 when nobody knows. Anything else is no limit, whoever sent it. Pi would go on trying, so it is told
// to stop. Called with the lock held.
func (p *piTurn) limited(said string) {
	n, err := strconv.ParseInt(said, 10, 64)
	if err != nil || n < 0 || p.limit != nil || p.t.stopping {
		return
	}
	var resets time.Time
	if n > 0 {
		resets = time.UnixMilli(n)
	}
	p.limit = &resets
	pi{p.m}.interrupt(p.t)
}

// steered takes Pi's answer to a `steer`: a refusal, or an extension that took the message as its command. A success
// says only that it is queued. Called with the lock held.
func (p *piTurn) steered(r piRecord) {
	var id string
	_ = json.Unmarshal(r.ID, &id)
	s := p.t.sent(id)
	switch {
	case s == nil:
	case !r.Success:
		p.m.refused(p.t, s)
	case r.Data.Disposition == "handled":
		p.m.taken(p.t, s)
	}
}

// delivered is a user message Pi puts in its run: the turn's own prompt, then each message sent into the turn, known by
// its words, for Pi gives it no id. Called with the lock held.
func (p *piTurn) delivered(msg piMessage) {
	if msg.Role != "user" {
		return
	}
	// The first is the prompt's: Pi puts it in its run before it reads what was sent into it.
	if !p.prompted {
		p.prompted = true
		return
	}
	var texts []string
	for _, part := range msg.Content {
		if part.Type == "text" {
			texts = append(texts, part.Text)
		}
	}
	said := strings.TrimSpace(strings.Join(texts, ""))
	for _, s := range p.t.sending {
		if s.sent && piSaid(said, p.m.told(p.t.id, s.msg)) {
			p.m.taken(p.t, s)
			return
		}
	}
	if slices.ContainsFunc(p.t.sending, func(s *steering) bool { return s.sent }) {
		p.unknown++
	}
}

// piSaid tells whether said is msg's words as Pi puts them in its run. To a message whose image it resizes or converts,
// Pi 1.11.0 adds a note in brackets after a blank line.
func piSaid(said string, msg message) bool {
	want := strings.TrimSpace(msg.text)
	if said == want {
		return true
	}
	if want != "" {
		note, ok := strings.CutPrefix(said, want+"\n\n")
		if !ok {
			return false
		}
		said = note
	}
	return len(msg.images) > 0 && strings.HasPrefix(said, "[Image")
}

// update counts what Pi's reply adds, and says what it is: its words go nowhere before the reply ends. Called with the
// lock held.
func (p *piTurn) update(kind string, index int, tool, delta string) {
	what, step, _ := strings.Cut(kind, "_")
	doing := map[string]string{"thinking": DoingThinking, "text": DoingReply, "toolcall": DoingTool}[what]
	if doing == "" || step != "start" && step != "delta" {
		return
	}
	part := p.parts[index]
	if step == "start" {
		part = &piPart{progress: Progress{Doing: doing}}
		if doing == DoingTool {
			if part.progress.Tool = tool; tool == "" || len(tool) > maxToolName {
				part.progress.Tool = "a tool"
			}
		}
		if p.parts == nil {
			p.parts = map[int]*piPart{}
		}
		p.parts[index] = part
	} else {
		if part == nil || part.progress.Doing != doing {
			return
		}
		part.progress.Chars += Length(delta)
		if doing == DoingTool && part.progress.Summary == "" && len(part.args) < maxProgressArgs {
			part.args = append(part.args, delta...)
			if path := pathSoFar(part.args); path != "" {
				part.progress.Summary = cut(p.t.masker.Text(firstLine(relative(path, p.dir))), MaxSummary)
			}
		}
	}
	p.m.writing(p.t, part.progress)
}

// message is a reply of Pi's, once ended: its text, and why it failed if it did. Called with the lock held.
func (p *piTurn) message(msg piMessage) {
	if msg.Role != "assistant" {
		return
	}
	p.t.progress, p.parts = nil, nil
	var texts []string
	for _, part := range msg.Content {
		if part.Type == "text" && strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
	}
	model := msg.Model
	if msg.Provider != "" && msg.Model != "" {
		model = msg.Provider + "/" + msg.Model
	}
	if model = cut(model, maxModelID); model == "" {
		model = "unknown"
	}
	if text := strings.Trim(strings.Join(texts, "\n\n"), "\r\n"); text != "" {
		p.m.emit(p.t, Entry{Kind: KindText, At: stamp(p.m.opts.Now()), Text: cut(p.t.masker.Text(text), MaxText), Model: model})
	}
	p.failure = ""
	if msg.Stop == "error" {
		p.failure = cut(p.t.masker.Text(strings.TrimSpace(msg.Error)), MaxTurnError)
		if p.failure == "" {
			p.failure = piNoResult
		}
	}
}

// start shows a call as it begins: before Pi asks about it. Called with the lock held.
func (p *piTurn) start(r piRecord) {
	if r.Call == "" || r.Tool == "" || len(r.Call) > maxToolID || len(r.Tool) > maxToolName || p.calls[r.Call] != nil {
		return
	}
	path := piArgPath(r.Args)
	p.calls[r.Call] = &piCall{name: r.Tool, path: path}
	masker := &p.t.masker
	p.m.emit(p.t, Entry{
		Kind:    KindTool,
		At:      stamp(p.m.opts.Now()),
		ID:      r.Call,
		Name:    r.Tool,
		Summary: cut(masker.Text(firstLine(piSummary(r.Tool, r.Args, p.dir))), MaxSummary),
		Input:   cut(piInput(r.Args, path, masker), MaxInput),
	})
}

// end shows a call's result, once. Called with the lock held.
func (p *piTurn) end(r piRecord) {
	c := p.calls[r.Call]
	if c == nil {
		return
	}
	delete(p.calls, r.Call)
	// Pi no longer waits for an answer about it.
	p.m.withdraw(p.t, func(a ask) bool { return a.call == r.Call })
	var result struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(r.Result, &result)
	output := resultText(result.Content)
	masker := &p.t.masker
	if isEnvFile(c.path) && c.name == "read" && !r.IsError {
		output = masker.EnvFile(output)
	}
	p.m.emit(p.t, Entry{Kind: KindToolResult, At: stamp(p.m.opts.Now()), ID: r.Call, Output: cutMarked(masker.Text(output), MaxOutput), IsError: r.IsError})
}

// piCallAsked is the call our extension asks about.
type piCallAsked struct {
	Tool  string          `json:"tool"`
	Call  string          `json:"call"`
	Input json.RawMessage `json:"input"`
}

func (r piRecord) asked() (call piCallAsked, ours, ok bool) {
	mine, ours := strings.CutPrefix(r.Title, piAsk)
	if !ours || r.Method != "select" {
		return call, false, false
	}
	return call, true, json.Unmarshal([]byte(mine), &call) == nil && call.Tool != "" && len(call.Tool) <= maxToolName
}

// closes is why a call Pi asks about is refused in every mode, or "" (decision 0121). Called without the lock: a long
// command, or a slow disk, would hold every thread.
func (p *piTurn) closes(r piRecord) string {
	call, _, ok := r.asked()
	if !ok || slices.Contains(p.tools, call.Tool) {
		return ""
	}
	return p.m.closure(p.t, p.dir).told(call.Tool, call.Input, p.dir)
}

// dialog is an extension asking: ours about a call, which the mode may answer, or another's, which becomes a question.
// closed is why the call is refused, if it is. Called with the lock held.
func (p *piTurn) dialog(r piRecord, closed string) {
	if len(r.ID) == 0 || !oneOf(r.Method, []string{"select", "confirm", "input", "editor"}) {
		// Fire-and-forget: a notification, a status, a title.
		return
	}
	t := p.t
	a := ask{rpc: append(json.RawMessage(nil), r.ID...), dialog: r.Method}
	if t.stopping || p.m.closing {
		t.stdin.send(piCancel(a.rpc))
		return
	}
	if call, ours, ok := r.asked(); ours {
		if !ok {
			t.stdin.send(piCancel(a.rpc))
			return
		}
		if closed != "" {
			// Before the mode.
			t.stdin.send(piLine(map[string]any{"type": "extension_ui_response", "id": json.RawMessage(a.rpc), "value": piClosed + closed}))
			return
		}
		if slices.Contains(p.tools, call.Tool) || piGoesAhead(t.mode, call.Tool, piArgPath(call.Input), p.dir, p.m.opts.Home) {
			t.stdin.send(piLine(map[string]any{"type": "extension_ui_response", "id": json.RawMessage(a.rpc), "value": piAllow}))
			return
		}
		a.tool, a.call, a.input = call.Tool, call.Call, call.Input
		path := piArgPath(call.Input)
		a.request = func(masker *mask.Masker) string { return piRequest(call.Tool, call.Input, path, masker) }
	} else {
		q, ok := piQuestion(r)
		if !ok {
			t.stdin.send(piCancel(a.rpc))
			return
		}
		a.questions = []Question{q}
	}
	a.id = newAskID()
	t.asks = append(t.asks, a)
	if len(t.asks) == 1 {
		p.m.showAsk(t)
	}
}

// piQuestion is another extension's dialog as a question: a choice, a yes or no, or words.
func piQuestion(r piRecord) (Question, bool) {
	text := strings.TrimSpace(r.Title)
	if words := strings.TrimSpace(r.Text); words != "" {
		text = strings.TrimSpace(text + "\n\n" + words)
	}
	if text == "" {
		return Question{}, false
	}
	q := Question{Question: cut(text, MaxQuestion), Options: []Option{}}
	switch r.Method {
	case "confirm":
		q.Options = []Option{{Label: "Yes"}, {Label: "No"}}
	case "select":
		if len(r.Options) == 0 || len(r.Options) > MaxOptions {
			return Question{}, false
		}
		for _, label := range r.Options {
			if strings.TrimSpace(label) == "" || Length(label) > MaxLabel {
				return Question{}, false
			}
			q.Options = append(q.Options, Option{Label: label})
		}
	}
	return q, true
}

// piGoesAhead says whether a call needs no answer from the member in this mode: Pi's reading tools never do, Accept
// edits lets an edit inside the folder go, Accept everything lets anything go.
func piGoesAhead(mode, tool, path, dir, home string) bool {
	switch {
	case piReadOnly[tool], mode == "accept-all":
		return true
	case mode == "accept-edits" && piEdits[tool]:
		// Pi reads a leading @ as no part of the name.
		path = strings.TrimPrefix(path, "@")
		if strings.HasPrefix(path, "~") {
			path = piAbs(path, dir, home)
		}
		return path != "" && inProject([]string{path}, dir)
	}
	return false
}

// piAbs is a path as Pi resolves it: from the folder, or the home for one that starts with ~.
func piAbs(path, dir, home string) string {
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		return filepath.Join(home, rest)
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

func piArgPath(args json.RawMessage) string {
	var fields struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(args, &fields)
	return fields.Path
}

// piInput is a call's arguments as compact JSON, masked: what it writes in a .env file, by its values.
func piInput(args json.RawMessage, path string, masker *mask.Masker) string {
	if isEnvFile(path) {
		var fields map[string]any
		if json.Unmarshal(args, &fields) == nil {
			for name, value := range fields {
				if name != "path" {
					fields[name] = maskEnvValue(value, masker)
				}
			}
			if raw, err := json.Marshal(fields); err == nil {
				args = raw
			}
		}
	}
	var compact bytes.Buffer
	if json.Compact(&compact, args) != nil {
		return "{}"
	}
	return masker.Text(compact.String())
}

// piRequest is what a call asks the member to allow: a command as it is, else its arguments.
func piRequest(tool string, args json.RawMessage, path string, masker *mask.Masker) string {
	var fields map[string]any
	if json.Unmarshal(args, &fields) != nil {
		return tool
	}
	if command, ok := fields["command"].(string); ok && tool == "bash" {
		return command
	}
	var out bytes.Buffer
	if json.Indent(&out, []byte(piInput(args, path, masker)), "", "  ") != nil {
		return tool
	}
	return out.String()
}

// piSummary is a call in one line: the file it touches relative to the folder, a command's first line, a search.
func piSummary(tool string, args json.RawMessage, dir string) string {
	var input map[string]any
	_ = json.Unmarshal(args, &input)
	switch tool {
	case "read", "edit", "write", "ls":
		return relative(str(input, "path"), dir)
	case "bash":
		return firstLine(str(input, "command"))
	case "grep":
		text := `"` + str(input, "pattern") + `"`
		if path := str(input, "path"); path != "" {
			text += " in " + relative(path, dir)
		}
		return text
	case "find":
		return str(input, "pattern")
	}
	return ""
}
