package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/notes"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Antigravity (MIM-77, decision 0078), driven through the ACP server of the member's own `agy`: one `agy acp` process
// per turn. agy chooses its session's id, which the thread's state keeps; its hook is told the thread's through
// ThreadEnv. What agy must ask for becomes an approval, and only the member's answer lets it go ahead. A hook of mima's
// makes it ask before a write that decides what runs later (antigravity_gate.go): that it runs is checked before each
// prompt, and such a write that did not ask stops the turn.

// ThreadEnv names the thread to agy's hook: `mima hook` reports it as the session.
const ThreadEnv = "MIMAMORI_THREAD"

// DrivenEnv names the thread to a driven Claude Code turn's hooks, whose session is the thread's own id: it notes no
// shared chat (decision 0065). Not ThreadEnv, which would rename an agent this turn starts.
const DrivenEnv = "MIMAMORI_DRIVEN"

// SessionEnv is the session ThreadEnv stands for, for a Claude Code thread that went back (decision 0116): an agent this
// turn starts by itself has another, and keeps its own name.
const SessionEnv = "MIMAMORI_SESSION"

// setupWait bounds each step before the prompt: agy answers within a few seconds.
const setupWait = time.Minute

const (
	antigravityMissing   = "Antigravity is not installed on this machine"
	antigravitySignedOut = "Antigravity is not signed in on this machine. Run `agy acp --login` there, then send your message again."
	antigravitySilent    = "Antigravity did not answer"
	antigravityNoResult  = "Antigravity ended without a result"
	antigravityProtocol  = "This version of Antigravity speaks another protocol than this mima"
	antigravityNoMode    = "Antigravity has no such permission mode"
	antigravityUnchecked = "Mimamori couldn't check that Antigravity asks before changing protected files, so your message didn't run. Check that Antigravity and mima are up to date on this machine."
	antigravityStray     = "Antigravity changed a protected file without asking, so the turn was stopped. Look at that change before you go on."
)

type antigravity struct{ m *Manager }

// antigravityMode is agy's name for a thread's mode, or "" for one it must not be driven in. Its `default` writes in the
// project without asking, so it is what the member knows as Accept edits.
func antigravityMode(mode string) string {
	switch mode {
	case "accept-edits":
		return "default"
	case "plan":
		return "plan"
	}
	return ""
}

func (d antigravity) noResult() string { return antigravityNoResult }

// mode changes the waiting messages' only: agy may confirm a stricter mode and still run the turn's next command
// unasked (decision 0078).
func (d antigravity) mode(t *thread, mode string) {
	for _, msg := range t.waiting() {
		msg.mode = mode
	}
}

// interrupt asks agy to cancel the turn, then kills what is left of it.
func (d antigravity) interrupt(t *thread) {
	cmd, done := t.cmd, t.done
	if t.acp == nil || !t.prompting {
		go killTree(cmd, done)
		return
	}
	for _, a := range t.asks {
		refuseAsk(t.acp, a)
	}
	t.acp.Notify("session/cancel", map[string]string{"sessionId": t.state.Session})
	go func() {
		select {
		case <-done:
		case <-time.After(stopGrace):
			killTree(cmd, done)
		}
	}()
}

// The answers ACP expects to a permission request.
func selected(option string) any {
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": option}}
}

func cancelled() any { return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}} }

// refuseAsk answers a request whose member will not.
func refuseAsk(client *acp.Client, a ask) {
	if a.questions != nil {
		client.Respond(a.rpc, map[string]string{"action": "cancel"})
		return
	}
	client.Respond(a.rpc, cancelled())
}

func (d antigravity) answer(t *thread, a ask, approve, _ bool) string {
	switch {
	case approve:
		t.acp.Respond(a.rpc, selected(a.allow))
		return AnswerApproved
	case a.deny != "":
		t.acp.Respond(a.rpc, selected(a.deny))
	default:
		t.acp.Respond(a.rpc, cancelled())
	}
	return AnswerDenied
}

func (d antigravity) reply(t *thread, a ask, replies []Reply, _ []string) bool {
	content := map[string]any{}
	for i, reply := range replies {
		f := a.fields[i]
		var picked []string
		for _, choice := range reply.Choices {
			picked = append(picked, f.values[choice])
		}
		switch {
		case len(picked) > 0 && f.multiple:
			content[f.name] = picked
		case len(picked) > 0:
			content[f.name] = picked[0]
		}
		if reply.Text != "" {
			content[f.words] = reply.Text
		}
	}
	t.acp.Respond(a.rpc, map[string]any{"action": "accept", "content": content})
	return true
}

func (d antigravity) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	agy, err := m.opts.Antigravity()
	if err != nil {
		return StatusFailed, antigravityMissing
	}
	mode := antigravityMode(msg.mode)
	if mode == "" {
		return StatusFailed, antigravityNoMode
	}
	images, err := m.download(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	gate, err := agyGateFolder(m.opts.Home)
	if err != nil {
		m.opts.Log("thread %s: the Antigravity gate was not written: %v", t.id, pathless.Bare(err))
		return StatusFailed, antigravityUnchecked
	}
	word, answer := newAskID(), "mimamori:"+newAskID()
	given := agyGate{Dir: dir, Word: word, Answer: answer, Closed: m.closure(t, dir).moving(AgentAntigravity)}
	if msg.notes != nil {
		given.Notes = msg.notes.file
	}
	env, _ := json.Marshal(given)
	// The gate's folder is added to this process only: nothing is written in agy's settings or in the project.
	cmd := exec.Command(agy, "acp", "--add-dir", gate)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), ThreadEnv+"="+t.id, AntigravityGateEnv+"="+string(env))
	play := &antigravityTurn{
		m: m, t: t, dir: dir, model: msg.model, word: word, answer: answer, tools: msg.tools,
		calls: map[string]*agyCall{}, asked: map[string]bool{},
	}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "Antigravity", func() {
		play.client = acp.New(t.stdin.send, play)
		t.acp = play.client
	})
	if status != "" {
		return status, failure
	}
	defer t.stdin.close()
	read := make(chan struct{})
	go func() {
		defer close(read)
		for {
			line, err := out.ReadBytes('\n')
			play.client.Read(line)
			if err != nil {
				play.client.Close()
				return
			}
		}
	}()

	reason, failed := play.converse(dir, mode, msg, images)

	m.mu.Lock()
	play.flush()
	t.prompting = false
	stopping := t.stopping || m.closing
	loose := play.loose
	m.mu.Unlock()
	// agy ends by itself once its stdin is closed, which leaves what its hook started in the background alone.
	if stopping || loose != "" {
		go killTree(cmd, t.done)
	} else {
		t.stdin.close()
	}
	var ended error
	select {
	case ended = <-exited:
	case <-time.After(stopGrace):
		go killTree(cmd, t.done)
		ended = <-exited
	}
	<-read

	if loose != "" {
		return StatusFailed, loose
	}
	// A turn that failed may have met its plan's limit, which agy doesn't say: its own command does (decision 0115).
	// Only once the turn failed; the turn keeps its own error unless the limit of its model's group is reached.
	failing := func(words string) (string, string) {
		if stopping {
			return StatusFailed, words
		}
		model := msg.model
		if model == "default" {
			model = play.current
		}
		if resets, limited := agyLimited(agy, play.version, model); limited {
			m.hitLimit(t, resets)
			return StatusFailed, antigravityNoResult
		}
		return StatusFailed, words
	}
	if failed != nil {
		var refusal *acp.Error
		var shown shownError
		switch {
		case errors.Is(failed, errOutruled):
			return statusOutruled, ""
		case errors.Is(failed, errSignedOut):
			return StatusFailed, antigravitySignedOut
		case errors.As(failed, &shown):
			return StatusFailed, failed.Error()
		case errors.Is(failed, acp.ErrClosed) && ended != nil:
			return failing(exitFailure("agy", ended))
		case errors.Is(failed, acp.ErrClosed):
			return failing(antigravityNoResult)
		case errors.Is(failed, context.DeadlineExceeded):
			return failing(antigravitySilent)
		case errors.As(failed, &refusal):
			return failing(refusal.Error())
		}
		return failing(failed.Error())
	}
	switch reason {
	case "end_turn":
		return StatusDone, ""
	case "cancelled":
		return StatusStopped, ""
	}
	return failing("Antigravity stopped: " + reason)
}

// shownError is an error whose words the thread shows as they are, so they start as a sentence does.
type shownError string

func (e shownError) Error() string { return string(e) }

var (
	errSignedOut       = errors.New("signed out")
	errProtocol  error = shownError(antigravityProtocol)
)

// openAntigravity says hello to an agy just started, and returns its version.
func openAntigravity(ctx context.Context, client *acp.Client) (string, error) {
	var hello struct {
		Protocol int `json:"protocolVersion"`
		Agent    struct {
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	err := setupCall(ctx, client, "initialize", map[string]any{
		"protocolVersion": acp.Version,
		// No file system and no terminal of ours: agy uses its own, under its own permissions.
		"clientCapabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}}},
		"clientInfo":         map[string]string{"name": "mimamori", "version": "1"},
	}, &hello)
	if err == nil && hello.Protocol != acp.Version {
		err = errProtocol
	}
	return hello.Agent.Version, err
}

// agySession is agy's answer to session/new. Its `_meta` holds the person's plan: it is not read (decision 0079).
type agySession struct {
	ID     string `json:"sessionId"`
	Models struct {
		Available []struct {
			ID   string `json:"modelId"`
			Name string `json:"name"`
		} `json:"availableModels"`
		Current string `json:"currentModelId"`
	} `json:"models"`
}

func sessionError(err error) error {
	var refusal *acp.Error
	if errors.As(err, &refusal) && refusal.Code == acp.AuthRequired {
		return errSignedOut
	}
	return err
}

// setupCall is a step before the prompt, which agy answers at once.
func setupCall(ctx context.Context, client *acp.Client, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, setupWait)
	defer cancel()
	return client.Call(ctx, method, params, result)
}

// antigravityTurn reads one turn's updates into entries, and holds what agy asks for the member.
type antigravityTurn struct {
	m      *Manager
	t      *thread
	client *acp.Client
	dir    string
	model  string
	// text is the message being written, and message its id: an entry once it ends.
	text    strings.Builder
	message string
	calls   map[string]*agyCall
	// heard: agy said or asked something since the prompt.
	heard bool
	// word and answer are the check's (agyGate). checking: its prompt is out, and checked is what agy said to it.
	word, answer string
	checking     bool
	checked      strings.Builder
	// asked are the calls agy asked the member about.
	asked map[string]bool
	// loose says why the turn was stopped: the gate is not proven to run, or a write did not ask.
	loose string
	// tools is the MCP server the turn was given, nil for none (helpers.go).
	tools *toolServer
	// prompts are the turn's, once its first is sent (steeracp.go).
	prompts *acpPrompts
	// version is agy's, as it said it, and current the model a session it opened started on.
	version, current string
}

type agyBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

// check sends a prompt that the gate ends before a model is called, and reads that it was the gate that ended it. An agy
// whose gate does not run would answer it instead: the turn then ends before the member's message is sent.
func (p *antigravityTurn) check(ctx context.Context, session string) error {
	p.m.mu.Lock()
	p.checking = true
	p.m.mu.Unlock()
	err := setupCall(ctx, p.client, "session/prompt", map[string]any{"sessionId": session, "prompt": []agyBlock{{
		Type: "text", Text: agyCheck + p.word + ": Mimamori checks this machine, nothing to answer.",
	}}}, nil)
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	p.checking = false
	switch {
	case p.loose != "":
		return shownError(p.loose)
	case err != nil:
		return err
	case !strings.Contains(p.checked.String(), p.answer):
		p.stray(antigravityUnchecked)
		return shownError(antigravityUnchecked)
	}
	return nil
}

// stray ends a turn that did not keep to the rules. Called with the lock held.
func (p *antigravityTurn) stray(why string) {
	if p.loose != "" {
		return
	}
	p.loose = why
	p.m.opts.Log("thread %s: %s", p.t.id, why)
	p.m.withdraw(p.t, func(ask) bool { return true })
	p.client.Close()
}

type agyCall struct {
	name string
	args json.RawMessage
	// shown: its tool entry is out; ended: its result is.
	shown, ended bool
}

// converse opens the session and plays the prompt. It returns why agy stopped.
func (p *antigravityTurn) converse(dir, mode string, msg message, images [][]byte) (string, error) {
	ctx := context.Background()
	version, err := openAntigravity(ctx, p.client)
	if err != nil {
		return "", sessionError(err)
	}
	p.version = version
	p.m.mu.Lock()
	session := p.t.state.Session
	p.m.mu.Unlock()
	fresh := session == ""
	if fresh {
		var opened agySession
		if err := setupCall(ctx, p.client, "session/new", map[string]any{"cwd": dir, "mcpServers": msg.tools.acp()}, &opened); err != nil {
			return "", sessionError(err)
		}
		if opened.ID == "" {
			return "", shownError(antigravityNoResult)
		}
		session = opened.ID
		p.current = opened.Models.Current
	} else if err := setupCall(ctx, p.client, "session/resume", map[string]any{"sessionId": session, "cwd": dir, "mcpServers": msg.tools.acp()}, nil); err != nil {
		// Its conversation may be gone from the machine: the thread says so, and never goes on as if it were a new one.
		return "", sessionError(err)
	}
	// Each process starts on agy's own choices: both are set every turn, and neither may fail in silence.
	if msg.model != "default" {
		if err := setupCall(ctx, p.client, "session/set_model", map[string]string{"sessionId": session, "modelId": msg.model}, nil); err != nil {
			return "", err
		}
	}
	if err := setupCall(ctx, p.client, "session/set_mode", map[string]string{"sessionId": session, "modeId": mode}, nil); err != nil {
		return "", err
	}
	p.m.mu.Lock()
	stopped := p.t.stopping || p.m.closing
	p.m.mu.Unlock()
	if stopped {
		return "cancelled", nil
	}
	if err := p.check(ctx, session); err != nil {
		return "", err
	}
	prompt := agyPrompt(p.m.told(p.t.id, msg), images)
	p.m.mu.Lock()
	if p.t.stopping || p.m.closing {
		p.m.mu.Unlock()
		return "cancelled", nil
	}
	if p.t.outruled(msg.mode) {
		p.m.mu.Unlock()
		return "", errOutruled
	}
	p.t.prompting, p.t.moved = true, true
	p.m.prompted(p.t)
	if fresh {
		p.t.state.Session = session
		p.m.save(p.t)
	}
	p.m.mu.Unlock()
	p.prompts = &acpPrompts{m: p.m, t: p.t, client: p.client, handover: true, flush: p.flush,
		params: func(sent message) (any, error) {
			images, err := p.m.download(p.t, sent)
			return map[string]any{"sessionId": session, "prompt": agyPrompt(p.m.told(p.t.id, sent), images)}, err
		}}
	reason, err := p.prompts.send(map[string]any{"sessionId": session, "prompt": prompt})
	if err != nil && fresh {
		p.m.mu.Lock()
		if !p.heard {
			// agy keeps no session that never took a prompt: the next message opens one, as nothing was said in this one.
			p.t.state.Session, p.t.state.NotesGiven = "", ""
			p.m.save(p.t)
		}
		p.m.mu.Unlock()
	}
	return reason, err
}

// agyPrompt is a message as `session/prompt` takes it: its images, then its text.
func agyPrompt(msg message, images [][]byte) []agyBlock {
	var prompt []agyBlock
	for i, image := range images {
		prompt = append(prompt, agyBlock{Type: "image", MimeType: msg.images[i].Type, Data: image})
	}
	if msg.text != "" {
		prompt = append(prompt, agyBlock{Type: "text", Text: msg.text})
	}
	return prompt
}

// agyUpdate is a session/update agy sends. A tool_call_update may leave out what did not change.
type agyUpdate struct {
	Kind    string          `json:"sessionUpdate"`
	Message string          `json:"messageId"`
	Content json.RawMessage `json:"content"`
	ID      string          `json:"toolCallId"`
	Name    string          `json:"name"`
	Title   string          `json:"title"`
	Args    json.RawMessage `json:"args"`
	Input   json.RawMessage `json:"rawInput"`
	Output  json.RawMessage `json:"rawOutput"`
	Status  string          `json:"status"`
}

func (p *antigravityTurn) Notification(method string, params json.RawMessage) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if method == "$/cancel_request" {
		var v struct {
			ID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(params, &v) == nil && len(v.ID) > 0 {
			p.m.withdraw(p.t, func(a ask) bool { return bytes.Equal(a.rpc, v.ID) })
		}
		return
	}
	var v struct {
		Update agyUpdate `json:"update"`
	}
	if method != "session/update" || (!p.t.prompting && !p.checking) || p.loose != "" || json.Unmarshal(params, &v) != nil {
		return
	}
	if p.checking {
		var content struct {
			Text string `json:"text"`
		}
		switch v.Update.Kind {
		case "agent_message_chunk":
			if json.Unmarshal(v.Update.Content, &content) == nil {
				p.checked.WriteString(content.Text)
			}
		case "tool_call", "tool_call_update":
			// The gate ends the check before anything: a call means it did not.
			p.stray(antigravityUnchecked)
		}
		return
	}
	p.heard = true
	switch u := v.Update; u.Kind {
	case "agent_message_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &content) != nil || content.Type != "text" {
			return
		}
		if u.Message != p.message {
			p.flush()
			p.message = u.Message
		}
		p.t.said(u.Message)
		p.text.WriteString(content.Text)
	case "tool_call", "tool_call_update":
		p.tool(u)
	}
}

// flush emits the message written so far. Called with the lock held.
func (p *antigravityTurn) flush() {
	text := strings.Trim(p.text.String(), "\r\n")
	p.text.Reset()
	if strings.TrimSpace(text) == "" {
		return
	}
	p.m.emit(p.t, Entry{Kind: KindText, At: stamp(p.m.opts.Now()), Text: cut(p.t.masker.Text(text), MaxText), Model: p.model})
}

// tool reads a call's update into its entries: the call once, its result once. Called with the lock held.
func (p *antigravityTurn) tool(u agyUpdate) {
	if u.ID == "" || len(u.ID) > maxToolID {
		return
	}
	// What it did since its last words has no name: a copy cut there would leave it out.
	p.t.said("")
	c := p.calls[u.ID]
	if c == nil {
		c = &agyCall{}
		p.calls[u.ID] = c
	}
	if c.ended {
		return
	}
	if c.name == "" {
		c.name = u.Name
	}
	if args := u.args(); args != nil {
		c.args = args
	}
	if c.name == "" || len(c.name) > maxToolName {
		return
	}
	p.flush()
	ended := u.Status == "completed" || u.Status == "failed"
	// The call that offers a note is not shown (decision 0132): one whose server is not said yet waits.
	if p.t.offer != "" && c.name == agyMcp {
		if server, tool := agyServer(c.args); server == "" && !ended {
			return
		} else if server == p.t.offer && tool == notes.Tool {
			c.ended = ended
			return
		}
	}
	// Nor is what agy reads of that tool, in the folder it keeps for the turn's server, before it calls it.
	if p.t.offer != "" && c.name == "read_file" {
		switch path := argPath(c.args); {
		case path == "" && !ended:
			return
		case filepath.Base(filepath.Dir(path)) == p.t.offer && slices.Contains([]string{notes.Tool + ".json", "instructions.md"}, filepath.Base(path)):
			c.ended = ended
			return
		}
	}
	// agy lets a call go ahead when its hook fails: a protected write that did not ask stops the turn, once shown.
	if u.Status == "completed" && !p.asked[u.ID] {
		var args map[string]any
		if json.Unmarshal(c.args, &args) == nil && agyGuarded(c.name, args, p.dir) {
			defer p.stray(antigravityStray)
		}
	}
	plan := planOf(c.args)
	if plan != "" && u.Status != "failed" {
		// The plan agy hands over: its member reads it as one, not as a file written out of the project.
		if ended {
			c.ended = true
			p.m.emit(p.t, Entry{Kind: KindPlan, At: stamp(p.m.opts.Now()), Text: cut(p.t.masker.Text(plan), MaxText)})
		}
		return
	}
	at := stamp(p.m.opts.Now())
	masker := &p.t.masker
	if !c.shown {
		c.shown = true
		p.m.emit(p.t, Entry{
			Kind:    KindTool,
			At:      at,
			ID:      u.ID,
			Name:    c.name,
			Summary: cut(masker.Text(firstLine(agySummary(c.args, u.Title, p.dir))), MaxSummary),
			Input:   cut(agyInput(c.args, masker), MaxInput),
		})
	}
	if !ended {
		return
	}
	c.ended = true
	// agy no longer waits for an answer about it.
	p.m.withdraw(p.t, func(a ask) bool { return a.call == u.ID })
	output, failed := agyOutput(u)
	if isEnvFile(argPath(c.args)) {
		if c.name == "read_file" && u.Status == "completed" {
			output = maskEnvRead(output, masker)
		} else {
			// agy's own words about the file: hidden the same, but not secrets to hide in the rest of the thread.
			output = maskEnvRead(output, &mask.Masker{})
		}
	}
	p.m.emit(p.t, Entry{Kind: KindToolResult, At: at, ID: u.ID, Output: cutMarked(masker.Text(output), MaxOutput), IsError: failed || u.Status == "failed"})
}

func (u agyUpdate) args() json.RawMessage {
	for _, raw := range []json.RawMessage{u.Args, u.Input} {
		if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '{' {
			return raw
		}
	}
	return nil
}

// Request is agy asking for a permission, or asking the member something.
func (p *antigravityTurn) Request(id json.RawMessage, method string, params json.RawMessage) bool {
	var a ask
	switch method {
	case "session/request_permission":
		a = p.permission(params)
	case "elicitation/create":
		a = elicitation(params)
	default:
		return false
	}
	a.rpc = append(json.RawMessage(nil), id...)
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	p.heard = p.heard || p.t.prompting
	if known := p.calls[a.call]; known != nil && a.input == nil {
		// A request may name its call without repeating what it does.
		a.input = known.args
	}
	if p.checking {
		p.stray(antigravityUnchecked)
	}
	if method == "session/request_permission" {
		p.asked[a.call] = true
	}
	switch {
	case (p.t.stopping || !p.t.prompting || p.loose != "") && method == "elicitation/create":
		p.client.Respond(a.rpc, map[string]string{"action": "cancel"})
	case p.t.stopping || !p.t.prompting || p.loose != "":
		refuseAsk(p.client, a)
	case a.questions == nil && method == "elicitation/create":
		p.client.Respond(a.rpc, map[string]string{"action": "decline"})
	case a.questions == nil && (a.allow == "" || a.tool == ""):
		// Nothing the member could answer lets it go ahead once.
		p.m.opts.Log("thread %s: a permission request with nothing to allow once", p.t.id)
		(antigravity{p.m}).answer(p.t, a, false, false)
	case p.ours(a):
		// The owner's switch and the room's answer stand in for this approval (decision 0113).
		p.client.Respond(a.rpc, selected(a.allow))
	default:
		if a.questions == nil {
			a.request = func(masker *mask.Masker) string { return agyRequest(a.input, a.title, masker) }
		}
		p.flush()
		a.id = newAskID()
		p.t.asks = append(p.t.asks, a)
		if len(p.t.asks) == 1 {
			p.m.showAsk(p.t)
		}
	}
	return true
}

// ours says whether a request is for one of the tools of the server the turn was given. agy names the server it
// runs: ours under any other name, as it would be renamed beside another of the same one, asks as any tool.
func (p *antigravityTurn) ours(a ask) bool {
	server, tool := agyServer(a.input)
	return p.tools != nil && a.tool == agyMcp && server == p.tools.name && slices.Contains(p.tools.tools(""), tool)
}

// agyMcp is the tool agy calls every MCP server's by.
const agyMcp = "call_mcp_tool"

// agyServer are the server and the tool of such a call.
func agyServer(args json.RawMessage) (server, tool string) {
	var call struct {
		Server string `json:"ServerName"`
		Tool   string `json:"ToolName"`
	}
	if json.Unmarshal(args, &call) != nil {
		return "", ""
	}
	return call.Server, call.Tool
}

// newAskID names a request in the thread: agy numbers its own from the start in each process.
func newAskID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func (p *antigravityTurn) permission(params json.RawMessage) ask {
	var v struct {
		Call    agyUpdate `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &v) != nil {
		return ask{}
	}
	a := ask{call: v.Call.ID, tool: v.Call.Name, title: v.Call.Title, input: v.Call.args()}
	if len(a.tool) > maxToolName {
		a.tool = ""
	}
	for _, option := range v.Options {
		switch {
		case option.Kind == "allow_once" && a.allow == "":
			a.allow = option.ID
		case option.Kind == "reject_once" && a.deny == "":
			a.deny = option.ID
		}
	}
	return a
}

// agyRequest is what a call asks for, whole: a command as it is when nothing else changes what it does, else its
// arguments.
func agyRequest(args json.RawMessage, title string, masker *mask.Masker) string {
	var fields map[string]any
	if json.Unmarshal(args, &fields) != nil || len(fields) == 0 {
		return title
	}
	command, plain := fields["CommandLine"].(string)
	for name := range fields {
		// How long agy waits for it, and its own words about it, change nothing of what it does.
		if name != "CommandLine" && name != "WaitMsBeforeAsync" && name != "toolSummary" && name != "toolAction" {
			plain = false
		}
	}
	if plain {
		return command
	}
	var out bytes.Buffer
	if json.Indent(&out, []byte(agyInput(args, masker)), "", "  ") != nil {
		return title
	}
	return out.String()
}

// agyInput is a call's arguments as compact JSON, masked: a .env file's content by its values.
func agyInput(args json.RawMessage, masker *mask.Masker) string {
	if isEnvFile(argPath(args)) {
		var fields map[string]any
		if json.Unmarshal(args, &fields) == nil {
			for name, value := range fields {
				if name != "Path" && name != "toolSummary" && name != "toolAction" {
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

// maskEnvValue masks every text in an argument, however deep: an edit may hold its pieces in a list.
func maskEnvValue(value any, masker *mask.Masker) any {
	switch v := value.(type) {
	case string:
		return masker.EnvFile(v)
	case []any:
		for i := range v {
			v[i] = maskEnvValue(v[i], masker)
		}
	case map[string]any:
		for name := range v {
			v[name] = maskEnvValue(v[name], masker)
		}
	}
	return value
}

var slashDrive = regexp.MustCompile(`^/[A-Za-z]:[/\\]`)

// agyPath is a path as agy writes it, which on Windows may start with a slash before its drive.
func agyPath(path string) string {
	if slashDrive.MatchString(path) {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}

func argPath(args json.RawMessage) string {
	var fields struct {
		Path string `json:"Path"`
	}
	_ = json.Unmarshal(args, &fields)
	return agyPath(fields.Path)
}

func isEnvFile(path string) bool {
	return path != "" && strings.HasPrefix(strings.ToLower(filepath.Base(path)), ".env")
}

var (
	readHeader = regexp.MustCompile(`^Showing lines [0-9]+-[0-9]+ of [0-9]+\r?$`)
	readNumber = regexp.MustCompile(`(?m)^([0-9]+): `)
)

// maskEnvRead masks a .env file as agy reads it: a header, then each line after its number.
func maskEnvRead(output string, masker *mask.Masker) string {
	header, rest, found := strings.Cut(output, "\n")
	if !found || !readHeader.MatchString(header) {
		header, rest = "", output
	} else {
		header += "\n"
	}
	// The masker reads a line's number before a tab, as Claude Code writes it.
	return header + masker.EnvFile(readNumber.ReplaceAllString(rest, "$1\t"))
}

// agySummary is a call in one line: the file it touches relative to the folder, a command's first line, else agy's own
// words.
func agySummary(args json.RawMessage, title, dir string) string {
	if path := argPath(args); path != "" {
		return relative(path, dir)
	}
	var fields struct {
		Command string `json:"CommandLine"`
		Summary string `json:"toolSummary"`
	}
	_ = json.Unmarshal(args, &fields)
	for _, text := range []string{fields.Command, fields.Summary} {
		if text != "" {
			return text
		}
	}
	return title
}

// planOf is the Markdown of a plan agy hands over for feedback, or "".
func planOf(args json.RawMessage) string {
	var fields struct {
		Content  string `json:"Content"`
		Artifact struct {
			RequestFeedback bool `json:"RequestFeedback"`
		} `json:"ArtifactMetadata"`
	}
	if json.Unmarshal(args, &fields) != nil || !fields.Artifact.RequestFeedback {
		return ""
	}
	return strings.TrimSpace(fields.Content)
}

// agyOutput is a finished call's text, and whether a command it ran failed.
func agyOutput(u agyUpdate) (string, bool) {
	var ran struct {
		Output string `json:"output"`
		Code   int    `json:"exit_code"`
	}
	_ = json.Unmarshal(u.Output, &ran)
	var parts []struct {
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	var texts []string
	if json.Unmarshal(u.Content, &parts) == nil {
		for _, part := range parts {
			if part.Content.Type == "text" {
				texts = append(texts, part.Content.Text)
			}
		}
	}
	text := strings.Join(texts, "\n")
	if text == "" {
		if json.Unmarshal(u.Output, &text) != nil {
			text = ran.Output
		}
	}
	return text, ran.Code != 0
}

// field is where an answer goes in agy's form: its choices' values, and the name its member's own words go under.
type field struct {
	name, words string
	values      []string
	multiple    bool
}

type agyChoice struct {
	Const string `json:"const"`
	Title string `json:"title"`
}

// elicitation reads agy's form into questions, none when a field is of a kind the card does not show.
func elicitation(params json.RawMessage) ask {
	var v struct {
		Call   string `json:"toolCallId"`
		Mode   string `json:"mode"`
		Schema struct {
			Properties json.RawMessage `json:"properties"`
		} `json:"requestedSchema"`
	}
	if json.Unmarshal(params, &v) != nil || v.Mode != "form" {
		return ask{}
	}
	names, properties := ordered(v.Schema.Properties)
	a := ask{call: v.Call}
	for _, name := range names {
		if base, ok := strings.CutSuffix(name, "_other"); ok && properties[base] != nil {
			continue
		}
		var property struct {
			Type    string          `json:"type"`
			Title   string          `json:"title"`
			Choices []agyChoice     `json:"oneOf"`
			Enum    json.RawMessage `json:"enum"`
			Items   struct {
				Choices []agyChoice `json:"anyOf"`
			} `json:"items"`
		}
		if json.Unmarshal(properties[name], &property) != nil {
			return ask{}
		}
		f := field{name: name, words: name + "_other", multiple: property.Type == "array"}
		choices := property.Choices
		if f.multiple {
			choices = property.Items.Choices
		}
		switch {
		case property.Type != "string" && property.Type != "array", strings.TrimSpace(property.Title) == "":
			return ask{}
		case property.Enum != nil:
			// Choices without titles: free words would not be one of them.
			return ask{}
		case len(choices) == 0 && property.Type == "string":
			// A free answer, in the member's own words.
			f.words = name
		case len(choices) == 0, len(choices) > MaxOptions, properties[f.words] == nil:
			// The card always lets its member write their own words: agy must have a place for them.
			return ask{}
		}
		question := Question{Question: property.Title, Multiple: f.multiple, Options: []Option{}}
		for _, choice := range choices {
			if strings.TrimSpace(choice.Title) == "" {
				return ask{}
			}
			f.values = append(f.values, choice.Const)
			question.Options = append(question.Options, Option{Label: choice.Title})
		}
		a.questions = append(a.questions, question)
		a.fields = append(a.fields, f)
	}
	if len(a.questions) > MaxQuestions {
		return ask{}
	}
	return a
}

// ordered reads a JSON object with its names in the order they were written: the order of the questions.
func ordered(raw json.RawMessage) ([]string, map[string]json.RawMessage) {
	values := map[string]json.RawMessage{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, values
	}
	var names []string
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || decoder.Decode(&value) != nil {
			return nil, values
		}
		if values[name] == nil {
			names = append(names, name)
		}
		values[name] = value
	}
	return names, values
}
