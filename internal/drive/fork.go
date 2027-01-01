package drive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// How each agent copies its conversation up to a place (decision 0116, whose trials say why each proof is there). None
// of them has its files written by mima, and what is copied from stays whole.

// errNoPlace is an agent that does not know the place, or does not say so of one that can't exist: it would keep in the
// copy what the member took back.
var errNoPlace = errors.New("the place is not known")

// errStays is a version of OpenCode whose copies take the whole conversation (decision 0107).
var errStays = errors.New("this version can't go back")

// codeOf is why a copy was not made, without a word of the agent's.
func codeOf(err error) string {
	var refusal *acp.Error
	switch {
	case errors.Is(err, errNoPlace):
		return err.Error()
	case errors.As(err, &refusal):
		return fmt.Sprintf("refused with %d", refusal.Code)
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer"
	case errors.Is(err, acp.ErrClosed):
		return "the agent ended"
	}
	return "it failed"
}

// Claude Code: the uuid of the last message of its transcript. The copy is made as the next turn starts.

// claudeSession is the session a Claude Code thread is in: its own id, until it goes back.
func claudeSession(t *thread, st state) string {
	if st.Session != "" {
		return st.Session
	}
	return t.id
}

// claudeSource is what the thread's session is still to be copied from, nil for none.
func (m *Manager) claudeSource(t *thread, st state) *place {
	from := st.Fork
	if from == nil && st.Resume != "" && st.Session == "" {
		from = &place{Session: st.Resume}
	}
	// A copy made by a daemon that ended before Claude Code's first line is on disk: it is resumed (decision 0099).
	if st.Started || from == nil || m.transcript(claudeSession(t, st)) != "" {
		return nil
	}
	return from
}

// claudeMessages are the uuids of the messages of a session's transcript, without its subagents', in order.
func (m *Manager) claudeMessages(session string) []string {
	file := m.transcript(session)
	if file == "" {
		return nil
	}
	var all []string
	_ = chat.EachLine(file, func(raw []byte) {
		var l struct {
			Type      string `json:"type"`
			UUID      string `json:"uuid"`
			Sidechain bool   `json:"isSidechain"`
		}
		if json.Unmarshal(raw, &l) == nil && (l.Type == "user" || l.Type == "assistant") && !l.Sidechain && ValidID(l.UUID) {
			all = append(all, l.UUID)
		}
	})
	return all
}

func (d claude) here(t *thread, st state, _ place) place {
	session := claudeSession(t, st)
	if from := d.m.claudeSource(t, st); from != nil {
		if from.At != "" {
			return *from
		}
		session = from.Session
	} else if !st.Started && d.m.transcript(session) == "" {
		return place{Fresh: true}
	}
	all := d.m.claudeMessages(session)
	if len(all) == 0 {
		return place{}
	}
	return place{Session: session, At: all[len(all)-1]}
}

func (d claude) fork(_ context.Context, _ *thread, _ string, p place) (string, bool, error) {
	if !slices.Contains(d.m.claudeMessages(p.Session), p.At) {
		return "", false, errNoPlace
	}
	return newUUID(), false, nil
}

// Codex: the id of the prompt's own turn, which the copy ends before.

func (d codex) here(_ *thread, st state, _ place) place {
	if st.Session == "" {
		return place{Fresh: true}
	}
	// Its turn's id comes once it starts (mark).
	return place{Session: st.Session}
}

// mark names the place of the running turn's prompt. Called with the lock held.
func (m *Manager) mark(t *thread, at string) {
	i := len(t.points.List) - 1
	if at == "" || i < 0 || !t.points.List[i].Open || t.points.List[i].Place.Fresh {
		return
	}
	t.points.List[i].Place.At = at
	m.savePoints(t)
}

func (d codex) fork(ctx context.Context, _ *thread, dir string, p place) (string, bool, error) {
	path, err := d.m.opts.Codex()
	if err != nil {
		return "", true, err
	}
	client, stop, err := codexServer(path, dir)
	if err != nil {
		return "", true, err
	}
	defer stop()
	// beforeTurnId is refused without it.
	if err := openCodexWith(ctx, client, map[string]any{"experimentalApi": true}); err != nil {
		return "", true, err
	}
	// The next turn sets the policy, the permissions and the model of its own (decision 0121): nothing runs here.
	var made codexOpened
	way := legacyWay("on-request", "read-only")
	params := map[string]any{"threadId": p.Session, "beforeTurnId": p.At, "cwd": dir, "config": codexMemoryOff}
	maps.Copy(params, way.params)
	err = setupCall(ctx, client, "thread/fork", params, &made)
	if err == nil && !way.took(made) {
		err = shownError(codexLoose)
	}
	if err == nil && (made.Thread.ID == "" || made.Thread.ID == p.Session) {
		err = errNoPlace
	}
	return made.Thread.ID, true, err
}

// Antigravity: the id of its last message.

func (d antigravity) here(_ *thread, st state, noted place) place { return named(st, noted) }

// named is the place an agent named as it went.
func named(st state, noted place) place {
	switch {
	case st.Session == "":
		return place{Fresh: true}
	case noted.Fresh:
		return place{}
	}
	return noted
}

// agyBadParams is how agy refuses a message it does not know.
const agyBadParams = -32602

func (d antigravity) fork(ctx context.Context, t *thread, dir string, p place) (string, bool, error) {
	path, err := d.m.opts.Antigravity()
	if err != nil {
		return "", true, err
	}
	cmd := exec.Command(path, "acp")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), ThreadEnv+"="+t.id)
	client, stop, err := talkTo(cmd)
	if err != nil {
		return "", true, err
	}
	defer stop()
	if _, err := openAntigravity(ctx, client); err != nil {
		return "", true, err
	}
	ask := func(at string) (string, error) {
		var made agySession
		err := setupCall(ctx, client, "session/fork", map[string]any{"sessionId": p.Session, "cwd": dir, "mcpServers": []any{},
			"_meta": map[string]any{"jetbrains": map[string]any{"air": map[string]any{"fork": map[string]any{"messageId": at}}}}}, &made)
		return made.ID, err
	}
	// An agy that does not read the place copies everything, without a word: it must refuse one that can't exist.
	_, err = ask("mimamori-nowhere")
	if err == nil {
		return "", true, errNoPlace
	}
	var refusal *acp.Error
	if !errors.As(err, &refusal) || refusal.Code != agyBadParams {
		return "", true, err
	}
	copied, err := ask(p.At)
	if err == nil && (copied == "" || copied == p.Session) {
		err = errNoPlace
	}
	return copied, true, err
}

// OpenCode: the id of one of the last turn's messages. Its ACP copies whole conversations only: the server of the same
// program is run for the copy alone, on this machine's own address and behind a password of one use.

func (d openCode) here(_ *thread, st state, noted place) place { return named(st, noted) }

var openCodeListens = regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`)

func (d openCode) fork(ctx context.Context, _ *thread, _ string, p place) (string, bool, error) {
	path, err := d.m.opts.OpenCode()
	if err != nil {
		return "", true, err
	}
	// A folder of its own: no project of the member's is opened.
	dir := filepath.Join(credentials.Dir(d.m.opts.Home), "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", true, err
	}
	if openCodeOther(openCodeAsked(ctx, path, dir)) {
		return "", true, errStays
	}
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	password := hex.EncodeToString(raw[:])
	cmd := exec.Command(path, "serve", "--hostname", "127.0.0.1", "--port", "0", "--pure")
	cmd.Dir, cmd.Env = dir, openCodeEnv("OPENCODE_SERVER_PASSWORD="+password)
	base, stop, err := listening(ctx, cmd)
	if err != nil {
		return "", true, err
	}
	defer stop()
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	ask := func(method, path string, body, result any) error {
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, method, base+"/session/"+url.PathEscape(p.Session)+path, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.SetBasicAuth("opencode", password)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK {
			return errNoPlace
		}
		return json.NewDecoder(res.Body).Decode(result)
	}
	var list []struct {
		Info struct {
			ID   string `json:"id"`
			Role string `json:"role"`
		} `json:"info"`
	}
	if err := ask(http.MethodGet, "/message", nil, &list); err != nil {
		return "", true, err
	}
	// It answers a message it does not know with a copy of everything: the place is looked for first.
	at := -1
	for i, one := range list {
		if one.Info.ID == p.At {
			at = i
		}
	}
	if at < 0 {
		return "", true, errNoPlace
	}
	body := map[string]string{}
	for _, one := range list[at+1:] {
		if one.Info.Role == "user" {
			body["messageID"] = one.Info.ID
			break
		}
	}
	var made struct {
		ID string `json:"id"`
	}
	err = ask(http.MethodPost, "/fork", body, &made)
	if err == nil && (made.ID == "" || made.ID == p.Session) {
		err = errNoPlace
	}
	return made.ID, true, err
}

// listening starts a server and returns its address once it says it, and what ends it.
func listening(ctx context.Context, cmd *exec.Cmd) (string, func(), error) {
	reader, writer := io.Pipe()
	cmd.Stdout, cmd.Stderr = writer, writer
	cmd.WaitDelay = time.Second
	asAgent(cmd)
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	afterStart(cmd)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		release(cmd)
		_ = writer.Close()
		close(done)
	}()
	found := make(chan string, 1)
	go func() {
		lines := bufio.NewReader(reader)
		for {
			line, err := lines.ReadString('\n')
			if address := openCodeListens.FindString(line); address != "" {
				select {
				case found <- address:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	stop := func() { killTree(cmd, done) }
	select {
	case address := <-found:
		return address, stop, nil
	case <-done:
		return "", nil, acp.ErrClosed
	case <-ctx.Done():
		stop()
		return "", nil, ctx.Err()
	}
}
