package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Grok Build (MIM-114, decision 0108), driven through the ACP server of the member's own `grok`: one `grok agent stdio`
// process per turn. A member's Grok may approve by itself (Auto, always-approve, saved rules): the process is given a
// plugin of `mima`'s own whose hook asks before each call (grok_gate.go). That the hook runs is checked before each
// prompt, and a call that should have asked and did not stops the turn. `mima` never passes a flag or a setting that
// turns approvals off.

const (
	grokMissing   = "Grok Build is not installed on this machine"
	grokSignedOut = "Grok Build is not signed in on this machine. Run `grok login` there, then send your message again."
	grokSilent    = "Grok Build did not answer"
	grokNoResult  = "Grok Build ended without a result"
	grokProtocol  = "This version of Grok Build speaks another protocol than this mima"
	grokNoMode    = "Grok Build has no such permission mode"
	grokNoModel   = "Grok Build did not take this model"
	grokGone      = "Grok Build no longer has this conversation on this machine. Start a new thread."
	grokSlash     = "Mimamori doesn't run Grok Build's slash commands. Write your message without the leading /."
	grokBlocked   = "A hook of this machine's Grok Build blocked the message"
	grokCancelled = "Grok Build stopped the turn by itself. Send your message again to go on."
	grokLoose     = "Grok Build did not ask before acting, so the turn was stopped. Check that your Grok Build and mima are up to date, and that no hook setting of yours turns plugins off."
)

var grokModes = []string{"ask", "accept-edits", "plan", "accept-all"}

type grok struct{ m *Manager }

func (d grok) noResult() string { return grokNoResult }

// mode changes the waiting messages' only: the running process keeps the gate it started with.
func (d grok) mode(t *thread, mode string) { antigravity(d).mode(t, mode) }

// interrupt, answer and reply are ACP's, as Antigravity's. Grok asks no question `mima` can relay.
func (d grok) interrupt(t *thread) { antigravity(d).interrupt(t) }

func (d grok) answer(t *thread, a ask, approve, always bool) string {
	if !approve {
		// Grok ends the turn it is refused in as cancelled (turn).
		t.denied = true
	}
	return antigravity(d).answer(t, a, approve, always)
}

func (d grok) reply(*thread, ask, []Reply, []string) bool { return false }

// FindGrok is the member's own `grok`.
func FindGrok(home string) (string, error) {
	candidates := []string{filepath.Join(home, ".grok", "bin", "grok")}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin/grok", "/usr/local/bin/grok")
	}
	return findProgram("grok", candidates...)
}

// grokEnv is the environment of a `grok` that `mima` starts: the machine's, never updating itself, and no gate but the
// turn's.
func grokEnv(more ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(name) {
		case GrokGateEnv, ThreadEnv, "GROK_DISABLE_AUTOUPDATER":
			return true
		}
		return false
	})
	return append(append(env, "GROK_DISABLE_AUTOUPDATER=1"), more...)
}

const grokPluginName = "mimamori-gate-"

// gateLock guards the folders below: two first turns at once would each make one, or read the other's half-written file.
var gateLock sync.Mutex

// gateDir is the folder of own whose name starts with prefix, else a new one under a name no one can guess: a loaded
// session keeps the folders it was created with. Called with gateLock held.
func gateDir(own, prefix string) string {
	entries, _ := os.ReadDir(own)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			return filepath.Join(own, e.Name())
		}
	}
	return filepath.Join(own, prefix+newAskID()[:16])
}

// grokPlugin writes the plugin that holds the gate. Its folder is made once per machine under a name no one can guess:
// a loaded session keeps the plugin folders it was created with.
func grokPlugin(home string) (string, error) {
	gateLock.Lock()
	defer gateLock.Unlock()
	dir := gateDir(filepath.Join(credentials.Dir(home), "agents", "grok"), grokPluginName)
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	manifest, _ := json.Marshal(map[string]string{"name": filepath.Base(dir), "version": "1.0.0"})
	hook := []any{map[string]any{"hooks": []any{map[string]any{
		"type": "command", "command": program, "args": []string{"grok-gate"}, "timeout": 20, "failClosed": true,
	}}}}
	hooks, err := json.Marshal(map[string]any{"hooks": map[string]any{"PreToolUse": hook, "UserPromptSubmit": hook}})
	if err != nil {
		return "", err
	}
	if err := writeWhole(filepath.Join(dir, ".claude-plugin", "plugin.json"), manifest); err != nil {
		return "", err
	}
	return dir, writeWhole(filepath.Join(dir, "hooks", "hooks.json"), hooks)
}

// writeWhole writes a file of mima's own that a `grok` may be reading: only when it differs, and whole or not at all.
func writeWhole(path string, content []byte) error {
	if now, err := os.ReadFile(path); err == nil && bytes.Equal(now, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".writing-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, written := temp.Write(content)
	if err := errors.Join(written, temp.Close()); err != nil {
		return err
	}
	// Windows refuses to replace a file another process has open: it is read in an instant.
	for range 20 {
		if err = os.Rename(temp.Name(), path); err == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

func (d grok) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	path, err := m.opts.Grok()
	if err != nil {
		return StatusFailed, grokMissing
	}
	if !oneOf(msg.mode, grokModes) {
		return StatusFailed, grokNoMode
	}
	// Grok runs such a message as a command of its own, one of which turns approvals off.
	if strings.HasPrefix(strings.TrimSpace(msg.text), "/") {
		return StatusFailed, grokSlash
	}
	images, err := m.download(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	plugin, err := grokPlugin(m.opts.Home)
	if err != nil {
		m.opts.Log("thread %s: the Grok plugin was not written: %v", t.id, pathless.Bare(err))
		return StatusFailed, grokLoose
	}
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	word := hex.EncodeToString(raw[:])
	gate, _ := json.Marshal(grokGate{Mode: msg.mode, Word: word, Closed: m.closure(t, dir)})

	cmd := exec.Command(path, "agent", "--no-leader", "--plugin-dir", plugin, "stdio")
	cmd.Dir, cmd.Env = dir, grokEnv(GrokGateEnv+"="+string(gate), ThreadEnv+"="+t.id)
	play := &grokTurn{m: m, t: t, dir: dir, mode: msg.mode, model: msg.model, word: word, calls: map[string]*grokCall{}}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "Grok Build", func() {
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
				_, _ = io.Copy(io.Discard, out)
				return
			}
		}
	}()

	end, failed := play.converse(msg, images)

	m.mu.Lock()
	play.flush()
	t.prompting = false
	stopping := t.stopping || m.closing
	loose, denied := play.loose, t.denied
	m.mu.Unlock()
	if stopping || loose {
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
	if m.opts.Flush != nil {
		time.AfterFunc(m.opts.FlushAfter, m.opts.Flush)
	}

	if loose {
		return StatusFailed, grokLoose
	}
	if stopping {
		return StatusStopped, ""
	}
	if errors.Is(failed, errOutruled) {
		return statusOutruled, ""
	}
	if failed != nil {
		var refusal *acp.Error
		var shown shownError
		switch {
		case errors.As(failed, &shown):
			return StatusFailed, shown.Error()
		case errors.As(failed, &refusal) && refusal.Code == acp.AuthRequired:
			return StatusFailed, grokSignedOut
		case errors.Is(failed, acp.ErrClosed) && ended != nil:
			return StatusFailed, exitFailure("grok", ended)
		case errors.Is(failed, acp.ErrClosed):
			return StatusFailed, grokNoResult
		case errors.Is(failed, context.DeadlineExceeded):
			return StatusFailed, grokSilent
		case errors.As(failed, &refusal):
			if grokLimited(refusal) {
				m.hitLimit(t, time.Time{})
			}
			return StatusFailed, cut(t.masker.Text(refusal.Error()), MaxTurnError)
		}
		return StatusFailed, failed.Error()
	}
	switch {
	case end.Meta.Category == grokHookDenied:
		return StatusFailed, grokBlocked
	// Grok ends a turn it was denied in as cancelled: a member's own stop was answered above.
	case end.Reason == "end_turn" || (end.Reason == "cancelled" && denied):
		return StatusDone, ""
	case end.Reason == "cancelled":
		return StatusFailed, grokCancelled
	}
	return StatusFailed, "Grok Build stopped: " + end.Reason
}

// grokLimited says Grok refused a prompt because its plan's usage limit is reached. Seen in what grok 2.0.25 recorded:
// nothing there says when it resets, and the rest of the data names an account, so only the field's presence is read.
func grokLimited(refusal *acp.Error) bool {
	var data struct {
		Limit json.RawMessage `json:"limitHit"`
	}
	return json.Unmarshal(refusal.Data, &data) == nil && len(data.Limit) > 0 && string(data.Limit) != "null"
}

const grokHookDenied = "HookDenied"

// grokEnd is how Grok answers a prompt.
type grokEnd struct {
	Reason string `json:"stopReason"`
	Meta   struct {
		Category string `json:"cancellationCategory"`
		Context  struct {
			Reason string `json:"reason"`
		} `json:"cancellationContext"`
	} `json:"_meta"`
}

// grokTurn reads one turn's updates into entries, and holds what Grok asks for the member.
type grokTurn struct {
	m       *Manager
	t       *thread
	client  *acp.Client
	dir     string
	mode    string
	model   string
	word    string
	session string
	// text is the reply being written: an entry once something else comes.
	text  strings.Builder
	calls map[string]*grokCall
	// checking: the prompt that checks the gate is out. loose: Grok did something it had to ask for without asking.
	checking, loose bool
}

type grokCall struct {
	name  string
	input map[string]any
	// shown: its tool entry is out; ended: its result is; asked: its permission was asked for.
	shown, ended, asked bool
}

type grokBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

// converse opens the session, checks the gate and plays the prompt. It returns how Grok ended it.
func (p *grokTurn) converse(msg message, images [][]byte) (grokEnd, error) {
	ctx := context.Background()
	var end grokEnd
	var hello struct {
		Protocol int `json:"protocolVersion"`
	}
	err := setupCall(ctx, p.client, "initialize", map[string]any{
		"protocolVersion": acp.Version,
		// No file system and no terminal of ours: Grok uses its own, under its own gate.
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]string{"name": "mimamori", "version": "1"},
	}, &hello)
	if err != nil {
		return end, err
	}
	if hello.Protocol != acp.Version {
		return end, shownError(grokProtocol)
	}
	p.m.mu.Lock()
	session := p.t.state.Session
	p.m.mu.Unlock()
	fresh := session == ""
	if fresh {
		var opened struct {
			ID string `json:"sessionId"`
		}
		if err := setupCall(ctx, p.client, "session/new", map[string]any{"cwd": p.dir, "mcpServers": []any{}}, &opened); err != nil {
			return end, err
		}
		if opened.ID == "" {
			return end, shownError(grokNoResult)
		}
		session = opened.ID
	} else if err := setupCall(ctx, p.client, "session/resume", map[string]any{"sessionId": session, "cwd": p.dir, "mcpServers": []any{}}, nil); err != nil {
		var refusal *acp.Error
		if errors.As(err, &refusal) && refusal.Code != acp.AuthRequired {
			return end, shownError(grokGone)
		}
		return end, err
	}
	if msg.model != "default" {
		var said struct {
			Options []struct {
				ID    string `json:"id"`
				Value string `json:"currentValue"`
			} `json:"configOptions"`
		}
		if err := setupCall(ctx, p.client, "session/set_config_option",
			map[string]string{"sessionId": session, "configId": "model", "value": msg.model}, &said); err != nil {
			return end, err
		}
		taken := ""
		for _, o := range said.Options {
			if o.ID == "model" {
				taken = o.Value
			}
		}
		if taken != msg.model {
			return end, shownError(grokNoModel)
		}
	}
	if err := p.check(ctx, session); err != nil {
		return end, err
	}
	var prompt []grokBlock
	for i, image := range images {
		prompt = append(prompt, grokBlock{Type: "image", MimeType: msg.images[i].Type, Data: image})
	}
	if text := p.m.told(p.t.id, msg).text; text != "" {
		prompt = append(prompt, grokBlock{Type: "text", Text: text})
	}
	p.m.mu.Lock()
	if p.t.stopping || p.m.closing {
		p.m.mu.Unlock()
		end.Reason = "cancelled"
		return end, nil
	}
	if p.t.outruled(msg.mode) {
		p.m.mu.Unlock()
		return end, errOutruled
	}
	p.t.prompting = true
	p.m.prompted(p.t)
	p.session = session
	if fresh {
		p.t.state.Session = session
		p.m.save(p.t)
	}
	p.m.mu.Unlock()
	err = p.client.Call(ctx, "session/prompt", map[string]any{"sessionId": session, "prompt": prompt}, &end)
	return end, err
}

// check sends a prompt that the gate stops before a model is called, and reads that it was the gate that stopped it.
// A Grok whose gate does not run would answer it instead: the turn then ends before the member's message is sent.
func (p *grokTurn) check(ctx context.Context, session string) error {
	p.m.mu.Lock()
	p.checking = true
	p.m.mu.Unlock()
	var end grokEnd
	err := setupCall(ctx, p.client, "session/prompt", map[string]any{"sessionId": session, "prompt": []grokBlock{{
		Type: "text", Text: grokCheck + p.word + ". Do nothing: answer OK and use no tool.",
	}}}, &end)
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	p.checking = false
	switch {
	case p.loose:
		return shownError(grokLoose)
	case err != nil:
		return err
	case end.Reason != "cancelled" || end.Meta.Category != grokHookDenied || end.Meta.Context.Reason != "mimamori:"+p.word:
		p.m.opts.Log("thread %s: the Grok gate did not run", p.t.id)
		p.loose = true
		return shownError(grokLoose)
	}
	return nil
}

type grokUpdate struct {
	Kind    string          `json:"sessionUpdate"`
	Content json.RawMessage `json:"content"`
	ID      string          `json:"toolCallId"`
	Input   map[string]any  `json:"rawInput"`
	Output  struct {
		Type   string          `json:"type"`
		Shown  string          `json:"output_for_prompt"`
		Exit   *int            `json:"exit_code"`
		Words  json.RawMessage `json:"content"`
		Edited struct {
			Said string `json:"tool_output_for_prompt"`
		} `json:"EditsApplied"`
	} `json:"rawOutput"`
	Status string   `json:"status"`
	Meta   grokMeta `json:"_meta"`
}

type grokMeta struct {
	Tool struct {
		Name string `json:"name"`
	} `json:"x.ai/tool"`
}

func (p *grokTurn) Notification(method string, params json.RawMessage) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	var v struct {
		Session string     `json:"sessionId"`
		Update  grokUpdate `json:"update"`
	}
	if method != "session/update" || (!p.t.prompting && !p.checking) || p.loose || json.Unmarshal(params, &v) != nil {
		return
	}
	u := v.Update
	if p.checking {
		// The gate stops the check before anything: a word or a call means it did not.
		if u.Kind == "agent_message_chunk" || u.Kind == "tool_call" || u.Kind == "tool_call_update" {
			p.stray("the check reached the model")
		}
		return
	}
	switch u.Kind {
	case "agent_message_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		// A subagent's words come under its own session, and are not the reply.
		if v.Session != p.session || json.Unmarshal(u.Content, &content) != nil || content.Type != "text" {
			return
		}
		p.text.WriteString(content.Text)
	case "tool_call", "tool_call_update":
		p.tool(u)
	}
}

// flush emits the reply written so far. Called with the lock held.
func (p *grokTurn) flush() {
	text := strings.Trim(p.text.String(), "\r\n")
	p.text.Reset()
	if strings.TrimSpace(text) == "" {
		return
	}
	model := p.model
	if model == "default" {
		model = ""
	}
	p.m.emit(p.t, Entry{Kind: KindText, At: stamp(p.m.opts.Now()), Text: cut(p.t.masker.Text(text), MaxText), Model: model})
}

// call is what is known of one call, its input added to as updates tell it. Called with the lock held.
func (p *grokTurn) call(id, name string, input map[string]any) *grokCall {
	c := p.calls[id]
	if c == nil {
		c = &grokCall{input: map[string]any{}}
		p.calls[id] = c
	}
	for field, value := range input {
		if field != "variant" {
			c.input[field] = value
		}
	}
	// An MCP tool is called through one tool of Grok's: its own name says more.
	if mcp, ok := input["tool_name"].(string); ok && mcp != "" {
		c.name = mcp
	}
	if c.name == "" {
		c.name = name
	}
	return c
}

// tool reads a call's update into its entries: the call once, its result once. Called with the lock held.
func (p *grokTurn) tool(u grokUpdate) {
	if u.ID == "" || len(u.ID) > maxToolID {
		return
	}
	c := p.call(u.ID, u.Meta.Tool.Name, u.Input)
	if c.ended || c.name == "" || len(c.name) > maxToolName {
		return
	}
	ended := u.Status == "completed" || u.Status == "failed"
	if len(c.input) == 0 && !ended {
		return
	}
	p.flush()
	at := stamp(p.m.opts.Now())
	masker := &p.t.masker
	if !c.shown {
		c.shown = true
		p.m.emit(p.t, Entry{
			Kind:    KindTool,
			At:      at,
			ID:      u.ID,
			Name:    c.name,
			Summary: cut(masker.Text(firstLine(grokSummary(c.name, c.input, p.dir))), MaxSummary),
			Input:   cut(grokInput(c.input, masker), MaxInput),
		})
	}
	if !ended {
		return
	}
	c.ended = true
	// Grok no longer waits for an answer about it.
	p.m.withdraw(p.t, func(a ask) bool { return a.call == u.ID })
	output := grokOutput(u)
	if c.name == "read_file" && grokTouchesEnv(c.input) {
		output = masker.EnvFile(grokReadNumber.ReplaceAllString(output, "$1\t"))
	}
	failed := u.Status == "failed" || (u.Output.Exit != nil && *u.Output.Exit != 0)
	p.m.emit(p.t, Entry{Kind: KindToolResult, At: at, ID: u.ID, Output: cutMarked(masker.Text(output), MaxOutput), IsError: failed})
	if u.Status == "completed" && p.mode != "accept-all" && !slices.Contains(grokFree, c.name) && (p.mode == "plan" || !c.asked) {
		p.stray("a " + c.name + " call ran without asking")
	}
}

var grokReadNumber = regexp.MustCompile(`(?m)^([0-9]+)→`)

// grokOutput is what a call answered: a command's output, else the words of its content, else what Grok tells its model.
func grokOutput(u grokUpdate) string {
	if u.Output.Type == "Bash" && u.Output.Shown != "" {
		return u.Output.Shown
	}
	var blocks []struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	var parts []string
	if json.Unmarshal(u.Content, &blocks) == nil {
		for _, block := range blocks {
			if block.Content.Text != "" {
				parts = append(parts, block.Content.Text)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	var words string
	if json.Unmarshal(u.Output.Words, &words) == nil && words != "" {
		return words
	}
	return u.Output.Edited.Said
}

// stray ends a turn that did not keep to the rules. Called with the lock held.
func (p *grokTurn) stray(why string) {
	p.loose = true
	p.m.opts.Log("thread %s: %s", p.t.id, why)
	p.m.withdraw(p.t, func(ask) bool { return true })
	p.client.Close()
}

var grokFileFields = []string{"file_path", "path", "target_file"}

// grokFiles are the files a call names.
func grokFiles(input map[string]any) []string {
	var files []string
	for _, field := range grokFileFields {
		if path, ok := input[field].(string); ok && path != "" && !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	return files
}

func grokTouchesEnv(input map[string]any) bool {
	return slices.ContainsFunc(grokFiles(input), isEnvFile)
}

// grokSummary is a call in one line: a command's first line, the files it touches relative to the folder, what it looks
// for.
func grokSummary(name string, input map[string]any, dir string) string {
	if command, ok := input["command"].(string); ok && command != "" {
		return command
	}
	if files := grokFiles(input); len(files) > 0 {
		for i, file := range files {
			if filepath.IsAbs(file) {
				files[i] = relative(file, dir)
			}
		}
		return strings.Join(files, ", ")
	}
	for _, field := range []string{"url", "pattern", "query", "description"} {
		if text, ok := input[field].(string); ok && text != "" {
			return text
		}
	}
	return name
}

// grokMasked is a call's input with a .env file's content masked by its values.
func grokMasked(input map[string]any, masker *mask.Masker) map[string]any {
	if !grokTouchesEnv(input) {
		return input
	}
	hidden := map[string]any{}
	for name, value := range input {
		if slices.Contains(grokFileFields, name) {
			hidden[name] = value
			continue
		}
		// The masker changes a list in place: the call's own input stays as it is.
		var copied any
		raw, _ := json.Marshal(value)
		_ = json.Unmarshal(raw, &copied)
		hidden[name] = maskEnvValue(copied, masker)
	}
	return hidden
}

// grokInput is a call's input as compact JSON, masked.
func grokInput(input map[string]any, masker *mask.Masker) string {
	raw, err := json.Marshal(grokMasked(input, masker))
	if err != nil {
		return "{}"
	}
	return masker.Text(string(raw))
}

// grokRequest is what a call asks for, whole: a command as it is when nothing else changes what it does, else its
// arguments.
func grokRequest(input map[string]any, title string, masker *mask.Masker) string {
	if len(input) == 0 {
		return title
	}
	command, plain := input["command"].(string)
	for name, value := range input {
		// Grok's own words about the call, and a background that is off, change nothing of what it does.
		if name != "command" && name != "description" && (name != "is_background" || value != false) {
			plain = false
		}
	}
	if plain {
		return masker.Text(command)
	}
	var out bytes.Buffer
	if json.Indent(&out, []byte(grokInput(input, masker)), "", "  ") != nil {
		return title
	}
	return out.String()
}

// agentOwn are the folders and files that decide how an agent, or git, runs: a change there is asked for even where
// edits are accepted (Grok, OpenCode, Pi and Antigravity). agy reads `.agents` by the three names after it too.
var agentOwn = []string{".git", ".grok", ".claude", ".cursor", ".agents", ".codex", ".mcp.json", ".opencode",
	"opencode.json", "opencode.jsonc", ".pi", ".agent", "_agents", "_agent"}

// inProject says whether an edit of these files stays in the thread's folder and out of the folders above, both by the
// name it was given and by where that really goes.
func inProject(files []string, dir string) bool {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || len(files) == 0 {
		return false
	}
	for _, file := range files {
		// A ".." after a link does not lead where the text says.
		if slices.Contains(strings.Split(filepath.ToSlash(file), "/"), "..") {
			return false
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file)
		}
		// As named: one of those folders may itself be a link.
		if _, ok := ordinary(file, dir); !ok {
			if _, ok := ordinary(file, root); !ok {
				return false
			}
		}
		real, ok := goesTo(file)
		if !ok {
			return false
		}
		within, ok := ordinary(real, root)
		if !ok || !unlinked(root, within) {
			return false
		}
	}
	return true
}

// goesTo is where file really goes, its links followed. A file not yet written has none to follow: its folder's are.
func goesTo(file string) (string, bool) {
	rest := ""
	for {
		real, err := filepath.EvalSymlinks(file)
		if err == nil {
			return filepath.Join(real, rest), true
		}
		parent := filepath.Dir(file)
		if !errors.Is(err, os.ErrNotExist) || parent == file {
			return "", false
		}
		file, rest = parent, filepath.Join(filepath.Base(file), rest)
	}
}

// guarded says whether a write of file may land in one of agentOwn: by its name, by where it really goes, or through a
// link or a junction that hides where. A file in the thread's folder must be ordinary (inProject); one elsewhere must
// name none of them and go through no link. Antigravity's gate asks about these, and leaves the rest to agy.
func guarded(file, dir string) bool {
	if inProject([]string{file}, dir) {
		return false
	}
	named := strings.Split(filepath.ToSlash(file), "/")
	if !filepath.IsAbs(file) || slices.Contains(named, "..") {
		return true
	}
	under := func(root string) bool {
		within, err := filepath.Rel(root, file)
		return err == nil && filepath.IsLocal(within)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || under(dir) || under(root) {
		return true
	}
	real, ok := goesTo(file)
	if !ok || slices.ContainsFunc(named, owns) || slices.ContainsFunc(strings.Split(filepath.ToSlash(real), "/"), owns) {
		return true
	}
	top := filepath.VolumeName(real) + string(filepath.Separator)
	within, err := filepath.Rel(top, real)
	return err != nil || !unlinked(top, within)
}

// owns says whether a part of a path is one of agentOwn. Windows reads a name with a trailing dot or space, or followed
// by a stream's name, as the name itself.
func owns(part string) bool {
	name, _, _ := strings.Cut(strings.ToLower(part), ":")
	return slices.Contains(agentOwn, strings.TrimRight(name, ". "))
}

// ordinary is the file's place under root, and whether it is one and in none of agentOwn.
func ordinary(file, root string) (string, bool) {
	within, err := filepath.Rel(root, file)
	if err != nil || !filepath.IsLocal(within) {
		return "", false
	}
	if slices.ContainsFunc(strings.Split(filepath.ToSlash(within), "/"), owns) {
		return "", false
	}
	return within, true
}

// unlinked says whether no link is left on the way to a resolved file. EvalSymlinks does not follow a Windows junction,
// and takes a link whose target is missing for a file not written yet: a write through either may land anywhere.
func unlinked(root, within string) bool {
	path := root
	for _, part := range strings.Split(within, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false
		}
	}
	return true
}

// Request is Grok asking for a permission.
func (p *grokTurn) Request(id json.RawMessage, method string, params json.RawMessage) bool {
	if method != "session/request_permission" {
		return false
	}
	var v struct {
		Call struct {
			ID    string         `json:"toolCallId"`
			Title string         `json:"title"`
			Kind  string         `json:"kind"`
			Input map[string]any `json:"rawInput"`
			Meta  grokMeta       `json:"_meta"`
		} `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	_ = json.Unmarshal(params, &v)
	// What follows the dash says which hook asked.
	title, _, _ := strings.Cut(v.Call.Title, " — hook '")
	a := ask{call: v.Call.ID, title: title, rpc: append(json.RawMessage(nil), id...)}
	for _, option := range v.Options {
		switch {
		case option.Kind == "allow_once" && a.allow == "":
			a.allow = option.ID
		case option.Kind == "reject_once" && a.deny == "":
			a.deny = option.ID
		}
	}
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if p.checking {
		refuseAsk(p.client, a)
		p.stray("the check reached the model")
		return true
	}
	if p.t.stopping || !p.t.prompting || p.loose {
		refuseAsk(p.client, a)
		return true
	}
	var c *grokCall
	if a.call != "" && len(a.call) <= maxToolID {
		c = p.call(a.call, v.Call.Meta.Tool.Name, v.Call.Input)
		c.asked = true
		a.tool = c.name
	}
	if p.mode == "plan" || c == nil || a.allow == "" || a.tool == "" || len(a.tool) > maxToolName {
		// Nothing the member could answer lets it go ahead once.
		p.m.opts.Log("thread %s: a permission request refused", p.t.id)
		(grok{p.m}).answer(p.t, a, false, false)
		return true
	}
	edit := (v.Call.Kind == "edit" || v.Call.Kind == "delete") && inProject(grokFiles(v.Call.Input), p.dir)
	if p.mode == "accept-all" || (p.mode == "accept-edits" && edit) {
		p.client.Respond(a.rpc, selected(a.allow))
		return true
	}
	// The line in the thread comes before what it asks for.
	p.tool(grokUpdate{ID: a.call})
	input := c.input
	a.request = func(masker *mask.Masker) string { return grokRequest(input, a.title, masker) }
	p.flush()
	a.id = newAskID()
	p.t.asks = append(p.t.asks, a)
	if len(p.t.asks) == 1 {
		p.m.showAsk(p.t)
	}
	return true
}

var grokListed = regexp.MustCompile(`(?m)^\s*[*-] (\S+?)(?: \(default\))?\s*$`)

// grokModels reads `grok models`: its default first, then the others, 20 at most.
func grokModels(out string) []AgentModel {
	_, listed, found := strings.Cut(out, "Available models:")
	models := []AgentModel{}
	if !found {
		return models
	}
	for _, line := range strings.Split(strings.ReplaceAll(listed, "\r", ""), "\n") {
		found := grokListed.FindStringSubmatch(line)
		if found == nil || !ValidModel(found[1]) || len(models) == MaxAgentModels {
			continue
		}
		model := AgentModel{ID: found[1], Name: cut(found[1], maxModelName)}
		if strings.Contains(line, "(default)") {
			models = append([]AgentModel{model}, models...)
		} else {
			models = append(models, model)
		}
	}
	return models
}

// probeGrok asks `grok` for its version and its models: no session is opened, no model called, and the file of its
// sign-in is never read. What it says of the member's account is never kept.
func probeGrok(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentGrok, Models: []AgentModel{}}
	path, err := find()
	if err != nil {
		return agent
	}
	agent.Installed, agent.unsaid = true, true
	// A folder of its own: no project of the member's is opened.
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return agent
	}
	says := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir, cmd.Env = dir, grokEnv()
		cmd.WaitDelay = time.Second
		asAgent(cmd)
		return cmd.Output()
	}
	if out, err := says("--version"); err == nil {
		// As in `grok 2.0.25 (d45bc0d81417, public 1.0.116) [unified]`.
		if words := strings.Fields(string(out)); len(words) > 1 {
			agent.Version = version(words[1])
		}
	}
	if out, err := says("models"); err == nil {
		signedIn := !strings.Contains(string(out), "You are not authenticated")
		agent.SignedIn, agent.unsaid = &signedIn, false
		if signedIn {
			agent.Models = grokModels(string(out))
		}
	}
	return agent
}
