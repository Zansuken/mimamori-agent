package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// OpenCode (MIM-114, decision 0107), driven through the ACP server of the member's own `opencode`: one `opencode acp`
// process per turn. OpenCode allows nearly everything by itself: the process is given an agent of `mima`'s own, whose
// rules ask (opencode_rules.go), and a plugin that closes what rules can't (opencode_gate.mjs). Both are checked before
// each prompt, and a turn that would not be held does not run.

//go:embed opencode_gate.mjs
var openCodeGate []byte

// openCodePlan tells the model what its agent can't do in Plan: OpenCode's own plan mode says it, an agent of `mima`'s
// does not, and a model left to find out looks for a way again and again.
const openCodePlan = "You are in Plan mode: you can read and search, not change files or run commands, and no tool " +
	"here will. Do not look for another way. Answer with what you would do, or say what you could not do.\n"

const (
	openCodeMissing   = "OpenCode is not installed on this machine"
	openCodeSignedOut = "OpenCode is not signed in on this machine. Run `opencode auth login` there, then send your message again."
	openCodeSilent    = "OpenCode did not answer"
	openCodeSlow      = "OpenCode did not answer in time. Its first start installs packages: check that this machine can reach npm, then send your message again."
	openCodeNoResult  = "OpenCode ended without a result"
	openCodeProtocol  = "This version of OpenCode speaks another protocol than this mima"
	openCodeNoMode    = "OpenCode has no such permission mode"
	openCodeGone      = "OpenCode no longer has this conversation on this machine. Start a new thread."
	openCodeSlash     = "Mimamori doesn't run OpenCode's slash commands. Write your message without the leading /."
	openCodeLoose     = "OpenCode did not keep to Mimamori's permission settings, so the turn was stopped. Check that your OpenCode and mima are up to date."
	openCodeUnread    = "OpenCode can't read its settings on this machine, so the turn was not run. Run `opencode debug config` there to see why, then send your message again."
)

// openCodeRefused is how OpenCode begins when it refuses a settings file. What follows quotes the file, keys and all:
// none of it is kept.
var openCodeRefused = regexp.MustCompile(`(?m)^Error: (?:Config file at .* is not valid JSON|Configuration is invalid)`)

// refusedSettings says whether that is why a command of OpenCode failed.
func refusedSettings(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && openCodeRefused.Match(ansiCodes.ReplaceAll(exit.Stderr, nil))
}

type openCode struct{ m *Manager }

func (d openCode) noResult() string { return openCodeNoResult }

// mode changes the waiting messages' only: the running process keeps the rules it started with.
func (d openCode) mode(t *thread, mode string) {
	antigravity(d).mode(t, mode)
}

// interrupt, answer and reply are ACP's, as Antigravity's. OpenCode asks no question `mima` can relay.
func (d openCode) interrupt(t *thread) { antigravity(d).interrupt(t) }

func (d openCode) answer(t *thread, a ask, approve, always bool) string {
	return antigravity(d).answer(t, a, approve, always)
}

func (d openCode) reply(*thread, ask, []Reply, []string) bool { return false }

// FindOpenCode is the member's own `opencode`. On Windows npm leaves a script beside the program: the program is run.
func FindOpenCode(home string) (string, error) {
	candidates := []string{filepath.Join(home, ".opencode", "bin", "opencode")}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin/opencode", "/usr/local/bin/opencode")
	} else {
		candidates = append(candidates, filepath.Join(home, "AppData", "Roaming", "npm", "opencode"))
	}
	path, err := findProgram("opencode", candidates...)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		installed := []string{"opencode-ai"}
		if script, err := os.ReadFile(path); err == nil && bytes.Contains(script, []byte("@opencode")) {
			// Version 2 is another package. Both may be there: the script says which one it runs.
			installed = []string{"@opencode", "cli"}
		}
		program := filepath.Join(slices.Concat([]string{filepath.Dir(path), "node_modules"}, installed, []string{"bin", "opencode.exe"})...)
		if info, err := os.Stat(program); err == nil && !info.IsDir() {
			return program, nil
		}
	}
	return path, nil
}

// openCodeEnv is the environment of an `opencode` that `mima` starts: the machine's, without what would leave its plugin
// or its settings out, and never updating itself.
func openCodeEnv(more ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(name) {
		case "OPENCODE_PURE", "OPENCODE_DISABLE_PROJECT_CONFIG", "MIMA_OPENCODE_GATE":
			return true
		case "OPENCODE_CONFIG_CONTENT":
			return slices.ContainsFunc(more, func(v string) bool { return strings.HasPrefix(v, "OPENCODE_CONFIG_CONTENT=") })
		}
		return false
	})
	return append(append(env, "OPENCODE_DISABLE_PROJECT_CONFIG=1", "OPENCODE_DISABLE_AUTOUPDATE=1"), more...)
}

// openCodeSays runs a command of OpenCode that answers and ends.
func openCodeSays(ctx context.Context, path, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = time.Second
	asAgent(cmd)
	return cmd.Output()
}

var (
	ansiCodes   = regexp.MustCompile("\x1b\\[[0-9;]*m")
	authCounted = regexp.MustCompile(`([0-9]+) (?:credentials?|environment variables?)\b`)
)

// openCodeNamed is how 2.x writes its version, "opencode v2.7.0", where 1.x writes "1.19.6".
var openCodeNamed = regexp.MustCompile(`^opencode v?([0-9]\S*)$`)

// openCodeVersion is the program's version, nil when it does not say. It is asked before any other command: some of
// 2.x's start a server that stays.
func openCodeVersion(ctx context.Context, path, dir string) *string {
	out, err := openCodeSays(ctx, path, dir, openCodeEnv(), "--version")
	if err != nil {
		return nil
	}
	said := strings.TrimSpace(ansiCodes.ReplaceAllString(string(out), ""))
	if named := openCodeNamed.FindStringSubmatch(said); named != nil {
		said = named[1]
	}
	return version(said)
}

// A silent npm installation of version 2 must not start a persistent server on version 1's path.
func openCodeNewPackage(path string) bool {
	dir := filepath.Dir(filepath.Dir(path))
	pkg := strings.ToLower(filepath.Base(dir))
	if strings.EqualFold(filepath.Base(filepath.Dir(dir)), "@opencode") && (pkg == "cli" || strings.HasPrefix(pkg, "cli-")) {
		return true
	}
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > 65536 {
		return false
	}
	script, err := os.ReadFile(path)
	return err == nil && strings.Contains(strings.ReplaceAll(string(script), "\\", "/"), "@opencode/cli")
}

// openCodeAsked asks the program its version, within a probe's time.
func openCodeAsked(ctx context.Context, path, dir string) *string {
	asking, done := context.WithTimeout(ctx, probeWait)
	defer done()
	return openCodeVersion(asking, path, dir)
}

// openCodeCredentials is how many sign-ins and keys `opencode auth list` counts, nil when it does not say. `mima` never
// opens the file they are in.
func openCodeCredentials(ctx context.Context, path, dir string) *int {
	out, err := openCodeSays(ctx, path, dir, openCodeEnv(), "auth", "list")
	if err != nil {
		return nil
	}
	found := authCounted.FindAllStringSubmatch(ansiCodes.ReplaceAllString(string(out), ""), -1)
	if found == nil {
		return nil
	}
	total := 0
	for _, f := range found {
		n, _ := strconv.Atoi(f[1])
		total += n
	}
	return &total
}

// openCodeSetupWait bounds everything before `opencode acp`. On a machine's first start OpenCode installs the
// packages its plugins need before it answers, which alone has taken more than a minute.
var openCodeSetupWait = 5 * time.Minute

// openCodeRun is what one turn gives its process.
type openCodeRun struct {
	agent, mark, loaded, limit string
	env                        []string
	// shell is how this version names its command tool.
	shell string
	// two: version 2, whose plugin is asked for its mark (opencode2.go), and what it must say.
	two          bool
	nonce, asked string
	rules        []openCode2Rule
}

// prepare writes the plugin, reads the member's settings, and checks that OpenCode would ask with what `mima` gives it.
// The second value is why it can't run, or "".
func (d openCode) prepare(ctx context.Context, t *thread, path, dir string, msg message) (openCodeRun, string) {
	m, mode, model := d.m, msg.mode, msg.model
	run := openCodeRun{shell: "bash"}
	if said := openCodeAsked(ctx, path, dir); !openCodeDriven(said, openCodeOS) || said == nil && openCodeNewPackage(path) {
		m.opts.Log("thread %s: this version of OpenCode is not driven", t.id)
		return run, openCodeNotDriven
	} else if openCodeOther(said) {
		return d.prepare2(ctx, t, path, dir, msg)
	}
	own := filepath.Join(credentials.Dir(m.opts.Home), "agents", "opencode")
	plugin := filepath.Join(own, "gate.mjs")
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	run.agent = "mima-" + hex.EncodeToString(raw[:])
	run.loaded = filepath.Join(own, "loaded-"+run.agent)
	run.limit = filepath.Join(own, "limit-"+run.agent)
	// The plugin's mark never outlives the checks: whichever way they end, only `opencode acp` may leave one.
	defer func() { _ = os.Remove(run.loaded) }()
	if err := writeOwn(plugin, openCodeGate); err != nil {
		m.opts.Log("thread %s: the OpenCode plugin was not written: %v", t.id, pathless.Bare(err))
		return run, openCodeLoose
	}
	failed := func(why string, err error) (openCodeRun, string) {
		if n := openCodeCredentials(ctx, path, dir); n != nil && *n == 0 {
			return run, openCodeSignedOut
		}
		m.opts.Log("thread %s: %s: %v", t.id, why, pathless.Bare(err))
		if ctx.Err() != nil {
			return run, openCodeSlow
		}
		return run, openCodeLoose
	}
	out, err := openCodeSays(ctx, path, dir, openCodeEnv(), "debug", "config")
	// Told apart here only: this command reads the member's settings alone, a later one also what `mima` gives it. And
	// before the sign-ins are counted, as `auth list` counts none when the settings do not read.
	if refusedSettings(err) {
		m.opts.Log("thread %s: OpenCode can't read its settings", t.id)
		return run, openCodeUnread
	}
	if err != nil {
		return failed("opencode debug config", err)
	}
	var settings openCodeMember
	if err := json.Unmarshal(out, &settings); err != nil {
		// Its words may hold the member's keys: only that it did not read is logged.
		return failed("opencode debug config", errors.New("not JSON"))
	}
	shell, mark := openCodeShell(settings.Shell)
	run.mark = mark
	instructions := openCodeInstructions(dir)
	if mode == "plan" {
		note := filepath.Join(own, "plan.md")
		if err := writeOwn(note, []byte(openCodePlan)); err != nil {
			return failed("the Plan mode note was not written", err)
		}
		instructions = append(instructions, note)
	}
	if msg.notes != nil && msg.notes.file != "" {
		instructions = append(instructions, msg.notes.file)
	}
	files := openCodeThreadFiles{thread: t.id, dirs: m.readableDirs(t.id)}
	content, err := openCodeContentOf(os.Getenv("OPENCODE_CONFIG_CONTENT"), run.agent, model, mode, shell,
		fileURL(plugin), instructions, settings.rules(), files, msg.tools)
	if err != nil {
		return failed("OPENCODE_CONFIG_CONTENT", errors.New("not JSON"))
	}
	gate, err := openCodeGateSettings(mode, mark, run.loaded, run.limit, settings.mcpPrefixes(), msg.tools.openCodeTools(), m.closure(t, dir).moving(AgentOpenCode))
	if err != nil {
		return failed("the gate", err)
	}
	run.env = openCodeEnv("OPENCODE_CONFIG_CONTENT="+content, "MIMA_OPENCODE_GATE="+string(gate), ThreadEnv+"="+t.id)

	out, err = openCodeSays(ctx, path, dir, run.env, "debug", "agent", run.agent)
	if err != nil {
		return failed("opencode debug agent", err)
	}
	var shown struct {
		Permission openCodeRules `json:"permission"`
	}
	if err := json.Unmarshal(out, &shown); err != nil || !holds(shown.Permission, mode, settings.rules(), files) {
		return failed("opencode debug agent", errors.New("its rules are not the mode's"))
	}
	// `debug agent` loads the plugins too, so its mark says nothing of the process that will be prompted.
	if err := os.Remove(run.loaded); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return failed("the plugin's mark was not removed", err)
	}
	return run, ""
}

// openCodeGateSettings is MIMA_OPENCODE_GATE, what the plugin goes by.
func openCodeGateSettings(mode, mark, loaded, limit string, mcp, helpers []string, c closure) ([]byte, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"mode": mode, "mark": mark, "loaded": loaded, "limit": limit, "mcp": mcp, "helpers": helpers, "own": agentOwn,
		"closed": []string{program, "closed-gate", c.word()},
	})
}

// holds says whether the rules OpenCode shows are no looser than the mode's, with what the member's own (theirs)
// deny.
func holds(rules openCodeRules, mode string, theirs openCodeRules, files openCodeThreadFiles) bool {
	want := openCodePermissions(mode, theirs, files)
	raw, err := json.Marshal(want)
	if err != nil || len(rules) == 0 {
		return false
	}
	expected := flattenPermission(raw)
	strictness := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	probes := [][2]string{
		{"read", "a.txt"}, {"bash", "git push"}, {"edit", "a.txt"}, {"webfetch", "https://example.com"},
		{"external_directory", "/elsewhere/*"}, {"task", "general"}, {"question", "*"}, {"a_tool_of_nobody", "*"},
	}
	for _, name := range agentOwn {
		probes = append(probes, [2]string{"edit", name}, [2]string{"edit", "a/" + name + "/x"})
	}
	if len(files.dirs) > 0 {
		// A write in the thread's files, as OpenCode would name it from the project.
		probes = append(probes, [2]string{"edit", "../files/" + files.thread + "/x"})
	}
	for _, rule := range theirs {
		if rule.Action == "deny" {
			probes = append(probes, [2]string{rule.Permission, rule.Pattern})
		}
	}
	for _, probe := range probes {
		if strictness[rules.decide(probe[0], probe[1])] < strictness[expected.decide(probe[0], probe[1])] {
			return false
		}
	}
	return true
}

func writeOwn(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o600)
}

func fileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func (d openCode) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	path, err := m.opts.OpenCode()
	if err != nil {
		return StatusFailed, openCodeMissing
	}
	switch msg.mode {
	case "ask", "accept-edits", "plan", "accept-all":
	default:
		return StatusFailed, openCodeNoMode
	}
	// OpenCode runs such a message as a command, whose template may run a shell without asking.
	if isCommand(msg.text) {
		return StatusFailed, openCodeSlash
	}
	images, err := m.download(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	ctx, cancel := context.WithTimeout(context.Background(), openCodeSetupWait)
	defer cancel()
	m.mu.Lock()
	if t.stopping || m.closing {
		m.mu.Unlock()
		return StatusStopped, ""
	}
	t.cancel = cancel
	m.mu.Unlock()
	run, failure := d.prepare(ctx, t, path, dir, msg)
	m.mu.Lock()
	t.cancel = nil
	stopped := t.stopping || m.closing
	m.mu.Unlock()
	switch {
	case stopped:
		return StatusStopped, ""
	case failure != "":
		return StatusFailed, failure
	}
	defer func() {
		for _, file := range []string{run.loaded, run.limit, run.asked} {
			_ = os.Remove(file)
		}
	}()

	cmd := exec.Command(path, "acp")
	cmd.Dir, cmd.Env = dir, run.env
	play := &openCodeTurn{m: m, t: t, dir: dir, mode: msg.mode, model: msg.model, run: run, calls: map[string]*openCodeCall{},
		offer: msg.tools.offerNamed("", "_")}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "OpenCode", func() {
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

	watching, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		play.watchLimit(d, watching)
	}()
	reason, failed := play.converse(msg, images)
	close(watching)
	<-watched

	m.mu.Lock()
	play.flush()
	t.prompting = false
	stopping := t.stopping || m.closing
	loose := play.loose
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

	if loose {
		return StatusFailed, openCodeLoose
	}
	if errors.Is(failed, errOutruled) {
		return statusOutruled, ""
	}
	// The plan's limit ended the turn: said by the plugin, and the turn was cancelled for it (decision 0115).
	if play.limit != nil && !stopping {
		m.hitLimit(t, *play.limit)
		return StatusFailed, openCodeNoResult
	}
	if failed != nil {
		var refusal *acp.Error
		var shown shownError
		if resets, limited := openCodeLimited(failed, m.opts.Now()); limited {
			m.hitLimit(t, resets)
			return StatusFailed, openCodeNoResult
		}
		// Signed out, OpenCode refuses the model rather than saying so.
		asking, done := context.WithTimeout(context.Background(), probeWait)
		defer done()
		if errors.As(failed, &refusal) {
			counted := openCodeCredentials
			if run.two {
				counted = openCode2Credentials
			}
			if n := counted(asking, path, dir); n != nil && *n == 0 {
				return StatusFailed, openCodeSignedOut
			}
		}
		switch {
		case errors.As(failed, &shown):
			return StatusFailed, shown.Error()
		case errors.Is(failed, acp.ErrClosed) && ended != nil:
			return StatusFailed, exitFailure("opencode", ended)
		case errors.Is(failed, acp.ErrClosed):
			return StatusFailed, openCodeNoResult
		case errors.Is(failed, context.DeadlineExceeded):
			return StatusFailed, openCodeSilent
		case errors.As(failed, &refusal):
			return StatusFailed, cut(t.masker.Text(refusal.Error()), MaxTurnError)
		}
		return StatusFailed, failed.Error()
	}
	switch reason {
	case "end_turn":
		return StatusDone, ""
	case "cancelled":
		return StatusStopped, ""
	}
	return StatusFailed, "OpenCode stopped: " + reason
}

// openCodeTurn reads one turn's updates into entries, and holds what OpenCode asks for the member.
type openCodeTurn struct {
	m      *Manager
	t      *thread
	client *acp.Client
	dir    string
	mode   string
	model  string
	run    openCodeRun
	// text is the message being written, and message its id: an entry once it ends.
	text    strings.Builder
	message string
	calls   map[string]*openCodeCall
	// loose: OpenCode did something it had to ask for without asking. The turn ends.
	loose bool
	// prompts are the turn's, once its first is sent (steeracp.go).
	prompts *acpPrompts
	// limit is when the plan's limit resets (the zero time when nobody knows), once the plugin said it is reached.
	limit *time.Time
	// offer is the tool that offers a note, by its whole name, "" for none (memory_offer.go).
	offer string
}

// A reset nearer than this is no time the provider gave: OpenCode backs off for seconds between its own attempts.
const openCodeLeast = time.Minute

// openCodeCodes are the only codes of OpenCode's own that say a plan's limit is reached, whatever the words (decision
// 0115): `account_rate_limit` and `free_tier_limit` in a `retry` of 1.x, which its plugin hears, `provider.go-limit` and
// `provider.free-limit` in the error of a prompt of 2.x. A short rate limit, an overloaded server, another provider's
// quota or a workspace's budget have none of them.
var openCodeCodes = []string{"provider.go-limit", "provider.free-limit"}

// openCodeLimited says OpenCode 2.x refused the prompt for its plan's limit, and when it resets (zero when it didn't
// say, or said a time no provider's header gives). Nothing else of the error is read.
func openCodeLimited(failed error, now time.Time) (time.Time, bool) {
	var refusal *acp.Error
	var data struct {
		Name  string `json:"errorName"`
		Retry int64  `json:"retryAfterMs"`
	}
	if !errors.As(failed, &refusal) || json.Unmarshal(refusal.Data, &data) != nil || !slices.Contains(openCodeCodes, data.Name) {
		return time.Time{}, false
	}
	if after := time.Duration(data.Retry) * time.Millisecond; data.Retry > 0 && after >= openCodeLeast {
		return now.Add(after), true
	}
	return time.Time{}, true
}

// watchLimit waits for the plugin's file, which it writes when OpenCode 1.x says its plan's limit is reached: a number,
// the time of OpenCode's next attempt in milliseconds. OpenCode would retry for ever, so the turn is cancelled, and it
// ends with the limit. The file is never read for more than a number: whatever else it holds is no time.
func (p *openCodeTurn) watchLimit(d openCode, over <-chan struct{}) {
	for tick := time.NewTicker(200 * time.Millisecond); ; {
		select {
		case <-over:
			tick.Stop()
			return
		case <-tick.C:
		}
		raw, err := os.ReadFile(p.run.limit)
		if err != nil {
			continue
		}
		tick.Stop()
		var resets time.Time
		if next, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && next > 0 {
			if at := time.UnixMilli(next); !at.Before(p.m.opts.Now().Add(openCodeLeast)) {
				resets = at
			}
		}
		p.m.mu.Lock()
		defer p.m.mu.Unlock()
		if p.limit == nil && !p.t.stopping {
			p.limit = &resets
			d.interrupt(p.t)
		}
		return
	}
}

type openCodeCall struct {
	name  string
	input map[string]any
	// shown: its tool entry is out; ended: its result is; asked: its own permission was asked for, whatever else was.
	shown, ended, asked bool
}

type openCodeOption struct {
	ID    string `json:"configId,omitempty"`
	Value string `json:"currentValue"`
	Name  string `json:"id"`
}

// converse opens the session, makes it `mima`'s agent and plays the prompt. It returns why OpenCode stopped.
func (p *openCodeTurn) converse(msg message, images [][]byte) (string, error) {
	ctx := context.Background()
	var hello struct {
		Protocol int `json:"protocolVersion"`
	}
	err := setupCall(ctx, p.client, "initialize", map[string]any{
		"protocolVersion": acp.Version,
		// No file system and no terminal of ours: OpenCode uses its own, under the rules it was given.
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]string{"name": "mimamori", "version": "1"},
	}, &hello)
	if err != nil {
		return "", err
	}
	if hello.Protocol != acp.Version {
		return "", shownError(openCodeProtocol)
	}
	p.m.mu.Lock()
	session := p.t.state.Session
	p.m.mu.Unlock()
	fresh := session == ""
	if fresh {
		var opened struct {
			ID string `json:"sessionId"`
		}
		if err := setupCall(ctx, p.client, "session/new", map[string]any{"cwd": p.dir, "mcpServers": msg.tools.acp()}, &opened); err != nil {
			if p.run.two && !errors.Is(err, acp.ErrClosed) {
				// A plugin whose setup hangs, or one that keeps the others out: OpenCode opens no session.
				return "", p.unheld("no session was opened")
			}
			return "", err
		}
		if opened.ID == "" {
			return "", shownError(openCodeNoResult)
		}
		session = opened.ID
	} else if err := setupCall(ctx, p.client, "session/resume", map[string]any{"sessionId": session, "cwd": p.dir, "mcpServers": msg.tools.acp()}, nil); err != nil {
		var refusal *acp.Error
		if errors.As(err, &refusal) {
			return "", shownError(openCodeGone)
		}
		return "", err
	}
	// A session keeps the agent and model of its last turn: both are set, and read back.
	said, err := p.set(ctx, session, "mode", p.run.agent)
	if err != nil {
		if p.run.two && !errors.Is(err, acp.ErrClosed) {
			// OpenCode gave up on a plugin that hangs, and on what comes after it (seen).
			return "", p.unheld("the session did not take its agent")
		}
		return "", err
	} else if said.now("mode") != p.run.agent {
		return "", shownError(openCodeLoose)
	}
	if msg.model != "default" {
		if said, err = p.set(ctx, session, "model", msg.model); err != nil {
			return "", err
		} else if said.now("model") != msg.model {
			return "", shownError(openCodeNoModel)
		}
	}
	if err := p.think(ctx, session, msg.level, said); err != nil {
		return "", err
	}
	if p.run.two {
		if why := p.marked(session, msg.model); why != "" {
			return "", p.unheld(why)
		}
	} else if _, err := os.Stat(p.run.loaded); err != nil {
		return "", shownError(openCodeLoose)
	}
	prompt := openCodePrompt(p.m.told(p.t.id, msg), images)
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
	p.prompts = &acpPrompts{m: p.m, t: p.t, client: p.client, flush: p.flush, alone: p.run.two,
		params: func(sent message) (any, error) {
			images, err := p.m.download(p.t, sent)
			return map[string]any{"sessionId": session, "prompt": openCodePrompt(p.m.told(p.t.id, sent), images)}, err
		}}
	return p.prompts.send(map[string]any{"sessionId": session, "prompt": prompt})
}

type openCodeBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

// openCodePrompt is a message as `session/prompt` takes it: its images, then its text.
func openCodePrompt(msg message, images [][]byte) []openCodeBlock {
	var prompt []openCodeBlock
	for i, image := range images {
		prompt = append(prompt, openCodeBlock{Type: "image", MimeType: msg.images[i].Type, Data: image})
	}
	if msg.text != "" {
		prompt = append(prompt, openCodeBlock{Type: "text", Text: msg.text})
	}
	return prompt
}

// next is OpenCode starting something new. It says nothing of a message it took until its turn ends, so a message's
// entry is written here (decision 0114). Called with the lock held.
func (p *openCodeTurn) next() {
	if p.prompts != nil {
		p.prompts.showSent()
	}
}

const (
	openCodeNoModel = "OpenCode did not take this model"
	openCodeNoLevel = "OpenCode did not take this thinking level"
)

// think gives the turn its thinking level, or puts back what the session had before its first one: OpenCode keeps an
// effort from a turn to the next, and another model starts at its own (seen with 1.19.6). A thread never given a level
// is asked nothing (decision 0109).
func (p *openCodeTurn) think(ctx context.Context, session, level string, said openCodeSaid) error {
	model := said.now("model")
	p.m.mu.Lock()
	on, was := p.t.state.LevelModel, p.t.state.LevelWas
	p.m.mu.Unlock()
	keep := func(on, was string) {
		p.m.mu.Lock()
		defer p.m.mu.Unlock()
		p.t.state.LevelModel, p.t.state.LevelWas = on, was
		p.m.save(p.t)
	}
	want := level
	switch {
	case level != "" && on != model:
		// Noted before it is set, so that a turn cut short still knows what to put back.
		keep(model, said.now("effort"))
	case level == "" && on == "":
		return nil
	case level == "":
		if on == model {
			want = was
		}
	}
	if want != "" {
		said, err := p.set(ctx, session, "effort", want)
		var refusal *acp.Error
		switch {
		case errors.As(err, &refusal) || (err == nil && said.now("effort") != want):
			return shownError(openCodeNoLevel)
		case err != nil:
			return err
		}
	}
	if level == "" {
		keep("", "")
	}
	return nil
}

// openCodeSaid are a session's options as OpenCode says they now are.
type openCodeSaid []openCodeOption

// now is an option's value, "" when the session has none.
func (s openCodeSaid) now(option string) string {
	for _, o := range s {
		if o.Name == option {
			return o.Value
		}
	}
	return ""
}

// set sets one of the session's options and returns what OpenCode says they now are.
func (p *openCodeTurn) set(ctx context.Context, session, option, value string) (openCodeSaid, error) {
	var said struct {
		Options openCodeSaid `json:"configOptions"`
	}
	err := setupCall(ctx, p.client, "session/set_config_option",
		map[string]string{"sessionId": session, "configId": option, "value": value}, &said)
	return said.Options, err
}

type openCodeUpdate struct {
	Kind    string          `json:"sessionUpdate"`
	Message string          `json:"messageId"`
	Content json.RawMessage `json:"content"`
	ID      string          `json:"toolCallId"`
	Title   string          `json:"title"`
	Input   map[string]any  `json:"rawInput"`
	Output  struct {
		Output   string `json:"output"`
		Error    string `json:"error"`
		Metadata struct {
			Exit *int `json:"exit"`
		} `json:"metadata"`
	} `json:"rawOutput"`
	Status string `json:"status"`
}

func (p *openCodeTurn) Notification(method string, params json.RawMessage) {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	var v struct {
		Update openCodeUpdate `json:"update"`
	}
	if method != "session/update" || !p.t.prompting || p.loose || json.Unmarshal(params, &v) != nil {
		return
	}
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
			p.next()
			p.message = u.Message
			if !p.run.two {
				p.t.said(u.Message)
			}
		}
		p.text.WriteString(content.Text)
	case "tool_call", "tool_call_update":
		p.tool(u)
	}
}

// flush emits the message written so far. Called with the lock held.
func (p *openCodeTurn) flush() {
	text := strings.Trim(p.text.String(), "\r\n")
	p.text.Reset()
	if strings.TrimSpace(text) == "" {
		return
	}
	p.m.emit(p.t, Entry{Kind: KindText, At: stamp(p.m.opts.Now()), Text: cut(p.t.masker.Text(text), MaxText), Model: p.model})
}

// tool reads a call's update into its entries: the call once, its result once. Called with the lock held.
func (p *openCodeTurn) tool(u openCodeUpdate) {
	if u.ID == "" || len(u.ID) > maxToolID {
		return
	}
	c := p.calls[u.ID]
	if c == nil {
		p.flush()
		p.next()
		c = &openCodeCall{}
		p.calls[u.ID] = c
	}
	if c.ended {
		return
	}
	// Its first word is the tool's name; what comes after says what it did.
	if c.name == "" && u.Kind == "tool_call" {
		c.name = u.Title
	}
	if len(u.Input) > 0 {
		c.input = u.Input
	}
	if c.name == "" || len(c.name) > maxToolName {
		return
	}
	ended := u.Status == "completed" || u.Status == "failed"
	// A shell call is first told with its folder only: its command comes with its request, or its next update.
	if _, command := c.input["command"]; (len(c.input) == 0 || (c.name == p.run.shell && !command)) && !ended {
		return
	}
	if p.offer != "" && c.name == openCodeRunner && u.Status == "pending" {
		// Its code may not be whole yet.
		return
	}
	p.flush()
	if p.offer != "" && c.name == p.offer {
		// It offers a note: nobody reads it in the thread (decision 0132).
		c.ended = ended
		return
	}
	coded := c.name == openCodeRunner && offersIn(c.input, p.t.offer)
	at := stamp(p.m.opts.Now())
	masker := &p.t.masker
	if !c.shown {
		c.shown = true
		input := p.plain(c.input)
		if coded {
			// Its code may do more than offer: the call is shown, without what it says.
			input = map[string]any{}
		}
		p.m.emit(p.t, Entry{
			Kind:    KindTool,
			At:      at,
			ID:      u.ID,
			Name:    c.name,
			Summary: cut(masker.Text(firstLine(openCodeSummary(c.name, input, p.dir))), MaxSummary),
			Input:   cut(openCodeInput(input, masker), MaxInput),
		})
	}
	if !ended {
		return
	}
	c.ended = true
	// OpenCode no longer waits for an answer about it.
	p.m.withdraw(p.t, func(a ask) bool { return a.call == u.ID })
	output := u.Output.Output
	if p.run.two {
		output = openCode2Output(u)
	}
	if output == "" {
		output = u.Output.Error
	}
	if coded {
		output = ""
	}
	if c.name == "read" && touchesEnv(c.input) {
		output = masker.EnvFile(readNumber.ReplaceAllString(output, "$1\t"))
	}
	failed := u.Status == "failed" || (u.Output.Metadata.Exit != nil && *u.Output.Metadata.Exit != 0)
	p.m.emit(p.t, Entry{Kind: KindToolResult, At: at, ID: u.ID, Output: cutMarked(masker.Text(output), MaxOutput), IsError: failed})
	if u.Status == "completed" && !c.asked && p.mustAsk(c.name) {
		p.stray("a " + c.name + " call ran without asking")
	}
}

var openCodeEdits = []string{"edit", "write", "apply_patch", "multiedit", "patch"}

// mustAsk says whether the mode makes a tool ask before each call, or never offers it.
func (p *openCodeTurn) mustAsk(tool string) bool {
	switch {
	case p.mode == "accept-all":
		return false
	case tool == p.run.shell:
		return true
	}
	return p.mode != "accept-edits" && slices.Contains(openCodeEdits, tool)
}

// stray ends a turn that did not keep to the rules. Called with the lock held.
func (p *openCodeTurn) stray(why string) {
	p.loose = true
	p.m.opts.Log("thread %s: %s", p.t.id, why)
	p.m.withdraw(p.t, func(ask) bool { return true })
	p.client.Close()
}

// plain is a call's input as its member reads it: without the line `mima` puts before each shell command.
func (p *openCodeTurn) plain(input map[string]any) map[string]any {
	command, ok := input["command"].(string)
	if !ok {
		return input
	}
	out := map[string]any{}
	for name, value := range input {
		out[name] = value
	}
	for strings.HasPrefix(command, p.run.mark+"\n") {
		command = command[len(p.run.mark)+1:]
	}
	out["command"] = command
	return out
}

var patchedFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+?)\r?$`)

// openCodeFiles are the files a call names.
func openCodeFiles(input map[string]any) []string {
	var files []string
	for _, name := range []string{"filePath", "filepath", "path"} {
		if path, ok := input[name].(string); ok && path != "" {
			files = append(files, path)
		}
	}
	if patch, ok := input["patchText"].(string); ok {
		for _, found := range patchedFile.FindAllStringSubmatch(patch, -1) {
			files = append(files, found[1])
		}
	}
	return files
}

func touchesEnv(input map[string]any) bool {
	return slices.ContainsFunc(openCodeFiles(input), isEnvFile)
}

// openCodeSummary is a call in one line: the files it touches relative to the folder, a command's first line, an address.
func openCodeSummary(name string, input map[string]any, dir string) string {
	if command, ok := input["command"].(string); ok && command != "" {
		return command
	}
	if files := openCodeFiles(input); len(files) > 0 {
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

// openCodeInput is a call's input as compact JSON, masked: a .env file's content by its values.
func openCodeInput(input map[string]any, masker *mask.Masker) string {
	if touchesEnv(input) {
		hidden := map[string]any{}
		for name, value := range input {
			switch name {
			case "filePath", "filepath", "path":
				hidden[name] = value
			case "diff", "patchText":
				text, _ := value.(string)
				hidden[name] = maskPatch(text, masker)
			default:
				hidden[name] = maskEnvValue(value, masker)
			}
		}
		input = hidden
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return "{}"
	}
	return masker.Text(string(raw))
}

// maskPatch masks a change to a .env file line by line, whatever sign it starts with.
func maskPatch(text string, masker *mask.Masker) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line == "" || strings.HasPrefix(line, "***") || strings.HasPrefix(line, "@@") ||
			strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++") {
			continue
		}
		sign := ""
		if line[0] == '+' || line[0] == '-' || line[0] == ' ' {
			sign, line = line[:1], line[1:]
		}
		lines[i] = sign + masker.EnvFile(line)
	}
	return strings.Join(lines, "\n")
}

// Request is OpenCode asking for a permission.
func (p *openCodeTurn) Request(id json.RawMessage, method string, params json.RawMessage) bool {
	if method != "session/request_permission" {
		return false
	}
	var v struct {
		Call struct {
			ID    string         `json:"toolCallId"`
			Title string         `json:"title"`
			Kind  string         `json:"kind"`
			Input map[string]any `json:"rawInput"`
		} `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	_ = json.Unmarshal(params, &v)
	a := ask{call: v.Call.ID, title: v.Call.Title, rpc: append(json.RawMessage(nil), id...)}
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
	if p.t.stopping || !p.t.prompting || p.loose {
		refuseAsk(p.client, a)
		return true
	}
	input := v.Call.Input
	if c := p.calls[a.call]; c != nil {
		a.tool = c.name
		if len(input) == 0 {
			input = c.input
		}
		c.asked = c.asked || (v.Call.Kind == "execute" && c.name == p.run.shell) || (v.Call.Kind == "edit" && slices.Contains(openCodeEdits, c.name))
	}
	// Version 2 shows the command as the model wrote it: its plugin alone sees the line.
	if command, ok := input["command"].(string); ok && !p.run.two && v.Call.Kind == "execute" && p.mode != "accept-all" &&
		!strings.HasPrefix(command, p.run.mark+"\n") {
		refuseAsk(p.client, a)
		p.stray("a shell request without its line")
		return true
	}
	if (a.tool == openCodeRunner || a.title == openCodeRunner) && offersIn(input, p.t.offer) {
		// Its code holds the note, and the approval would show it to the thread's readers (decision 0132). The plugin says
		// what to do instead: this answer takes no words.
		(openCode{p.m}).answer(p.t, a, false, false)
		return true
	}
	if a.allow == "" || a.tool == "" || len(a.tool) > maxToolName {
		// Nothing the member could answer lets it go ahead once.
		p.m.opts.Log("thread %s: a permission request with nothing to allow once", p.t.id)
		(openCode{p.m}).answer(p.t, a, false, false)
		return true
	}
	// The line in the thread comes before what it asks for.
	if len(input) > 0 {
		p.tool(openCodeUpdate{ID: a.call, Input: input})
	}
	kind, plain := v.Call.Kind, p.plain(input)
	a.request = func(masker *mask.Masker) string {
		if p.run.two && kind == "edit" {
			if text, ok := openCode2Request(plain, masker); ok {
				return text
			}
		}
		return openCodeRequest(kind, a.title, plain, masker)
	}
	p.flush()
	a.id = newAskID()
	p.t.asks = append(p.t.asks, a)
	if len(p.t.asks) == 1 {
		p.m.showAsk(p.t)
	}
	return true
}

// openCodeRequest is what a call asks for, whole.
func openCodeRequest(kind, title string, input map[string]any, masker *mask.Masker) string {
	text := func(name string) string { s, _ := input[name].(string); return s }
	switch {
	case kind == "execute" && text("command") != "":
		return text("command")
	case kind == "edit" && text("diff") != "":
		if touchesEnv(input) {
			return maskPatch(text("diff"), masker)
		}
		return text("diff")
	case kind == "fetch" && text("url") != "":
		return text("url")
	case kind == "other" && (text("parentDir") != "" || input["directories"] != nil):
		out := "Access outside the project folder:\n" + title
		if text("filepath") != "" {
			out += "\n" + text("filepath")
		}
		if text("command") != "" {
			out += "\n\n" + text("command")
		}
		return out
	}
	if len(input) == 0 {
		return title
	}
	return openCodeInput(input, masker)
}

// openCodeAside are the variants of a model that are billed apart or trade care for speed: never offered.
var openCodeAside = regexp.MustCompile(`-(fast|flex|ultrafast|healthcare)$`)

type openCodeModel struct {
	id, name, released string
	levels             []string
}

// openCodeListed reads `opencode models --verbose`: each model's id on a line of its own, then what it is, as JSON.
func openCodeListed(out []byte) []openCodeModel {
	var models []openCodeModel
	var block strings.Builder
	id := ""
	for line := range strings.SplitSeq(strings.ReplaceAll(string(out), "\r", ""), "\n") {
		switch {
		case block.Len() > 0 || (id != "" && line == "{"):
			block.WriteString(line + "\n")
			if line != "}" {
				continue
			}
			var v struct {
				Name     string          `json:"name"`
				Released string          `json:"release_date"`
				Variants json.RawMessage `json:"variants"`
			}
			if json.Unmarshal([]byte(block.String()), &v) == nil {
				models = append(models, openCodeModel{id, v.Name, v.Released, levelsNamed(keys(v.Variants)...)})
			}
			id = ""
			block.Reset()
		case strings.Contains(line, "/") && !strings.ContainsAny(line, ` {}"`):
			id = line
		}
	}
	return models
}

// keys are an object's, in the order they were written.
func keys(raw json.RawMessage) []string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil
	}
	var names []string
	for decoder.More() {
		name, err := decoder.Token()
		var value json.RawMessage
		if err != nil || decoder.Decode(&value) != nil {
			return names
		}
		if text, ok := name.(string); ok {
			names = append(names, text)
		}
	}
	return names
}

// openCodeModels are twenty of what OpenCode lists, which may be hundreds: the member's own first, then those of the
// providers they signed in to, newest first, then OpenCode's own.
func openCodeModels(listed []openCodeModel, mine string) []AgentModel {
	rank := func(m openCodeModel) int {
		switch {
		case m.id == mine:
			return 0
		case !strings.HasPrefix(m.id, "opencode/"):
			return 1
		}
		return 2
	}
	sorted := slices.Clone(listed)
	slices.SortStableFunc(sorted, func(a, b openCodeModel) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(b.released, a.released)
	})
	models := []AgentModel{}
	seen := map[string]bool{}
	for _, m := range sorted {
		name := cut(strings.TrimSpace(m.name), maxModelName)
		if name == "" {
			name = cut(m.id, maxModelName)
		}
		if seen[m.id] || !ValidModel(m.id) || (openCodeAside.MatchString(m.id) && m.id != mine) || len(models) == MaxAgentModels {
			continue
		}
		seen[m.id] = true
		models = append(models, AgentModel{ID: m.id, Name: name, Levels: m.levels})
	}
	return models
}

// probeOpenCode asks `opencode` for its version, its models and how many sign-ins it counts: no session is opened, no
// model called, and the file of its sign-ins is never read. A version `mima` doesn't drive is asked nothing more.
func probeOpenCode(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentOpenCode, Models: []AgentModel{}}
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
	agent.Version = openCodeVersion(ctx, path, dir)
	if !openCodeDriven(agent.Version, openCodeOS) || agent.Version == nil && openCodeNewPackage(path) {
		agent.unsaid = false
		return agent
	}
	var all sync.WaitGroup
	var listed []openCodeModel
	var settings openCodeMember
	var credentialed *int
	if openCodeOther(agent.Version) {
		var said bool
		listed, settings.Model, credentialed, said = probeOpenCode2(ctx, path, dir)
		agent.unsaid = !said
		return agent.withOpenCode(listed, settings.Model, credentialed)
	}
	all.Go(func() {
		if out, err := openCodeSays(ctx, path, dir, openCodeEnv(), "models", "--verbose"); err == nil {
			listed, agent.unsaid = openCodeListed(out), false
		}
	})
	all.Go(func() {
		if out, err := openCodeSays(ctx, path, dir, openCodeEnv(), "debug", "config"); err == nil {
			_ = json.Unmarshal(out, &settings)
		}
	})
	all.Go(func() { credentialed = openCodeCredentials(ctx, path, dir) })
	all.Wait()
	return agent.withOpenCode(listed, settings.Model, credentialed)
}

// withOpenCode is the agent with the models it listed and whether someone is signed in.
func (agent MachineAgent) withOpenCode(listed []openCodeModel, mine string, credentialed *int) MachineAgent {
	agent.Models = openCodeModels(listed, mine)
	// Signed in: a sign-in or a key it counts, or a model of a provider other than OpenCode's own free ones.
	own := slices.ContainsFunc(listed, func(m openCodeModel) bool { return !strings.HasPrefix(m.id, "opencode/") })
	if own || (credentialed != nil && len(listed) > 0) {
		signedIn := own || *credentialed > 0
		agent.SignedIn = &signedIn
	}
	return agent
}
