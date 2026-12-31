package drive

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/notes"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// Codex (MIM-97, decision 0083), driven through the app server of the member's own `codex`: one `codex app-server`
// process per turn, JSON-RPC over its stdin and stdout, as Antigravity's ACP. Codex chooses its thread's id, which the
// thread's state keeps; its hook is told the Mimamori thread's through ThreadEnv. What Codex must ask for becomes an
// approval, and only the member's answer lets it go ahead.

const (
	codexMissing   = "Codex is not installed on this machine"
	codexSignedOut = "Codex is not signed in on this machine. Run `codex login` there, then send your message again."
	codexSilent    = "Codex did not answer"
	codexNoResult  = "Codex ended without a result"
	codexNoMode    = "Codex has no such permission mode"
	// codexSecret is a question Codex marks secret: its answer would be kept in the thread, so it is not asked.
	codexSecret = "Codex asked for a secret, which Mimamori does not ask for. Give it to Codex on the machine."
)

// codexPolicy is Codex's approval policy and sandbox for a thread's mode. `on-request` lets Codex do unasked what its
// sandbox allows, and asks before anything beyond it: a read-only sandbox allows no edit and no command that changes
// anything, a workspace sandbox edits and commands inside the project, with no network.
func codexPolicy(mode string) (approval, sandbox string) {
	switch mode {
	case "ask":
		return "on-request", "read-only"
	case "accept-edits":
		return "on-request", "workspace-write"
	case "accept-all":
		return "never", "danger-full-access"
	}
	return "", ""
}

type codex struct{ m *Manager }

func (d codex) noResult() string { return codexNoResult }

// mode changes the waiting messages' only: Codex takes its policy when a thread opens, once per turn.
func (d codex) mode(t *thread, mode string) {
	for _, msg := range t.waiting() {
		msg.mode = mode
	}
}

// interrupt refuses what waits, asks Codex to end the turn, then kills what is left of it.
func (d codex) interrupt(t *thread) {
	cmd, done := t.cmd, t.done
	if t.acp == nil || !t.prompting || t.codexTurn == "" {
		go killTree(cmd, done)
		return
	}
	// Before the refusals: a refused request ends the turn, and the process is then killed at once. Written here, the
	// interrupt is ahead of them.
	t.acp.Send("turn/interrupt", map[string]string{"threadId": t.state.Session, "turnId": t.codexTurn})
	for _, a := range t.asks {
		refuseCodex(t.acp, a)
	}
	go func() {
		select {
		case <-done:
		case <-time.After(stopGrace):
			killTree(cmd, done)
		}
	}()
}

// refuseCodex answers a request whose member will not: Codex ends the turn.
func refuseCodex(client *acp.Client, a ask) {
	if a.questions != nil {
		client.Respond(a.rpc, map[string]any{"answers": map[string]any{}})
		return
	}
	client.Respond(a.rpc, map[string]string{"decision": "cancel"})
}

func (d codex) answer(t *thread, a ask, approve, _ bool) string {
	if approve {
		t.acp.Respond(a.rpc, map[string]string{"decision": "accept"})
		return AnswerApproved
	}
	// Codex goes on without it, and hears why from its own words.
	t.acp.Respond(a.rpc, map[string]string{"decision": "decline"})
	return AnswerDenied
}

// reply answers Codex's questions by their ids: the labels picked, then the member's own words.
func (d codex) reply(t *thread, a ask, replies []Reply, _ []string) bool {
	answers := map[string]any{}
	for i, reply := range replies {
		var said []string
		for _, choice := range reply.Choices {
			said = append(said, a.questions[i].Options[choice].Label)
		}
		if reply.Text != "" {
			said = append(said, reply.Text)
		}
		if said == nil {
			said = []string{}
		}
		answers[a.fields[i].name] = map[string]any{"answers": said}
	}
	t.acp.Respond(a.rpc, map[string]any{"answers": answers})
	return true
}

// FindCodex is the member's own `codex`, which npm or Homebrew put on the PATH.
func FindCodex(home string) (string, error) {
	var candidates []string
	if runtime.GOOS != "windows" {
		candidates = []string{
			filepath.Join(home, ".local", "bin", "codex"),
			filepath.Join(home, ".npm-global", "bin", "codex"),
			"/opt/homebrew/bin/codex", "/usr/local/bin/codex", "/usr/bin/codex",
		}
	} else {
		candidates = []string{filepath.Join(home, "AppData", "Roaming", "npm", "codex.cmd")}
	}
	return findProgram("codex", candidates...)
}

func (d codex) turn(t *thread, msg message, dir string) (string, string) {
	m := d.m
	path, err := m.opts.Codex()
	if err != nil {
		return StatusFailed, codexMissing
	}
	if approval, _ := codexPolicy(msg.mode); approval == "" {
		return StatusFailed, codexNoMode
	}
	images, err := m.download(t, msg)
	if err != nil {
		m.opts.Log("thread %s: an image was not downloaded: %v", t.id, pathless.Bare(err))
		return StatusFailed, noImage
	}
	// Made with no image too: a message sent into the turn may bring one, and the thread is told once what it may read.
	folder, err := os.MkdirTemp(credentials.Dir(m.opts.Home), "codex-images-")
	if err != nil {
		return StatusFailed, "could not start Codex: " + pathless.Bare(err).Error()
	}
	defer func() { _ = os.RemoveAll(folder) }()
	files, err := codexFiles(folder, msg, images)
	if err != nil {
		return StatusFailed, "could not start Codex: " + pathless.Bare(err).Error()
	}
	closed, word := m.closure(t, dir), newAskID()
	closed.Own = append(closed.Own, folder)
	hook, err := closed.codexHookArg(word)
	if err != nil {
		return StatusFailed, "could not start Codex: " + pathless.Bare(err).Error()
	}
	cmd := exec.Command(path, "-c", hook, "app-server")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), ThreadEnv+"="+t.id)
	play := &codexTurn{m: m, t: t, dir: dir, closed: closed, word: word, images: folder, model: msg.model, calls: map[string]*codexCall{}, ended: make(chan codexEnd, 1)}
	out, exited, status, failure := m.launch(t, msg.mode, cmd, "Codex", func() {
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
				play.end(codexEnd{gone: true})
				return
			}
		}
	}()

	end, failed := play.converse(msg, files)
	// Before the app server closes: what it knows of the limit that ended the turn, when nothing said explains it.
	if failed == nil && end.status == "failed" && end.limited {
		play.readLimits()
	}

	m.mu.Lock()
	t.port = nil
	m.mu.Unlock()
	// Before stdin closes: an answer still on its way to a message sent into the turn is heard.
	play.gives.wait()

	m.mu.Lock()
	t.prompting = false
	t.codexTurn = ""
	stopping := t.stopping || m.closing
	m.mu.Unlock()
	// The app server ends by itself once its stdin is closed.
	if stopping {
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

	if failed != nil {
		var refusal *acp.Error
		switch {
		case stopping:
			return StatusStopped, ""
		case errors.Is(failed, errOutruled):
			return statusOutruled, ""
		case errors.Is(failed, errSignedOut):
			return StatusFailed, codexSignedOut
		case errors.Is(failed, acp.ErrClosed) && ended != nil:
			return StatusFailed, exitFailure("codex", ended)
		case errors.Is(failed, acp.ErrClosed):
			return StatusFailed, codexNoResult
		case errors.Is(failed, context.DeadlineExceeded) && play.crowded:
			return StatusFailed, codexCrowded
		case errors.Is(failed, context.DeadlineExceeded):
			return StatusFailed, codexSilent
		case errors.As(failed, &refusal):
			return StatusFailed, cut(t.masker.Text(refusal.Error()), MaxTurnError)
		}
		return StatusFailed, cut(t.masker.Text(failed.Error()), MaxTurnError)
	}
	switch {
	case end.status == "completed":
		return StatusDone, ""
	case end.status == "interrupted" || stopping:
		return StatusStopped, ""
	case end.status == "failed" && end.limited:
		m.hitLimit(t, play.limits.resets())
		return StatusFailed, codexNoResult
	case end.status == "failed" && end.message != "":
		return StatusFailed, cut(t.masker.Text(end.message), MaxTurnError)
	case end.gone && ended != nil:
		return StatusFailed, exitFailure("codex", ended)
	}
	return StatusFailed, codexNoResult
}

// codexFiles writes a message's images where Codex reads them, in the turn's folder.
func codexFiles(folder string, msg message, images [][]byte) (files []string, err error) {
	for i, raw := range images {
		file, err := os.CreateTemp(folder, fmt.Sprintf("%d-*%s", i, imageExtension(msg.images[i].Type)))
		if err != nil {
			return nil, err
		}
		_, err = file.Write(raw)
		if err := errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
		files = append(files, file.Name())
	}
	return files, nil
}

// codexInput is a message as Codex takes it: its images' files, then its text.
func codexInput(files []string, text string) []map[string]string {
	input := []map[string]string{}
	for _, file := range files {
		input = append(input, map[string]string{"type": "localImage", "path": file})
	}
	if text != "" {
		input = append(input, map[string]string{"type": "text", "text": text})
	}
	return input
}

// steer adds a message to the running turn with `turn/steer` (decision 0114). Called with the lock held.
func (p *codexTurn) steer(session, turn string, s *steering) {
	p.gives.run(func() {
		images, err := p.m.download(p.t, s.msg)
		var files []string
		if err == nil {
			files, err = codexFiles(p.images, s.msg, images)
		}
		answer := make(chan error, 1)
		p.m.mu.Lock()
		sent := p.m.dispatch(p.t, s, err, func() bool {
			return p.client.Start("turn/steer", map[string]any{"threadId": session, "expectedTurnId": turn,
				"input": codexInput(files, p.m.told(p.t.id, s.msg).text), "clientUserMessageId": s.msg.command},
				func(_ json.RawMessage, err error) { answer <- err }) == nil
		})
		p.m.mu.Unlock()
		if !sent {
			return
		}
		select {
		case err = <-answer:
		case <-time.After(setupWait):
			// Not a word: it is unsure when the turn ends.
			return
		}
		p.m.mu.Lock()
		defer p.m.mu.Unlock()
		var refusal *acp.Error
		switch {
		case err == nil:
			p.m.taken(p.t, s)
		case errors.As(err, &refusal):
			// The turn ended first, or Codex will not add to this one.
			p.m.refused(p.t, s)
		}
	})
}

// imageExtension names an image's file by its type, which is how Codex tells what it reads.
func imageExtension(kind string) string {
	switch kind {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	return ".png"
}

// codexEnd is how a turn ended: Codex's status and its words, or gone when the process ended first.
type codexEnd struct {
	status, message string
	gone            bool
	// limited: the plan's usage limit ended it.
	limited bool
}

// codexWindows are the usage windows of the member's plan, as Codex last said them: only what tells when a limit that
// was reached resets is read, and none of it is kept or logged (decision 0115).
type codexWindows struct {
	Primary   *codexWindow `json:"primary"`
	Secondary *codexWindow `json:"secondary"`
}

type codexWindow struct {
	Used   float64 `json:"usedPercent"`
	Resets int64   `json:"resetsAt"`
}

// resets is when the thread can go on: once every window that is used up has reset. Zero when none is, as for a limit on
// credits or on spending, or when Codex didn't say.
func (w codexWindows) resets() time.Time {
	var last int64
	for _, one := range []*codexWindow{w.Primary, w.Secondary} {
		if one == nil || one.Used < 100 {
			continue
		}
		if one.Resets == 0 {
			return time.Time{}
		}
		last = max(last, one.Resets)
	}
	if last == 0 {
		return time.Time{}
	}
	return time.Unix(last, 0)
}

// full says a window is used up.
func (w codexWindows) full() bool {
	return w.Primary != nil && w.Primary.Used >= 100 || w.Secondary != nil && w.Secondary.Used >= 100
}

// codexSnapshot is one update of the account's limits: its limitId, "" for Codex's own as older ones send.
type codexSnapshot struct {
	ID string `json:"limitId"`
	codexWindows
}

// codexLimits are the windows of each limitId as Codex last said them (MIM-246, decision 0115): two are never mixed, and
// an update with no window erases nothing. Codex 0.180.0 sent "premium" with no window right before the failure, after
// "codex" with the right reset. The turn reads them while the reader takes what Codex still says: each method locks.
type codexLimits struct {
	mu sync.Mutex
	by map[string]codexWindows
}

// take keeps an update: a window it gives replaces that window only.
func (l *codexLimits) take(s codexSnapshot) {
	if s.Primary == nil && s.Secondary == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]codexWindows{}
	}
	known := l.by[s.ID]
	if s.Primary != nil {
		known.Primary = s.Primary
	}
	if s.Secondary != nil {
		known.Secondary = s.Secondary
	}
	l.by[s.ID] = known
}

// full says one window of one limit is used up: what explains the failure.
func (l *codexLimits) full() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.by {
		if w.full() {
			return true
		}
	}
	return false
}

// resets is when the thread can go on: the latest reset of the limits used up, each read on its own. Zero when none is,
// or when one used up says no time.
func (l *codexLimits) resets() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var last time.Time
	for _, w := range l.by {
		if !w.full() {
			continue
		}
		at := w.resets()
		if at.IsZero() {
			return time.Time{}
		}
		if at.After(last) {
			last = at
		}
	}
	return last
}

// codexRead is how long mima waits for `account/rateLimits/read` at a limit no window explains.
const codexRead = 3 * time.Second

// readLimits asks Codex for its limits once, when the turn ended on its plan's limit and no window it said is used up
// (decision 0115): one thread's last figure was 91%, 93 seconds before the failure. No clear answer leaves what was known.
func (p *codexTurn) readLimits() {
	if p.limits.full() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexRead)
	defer cancel()
	var answer struct {
		Limits *codexSnapshot           `json:"rateLimits"`
		ByID   map[string]codexSnapshot `json:"rateLimitsByLimitId"`
	}
	if p.client.Call(ctx, "account/rateLimits/read", map[string]any{}, &answer) != nil {
		return
	}
	if answer.Limits != nil {
		p.limits.take(*answer.Limits)
	}
	for id, s := range answer.ByID {
		s.ID = cmp.Or(s.ID, id)
		p.limits.take(s)
	}
}

// codexLimit is Codex's code for a turn its plan's usage limit ended (app-server schema, 0.180.0): a string, where the
// codes with details are objects.
const codexLimit = `"usageLimitExceeded"`

// codexTurn reads one turn's notifications into entries, and holds what Codex asks for the member.
type codexTurn struct {
	m      *Manager
	t      *thread
	client *acp.Client
	dir    string
	// model is the one the turn runs on, as Codex says when its thread opens, and session its thread's id: what
	// another thread (a subagent's) says is not this turn's.
	model, session string
	calls          map[string]*codexCall
	ended          chan codexEnd
	// gives are the messages sent into the turn, and images the folder of the images of all of them.
	gives  lane
	images string
	// closed is what the turn may not reach, and word its hook's and its profile's own name.
	closed closure
	word   string
	// edits: Codex asks for each edit, and those of the project go ahead.
	edits bool
	// crowded: the permissions last asked for list so much that Codex may not go through it in time.
	crowded bool
	// limits are read by the turn once ended has told: Codex sends them before.
	limits codexLimits
}

type codexCall struct {
	// files are a file change's paths, and diff what it changes in them: what an approval of it shows.
	files []string
	diff  string
	shown bool
}

func (p *codexTurn) end(e codexEnd) {
	select {
	case p.ended <- e:
	default:
	}
}

// openCodex says hello to a `codex app-server` just started.
func openCodex(ctx context.Context, client *acp.Client) error {
	return openCodexWith(ctx, client, nil)
}

// openCodexWith is openCodex with what mima says it can do, nil for nothing.
func openCodexWith(ctx context.Context, client *acp.Client, capabilities map[string]any) error {
	hello := map[string]any{"clientInfo": map[string]string{"name": "mimamori", "title": "Mimamori", "version": "1"}}
	if capabilities != nil {
		hello["capabilities"] = capabilities
	}
	err := setupCall(ctx, client, "initialize", hello, nil)
	if err == nil {
		client.Notify("initialized", nil)
	}
	return err
}

// codexAccount says whether someone is signed in: nil when Codex runs on a provider of its own, which needs no sign-in
// to OpenAI. Who it is is not read (decision 0079).
func codexAccount(ctx context.Context, client *acp.Client) (*bool, error) {
	var account struct {
		Account  json.RawMessage `json:"account"`
		Requires bool            `json:"requiresOpenaiAuth"`
	}
	if err := setupCall(ctx, client, "account/read", map[string]any{}, &account); err != nil {
		return nil, err
	}
	if !account.Requires {
		return nil, nil
	}
	signedIn := len(account.Account) > 0 && string(account.Account) != "null"
	return &signedIn, nil
}

// converse opens the thread and plays the prompt until Codex ends the turn.
func (p *codexTurn) converse(msg message, files []string) (codexEnd, error) {
	ctx, cancel := context.WithTimeout(context.Background(), codexOpening)
	defer cancel()
	// A thread's own permissions are refused without it.
	if err := openCodexWith(ctx, p.client, map[string]any{"experimentalApi": true}); err != nil {
		return codexEnd{}, err
	}
	if signedIn, err := codexAccount(ctx, p.client); err != nil {
		return codexEnd{}, err
	} else if signedIn != nil && !*signedIn {
		return codexEnd{}, errSignedOut
	}
	p.m.mu.Lock()
	session := p.t.state.Session
	p.m.mu.Unlock()
	params := map[string]any{"cwd": p.dir}
	if msg.model != "default" {
		params["model"] = msg.model
	}
	if msg.tools != nil {
		// For this thread as this process holds it: nothing is written in Codex's settings. Its tools ask nobody (decision
		// 0113), and wait for the room's answer.
		server := msg.tools.config()
		names, approved := msg.tools.tools(""), map[string]any{}
		for _, name := range names {
			approved[name] = map[string]string{"approval_mode": "approve"}
		}
		server["enabled_tools"], server["tools"] = names, approved
		server["tool_timeout_sec"] = 120
		params["config"] = map[string]any{"mcp_servers." + msg.tools.name: server}
	}
	var opened codexOpened
	resumed := session != ""
	if !resumed {
		var err error
		if opened, err = p.open(ctx, "thread/start", params, msg.mode); err != nil {
			return codexEnd{}, err
		}
		if opened.Thread.ID == "" {
			return codexEnd{}, shownError(codexNoResult)
		}
		session = opened.Thread.ID
	} else {
		// Its conversation may be gone from the machine: the thread says so, and never goes on as if it were a new one.
		params["threadId"] = session
		var err error
		if opened, err = p.open(ctx, "thread/resume", params, msg.mode); err != nil {
			return codexEnd{}, err
		}
	}
	if model := cut(opened.Model, maxModelID); ValidModel(model) {
		p.model = model
	}
	input := codexInput(files, p.m.told(p.t.id, msg).text)
	p.m.mu.Lock()
	if p.t.stopping || p.m.closing {
		p.m.mu.Unlock()
		return codexEnd{status: "interrupted"}, nil
	}
	if p.t.outruled(msg.mode) {
		p.m.mu.Unlock()
		return codexEnd{}, errOutruled
	}
	// Codex's app server reads no command in a message: it has a call of its own to compact (decision 0111).
	compact := resumed && len(files) == 0 && strings.TrimSpace(msg.text) == "/compact"
	p.t.prompting = true
	if compact {
		// Which takes no notes: they go with the next message.
		p.t.giving = nil
	}
	p.m.prompted(p.t)
	p.session = session
	p.m.mu.Unlock()
	if compact {
		if err := setupCall(ctx, p.client, "thread/compact/start", map[string]any{"threadId": session}, nil); err != nil {
			return codexEnd{}, err
		}
		return <-p.ended, nil
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	turn := map[string]any{"threadId": session, "input": input}
	// Left out for the default: a thread resumed with none runs at the model's own.
	if msg.level != "" {
		turn["effort"] = msg.level
	}
	if n := msg.notes; n != nil {
		// Kept by Codex under its name until another takes its place; none takes it away (seen with 0.180.0).
		context := map[string]any{}
		if n.block != "" {
			context["mimamori-notes"] = map[string]string{"kind": "application", "value": n.block}
		}
		turn["additionalContext"] = context
	}
	// Codex goes through the thread's permissions again here: all the time that is left.
	if err := p.client.Call(ctx, "turn/start", turn, &started); err != nil {
		return codexEnd{}, err
	}
	p.m.mu.Lock()
	p.t.codexTurn = started.Turn.ID
	if p.t.state.Session != session {
		p.t.state.Session = session
		p.m.save(p.t)
	}
	p.m.mark(p.t, started.Turn.ID)
	stopping := p.t.stopping || p.m.closing
	p.m.mu.Unlock()
	if stopping {
		// Stop came while the turn was starting: it is ended now that it has an id.
		p.m.mu.Lock()
		(codex{p.m}).interrupt(p.t)
		p.m.mu.Unlock()
	}
	p.m.mu.Lock()
	p.m.listens(p.t, func(s *steering) { p.steer(session, started.Turn.ID, s) })
	p.m.mu.Unlock()
	return <-p.ended, nil
}

// codexItem is an item of a turn, of any kind: the fields of those mima reads.
type codexItem struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	// An agent's message, or a plan.
	Text string `json:"text"`
	// A command.
	Command  string  `json:"command"`
	Output   *string `json:"aggregatedOutput"`
	ExitCode *int    `json:"exitCode"`
	Status   string  `json:"status"`
	// A file change.
	Changes []struct {
		Path string `json:"path"`
		Kind struct {
			Type string `json:"type"`
			// Where an update also moves the file.
			Moved string `json:"move_path"`
		} `json:"kind"`
		Diff string `json:"diff"`
	} `json:"changes"`
	// An MCP tool's call.
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    *struct {
		Content json.RawMessage `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	// A web search.
	Query string `json:"query"`
	// A user message's, as `turn/steer` was given it.
	ClientID string `json:"clientId"`
}

func (p *codexTurn) Notification(method string, params json.RawMessage) {
	var v struct {
		Thread    string          `json:"threadId"`
		Item      codexItem       `json:"item"`
		RequestID json.RawMessage `json:"requestId"`
		Turn      struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string          `json:"message"`
				Info    json.RawMessage `json:"codexErrorInfo"`
			} `json:"error"`
		} `json:"turn"`
		Limits *codexSnapshot `json:"rateLimits"`
	}
	if json.Unmarshal(params, &v) != nil {
		return
	}
	if method == "account/rateLimits/updated" {
		// The account's, of no thread: each limitId's windows, as last said.
		if v.Limits != nil {
			p.limits.take(*v.Limits)
		}
		return
	}
	p.m.mu.Lock()
	other := p.session == "" || (v.Thread != "" && v.Thread != p.session)
	p.m.mu.Unlock()
	if other {
		return
	}
	if method == "turn/completed" {
		end := codexEnd{status: v.Turn.Status}
		if v.Turn.Error != nil {
			end.message = strings.TrimSpace(v.Turn.Error.Message)
			end.limited = string(v.Turn.Error.Info) == codexLimit
		}
		p.end(end)
		return
	}
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if !p.t.prompting {
		return
	}
	switch method {
	case "turn/started":
		// The turn's id, needed to interrupt it, taken here in the order of the lines: the answer to `turn/start` is read
		// by another goroutine, which what follows it can outrun.
		p.t.codexTurn = v.Turn.ID
	case "item/started", "item/completed":
		switch {
		case v.Item.Type == "mcpToolCall" && p.t.offer != "" && v.Item.Server == p.t.offer && v.Item.Tool == notes.Tool:
			// It offers a note: nobody reads it in the thread (decision 0132).
		case v.Item.Type == "userMessage":
			if s := p.t.sent(v.Item.ClientID); s != nil {
				p.m.taken(p.t, s)
			}
		case method == "item/started":
			p.started(v.Item)
		default:
			p.completed(v.Item)
		}
	case "serverRequest/resolved":
		// Codex no longer waits for an answer to it.
		if len(v.RequestID) > 0 {
			p.m.withdraw(p.t, func(a ask) bool { return bytes.Equal(a.rpc, v.RequestID) })
		}
	}
}

// started shows a call as it begins: before Codex asks about it. Called with the lock held.
func (p *codexTurn) started(item codexItem) {
	if item.ID == "" || len(item.ID) > maxToolID || p.calls[item.ID] != nil {
		return
	}
	c := &codexCall{}
	if item.Type == "fileChange" {
		c.files, c.diff = codexDiff(item)
	}
	p.calls[item.ID] = c
	p.show(item, c)
}

// show emits a call's tool entry, once. Called with the lock held.
func (p *codexTurn) show(item codexItem, c *codexCall) {
	name, summary, input := codexTool(item, p.dir)
	if name == "" || c.shown {
		return
	}
	c.shown = true
	masker := &p.t.masker
	p.m.emit(p.t, Entry{
		Kind:    KindTool,
		At:      stamp(p.m.opts.Now()),
		ID:      item.ID,
		Name:    name,
		Summary: cut(masker.Text(firstLine(summary)), MaxSummary),
		Input:   cut(masker.Text(input), MaxInput),
	})
}

// completed shows a finished item: a reply, a plan, or a call's result. Called with the lock held.
func (p *codexTurn) completed(item codexItem) {
	at := stamp(p.m.opts.Now())
	masker := &p.t.masker
	switch item.Type {
	case "agentMessage":
		if text := strings.Trim(item.Text, "\r\n"); strings.TrimSpace(text) != "" {
			p.m.emit(p.t, Entry{Kind: KindText, At: at, Text: cut(masker.Text(text), MaxText), Model: p.model})
		}
		return
	case "plan":
		if text := strings.TrimSpace(item.Text); text != "" {
			p.m.emit(p.t, Entry{Kind: KindPlan, At: at, Text: cut(masker.Text(text), MaxText)})
		}
		return
	}
	if item.ID == "" || len(item.ID) > maxToolID {
		return
	}
	c := p.calls[item.ID]
	if c == nil {
		c = &codexCall{}
		if item.Type == "fileChange" {
			c.files, c.diff = codexDiff(item)
		}
		p.calls[item.ID] = c
	}
	p.show(item, c)
	if !c.shown {
		return
	}
	delete(p.calls, item.ID)
	p.m.withdraw(p.t, func(a ask) bool { return a.call == item.ID })
	output, failed := codexOutput(item)
	p.m.emit(p.t, Entry{Kind: KindToolResult, At: at, ID: item.ID, Output: cutMarked(masker.Text(output), MaxOutput), IsError: failed})
}

// codexTool is an item as a call: the name Mimamori knows it by, its line, and its input as compact JSON. No name: an
// item that is no call.
func codexTool(item codexItem, dir string) (name, summary, input string) {
	compact := func(v any) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	switch item.Type {
	case "commandExecution":
		return "Bash", item.Command, compact(map[string]string{"command": item.Command})
	case "fileChange":
		files, _ := codexDiff(item)
		if len(files) == 0 {
			return "", "", ""
		}
		name = "Edit"
		if added := codexAdds(item); added {
			name = "Write"
		}
		summary = relative(files[0], dir)
		if len(files) > 1 {
			summary += fmt.Sprintf(" and %d more", len(files)-1)
		}
		return name, summary, compact(map[string]any{"file_path": files[0], "files": files})
	case "mcpToolCall":
		if item.Server == "" || item.Tool == "" {
			return "", "", ""
		}
		args := "{}"
		var buf bytes.Buffer
		if json.Compact(&buf, item.Arguments) == nil && buf.Len() > 0 && buf.Bytes()[0] == '{' {
			args = buf.String()
		}
		return cut("mcp__"+item.Server+"__"+item.Tool, maxToolName), "", args
	case "webSearch":
		return "WebSearch", item.Query, compact(map[string]string{"query": item.Query})
	}
	return "", "", ""
}

// codexAdds says whether a file change only adds files.
func codexAdds(item codexItem) bool {
	for _, change := range item.Changes {
		if change.Kind.Type != "add" {
			return false
		}
	}
	return len(item.Changes) > 0
}

// codexDiff is a file change's paths, and its diffs as one text. What it changes in a .env file stays on the machine.
func codexDiff(item codexItem) ([]string, string) {
	var files, diffs []string
	for _, change := range item.Changes {
		if change.Path == "" {
			continue
		}
		files = append(files, change.Path)
		if change.Kind.Moved != "" {
			files = append(files, change.Kind.Moved)
		}
		diff := change.Diff
		if isEnvFile(change.Path) || isEnvFile(change.Kind.Moved) {
			diff = "(what changes in a .env file is not shown)"
		}
		diffs = append(diffs, change.Path+"\n"+strings.TrimRight(diff, "\n"))
	}
	return files, strings.Join(diffs, "\n\n")
}

// codexOutput is a finished call's text, and whether it failed.
func codexOutput(item codexItem) (string, bool) {
	failed := item.Status == "failed" || item.Status == "declined"
	switch item.Type {
	case "commandExecution":
		output := ""
		if item.Output != nil {
			output = *item.Output
		}
		return output, failed || (item.ExitCode != nil && *item.ExitCode != 0)
	case "fileChange":
		_, diff := codexDiff(item)
		return diff, failed
	case "mcpToolCall":
		if item.Error != nil {
			return item.Error.Message, true
		}
		if item.Result != nil {
			return resultText(item.Result.Content), failed
		}
	}
	return "", failed
}

// Request is Codex asking for an approval, or asking the member something.
func (p *codexTurn) Request(id json.RawMessage, method string, params json.RawMessage) bool {
	rpc := append(json.RawMessage(nil), id...)
	var v struct {
		Item      string `json:"itemId"`
		Command   string `json:"command"`
		Dir       string `json:"cwd"`
		Reason    string `json:"reason"`
		Root      string `json:"grantRoot"`
		Questions []struct {
			ID       string `json:"id"`
			Header   string `json:"header"`
			Question string `json:"question"`
			Other    bool   `json:"isOther"`
			Secret   bool   `json:"isSecret"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(params, &v)
	files, diff, closed := []string(nil), "", false
	switch method {
	case "item/commandExecution/requestApproval":
		closed = p.reaches(v.Command, v.Dir, nil)
	case "item/fileChange/requestApproval":
		p.m.mu.Lock()
		if c := p.calls[v.Item]; c != nil {
			files, diff = c.files, c.diff
		}
		p.m.mu.Unlock()
		closed = p.reaches("", "", files)
	}
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	t := p.t
	waiting := t.prompting && !t.stopping && !p.m.closing
	a := ask{rpc: rpc, call: v.Item, reason: v.Reason}
	switch method {
	case "item/commandExecution/requestApproval":
		if !waiting {
			refuseCodex(p.client, a)
			return true
		}
		command := v.Command
		if closed {
			p.client.Respond(rpc, map[string]string{"decision": "decline"})
			return true
		}
		a.tool = "Bash"
		a.input, _ = json.Marshal(map[string]string{"command": command})
		a.request = func(*mask.Masker) string { return command }
	case "item/fileChange/requestApproval":
		if !waiting {
			refuseCodex(p.client, a)
			return true
		}
		switch {
		case closed:
			p.client.Respond(rpc, map[string]string{"decision": "decline"})
			return true
		case p.edits && v.Root == "" && inProject(files, p.dir):
			p.client.Respond(rpc, map[string]string{"decision": "accept"})
			return true
		}
		a.tool = "Edit"
		a.input, _ = json.Marshal(map[string]any{"file_path": strings.Join(files, ", ")})
		a.request = func(*mask.Masker) string {
			if diff == "" {
				return "Change files"
			}
			return diff
		}
	case "item/tool/requestUserInput":
		if !waiting || len(v.Questions) == 0 || len(v.Questions) > MaxQuestions {
			refuseCodex(p.client, ask{rpc: rpc, questions: []Question{}})
			return true
		}
		for _, q := range v.Questions {
			text := strings.TrimSpace(q.Question)
			if header := strings.TrimSpace(q.Header); header != "" && header != text {
				text = strings.TrimSpace(header + "\n\n" + text)
			}
			if q.Secret {
				p.m.opts.Log("thread %s: Codex asked for a secret", t.id)
				p.m.emit(t, Entry{Kind: KindText, At: stamp(p.m.opts.Now()), Text: codexSecret, Model: p.model})
				refuseCodex(p.client, ask{rpc: rpc, questions: []Question{}})
				return true
			}
			if q.ID == "" || text == "" || len(q.Options) > MaxOptions {
				refuseCodex(p.client, ask{rpc: rpc, questions: []Question{}})
				return true
			}
			question := Question{Question: cut(text, MaxQuestion), Options: []Option{}}
			for _, option := range q.Options {
				if strings.TrimSpace(option.Label) == "" || Length(option.Label) > MaxLabel {
					refuseCodex(p.client, ask{rpc: rpc, questions: []Question{}})
					return true
				}
				question.Options = append(question.Options, Option{Label: option.Label, Description: cut(option.Description, MaxDescribed)})
			}
			a.questions = append(a.questions, question)
			a.fields = append(a.fields, field{name: q.ID})
		}
	case "item/permissions/requestApproval":
		// More room for the sandbox: Mimamori shows no such request yet, so none is granted.
		p.client.Respond(rpc, map[string]any{"permissions": map[string]any{}})
		return true
	case "mcpServer/elicitation/request":
		p.client.Respond(rpc, map[string]string{"action": "decline"})
		return true
	default:
		return false
	}
	a.id = newAskID()
	t.asks = append(t.asks, a)
	if len(t.asks) == 1 {
		p.m.showAsk(t)
	}
	return true
}

// codexAside are the efforts that change how Codex works, not only how hard it thinks: it hands work to other agents,
// whose doings `mima` shows nothing of, or keeps going. Never offered (decision 0109).
var codexAside = []string{"ultra", "persistent"}

// probeCodex asks the app server who is signed in and which models it offers, with no thread: it spends none of the
// member's quota and leaves nothing behind.
func probeCodex(ctx context.Context, home string, find func() (string, error)) MachineAgent {
	agent := MachineAgent{Agent: AgentCodex, Models: []AgentModel{}}
	path, err := find()
	if err != nil {
		return agent
	}
	agent.Installed, agent.unsaid = true, true
	asked := exec.CommandContext(ctx, path, "--version")
	asked.WaitDelay = time.Second
	asAgent(asked)
	if out, err := asked.Output(); err == nil {
		// "codex-cli 0.179.0".
		if words := strings.Fields(string(out)); len(words) > 0 {
			agent.Version = version(words[len(words)-1])
		}
	}
	dir := filepath.Join(credentials.Dir(home), "agents")
	if os.MkdirAll(dir, 0o700) != nil {
		return agent
	}
	client, stop, err := codexServer(path, dir)
	if err != nil {
		return agent
	}
	defer stop()
	if openCodex(ctx, client) != nil {
		return agent
	}
	if signedIn, err := codexAccount(ctx, client); err == nil {
		agent.SignedIn = signedIn
	}
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Name    string `json:"displayName"`
			Hidden  bool   `json:"hidden"`
			Default bool   `json:"isDefault"`
			Efforts []struct {
				Name string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if setupCall(ctx, client, "model/list", map[string]any{"limit": MaxAgentModels * 2}, &list) != nil {
		return agent
	}
	agent.unsaid = false
	seen := map[string]bool{}
	levels := map[string][]string{}
	for _, model := range list.Data {
		var names []string
		for _, effort := range model.Efforts {
			if !slices.Contains(codexAside, effort.Name) {
				names = append(names, effort.Name)
			}
		}
		levels[model.ID] = levelsNamed(names...)
	}
	add := func(id, name string) {
		name = cut(strings.TrimSpace(name), maxModelName)
		if name == "" {
			name = id
		}
		if seen[id] || !ValidModel(id) || len(agent.Models) == MaxAgentModels {
			return
		}
		seen[id] = true
		agent.Models = append(agent.Models, AgentModel{ID: id, Name: name, Levels: levels[id]})
	}
	// Codex's own default first: a thread on Default runs on it.
	for _, model := range list.Data {
		if model.Default && !model.Hidden {
			add(model.ID, model.Name)
		}
	}
	for _, model := range list.Data {
		if !model.Hidden {
			add(model.ID, model.Name)
		}
	}
	return agent
}

// codexServer starts an app server in dir, asked nothing yet. stop ends it.
func codexServer(path, dir string) (client *acp.Client, stop func(), err error) {
	cmd := exec.Command(path, "app-server")
	cmd.Dir = dir
	return talkTo(cmd)
}

// talkTo starts a JSON-RPC server that is given no prompt; stop ends it.
func talkTo(cmd *exec.Cmd) (client *acp.Client, stop func(), err error) {
	cmd.WaitDelay = time.Second
	asAgent(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	afterStart(cmd)
	in := feed(stdin)
	client = acp.New(in.send, silent{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(out)
		for {
			line, err := reader.ReadBytes('\n')
			client.Read(line)
			if err != nil {
				client.Close()
				_ = cmd.Wait()
				release(cmd)
				return
			}
		}
	}()
	return client, func() {
		in.close()
		select {
		case <-done:
		case <-time.After(stopGrace):
			killTree(cmd, done)
		}
	}, nil
}
