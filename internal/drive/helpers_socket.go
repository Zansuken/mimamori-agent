package drive

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// How a lead's agent reaches this daemon (decision 0113): an MCP server of its own turn, `mima helpers`, which speaks to
// a Unix domain socket in ~/.mimamori, a folder only its user can open. No port is opened. The key it speaks with is
// random, names the lead, and ends with the turn.

// HelpersSocketEnv and HelpersKeyEnv are how `mima helpers` knows where to speak, and for which turn.
const (
	HelpersSocketEnv = "MIMA_HELPERS_SOCKET"
	HelpersKeyEnv    = "MIMA_HELPERS_KEY"
)

// maxCall bounds a call on the socket: MaxText in the longest UTF-8, escaped.
const maxCall = 2 << 20

// socketCall is one line on the socket, and socketReply the line that answers it.
type socketCall struct {
	Key string `json:"key"`
	HelperCall
}

type socketReply struct {
	Text   string `json:"text"`
	Failed bool   `json:"failed,omitempty"`
}

// toolServer is the MCP server a turn's agent is given. Its name is random and lasts the turn, as its key does: no file
// can name another server the same beforehand.
type toolServer struct {
	name, command string
	args          []string
	env           map[string]string
	// list are its tools, and offers says offer_note is among them (memory_offer.go).
	list   []helperTool
	offers bool
	// file is Claude Code's --mcp-config, removed with the turn; or what names the folder Antigravity keeps for the
	// server, so that it goes even when this daemon dies first (dropAgy).
	file string
}

// tools are the names an agent gives the server's tools, each after prefix. A gate lets these through, and nothing else.
func (s *toolServer) tools(prefix string) []string {
	names := make([]string, len(s.list))
	for i, tool := range s.list {
		names[i] = prefix + tool.name
	}
	return names
}

// mcpTools are they as Claude Code and Pi name them.
func (s *toolServer) mcpTools() []string { return s.tools("mcp__" + s.name + "__") }

// acp is the server as ACP's session/new and session/resume take it; none for nil.
func (s *toolServer) acp() []any {
	if s == nil {
		return []any{}
	}
	env := []any{}
	for _, name := range []string{HelpersSocketEnv, HelpersKeyEnv} {
		env = append(env, map[string]string{"name": name, "value": s.env[name]})
	}
	return []any{map[string]any{"name": s.name, "command": s.command, "args": s.args, "env": env}}
}

// config is the server as a settings file writes it.
func (s *toolServer) config() map[string]any {
	return map[string]any{"command": s.command, "args": s.args, "env": s.env}
}

type toolSocket struct {
	path   string
	listen net.Listener
	cancel context.CancelFunc
}

func (m *Manager) helpersDir() string { return filepath.Join(credentials.Dir(m.opts.Home), "helpers") }

func random(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// newUUID is a random UUID, version 4.
func newUUID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	s := hex.EncodeToString(raw[:])
	return strings.Join([]string{s[:8], s[8:12], s[12:16], s[16:20], s[20:]}, "-")
}

// openTools listens on the socket, once. Called with the lock held.
func (m *Manager) openTools() (*toolSocket, error) {
	if m.tools != nil {
		return m.tools, nil
	}
	if m.closing {
		return nil, errors.New("closing")
	}
	// What a daemon that died left there names keys of turns that are over.
	dir := m.helpersDir()
	left, _ := os.ReadDir(dir)
	for _, one := range left {
		m.dropAgy(one.Name())
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	folder, path, ok := m.socketPlace()
	if !ok {
		return nil, errNoSocketPlace
	}
	if folder != "" {
		if err := makeSocketFolder(folder); err != nil {
			return nil, err
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listen, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listen.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.tools = &toolSocket{path: path, listen: listen, cancel: cancel}
	go func() {
		for {
			conn, err := listen.Accept()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			go m.serveCall(ctx, conn)
		}
	}()
	return m.tools, nil
}

// closeTools stops listening. Called with the lock held.
func (m *Manager) closeTools() {
	if m.tools == nil {
		return
	}
	m.tools.cancel()
	_ = m.tools.listen.Close()
	m.tools = nil
}

// serveCall answers the one call of a connection.
func (m *Manager) serveCall(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, maxCall)).ReadBytes('\n')
	if err != nil {
		return
	}
	var call socketCall
	if json.Unmarshal(line, &call) != nil {
		return
	}
	reply := m.callHelpers(ctx, call.Key, call.HelperCall)
	raw, _ := json.Marshal(socketReply(reply))
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, _ = conn.Write(append(raw, '\n'))
}

// askSocket is a call from the other side: `mima helpers`.
func askSocket(path, key string, call HelperCall) (helperReply, error) {
	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		return helperReply{}, err
	}
	defer func() { _ = conn.Close() }()
	raw, _ := json.Marshal(socketCall{key, call})
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return helperReply{}, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(askWait + gitTime + 10*time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return helperReply{}, err
	}
	var reply socketReply
	err = json.Unmarshal(line, &reply)
	return helperReply(reply), err
}

var toolName = regexp.MustCompile(`^mimamori_[0-9a-f]{8}$`)

// dropAgy removes the folder where Antigravity keeps the descriptions of a server's tools, which it leaves behind for
// each name it sees. Only a name of a turn's server is taken.
func (m *Manager) dropAgy(server string) bool {
	return toolName.MatchString(server) && os.RemoveAll(filepath.Join(m.opts.Home, ".gemini", "antigravity-cli", "mcp", server)) == nil
}

// giveTools makes the MCP server of a turn whose agent may ask for helpers or offer a note; nil for any other turn, or
// when it can't be made: the turn then runs without.
func (m *Manager) giveTools(t *thread, msg message) *toolServer {
	m.mu.Lock()
	defer m.mu.Unlock()
	leads, offers := msg.helpers && canLead(t), canOffer(t, msg)
	if !leads && !offers || t.stopping || m.closing {
		return nil
	}
	socket, err := m.openTools()
	if err != nil {
		// An error of the system names paths: none is logged.
		m.opts.Log("thread %s: no tools: the socket could not be opened", t.id)
		return nil
	}
	program, err := os.Executable()
	if err != nil {
		m.opts.Log("thread %s: no tools: this program could not be found", t.id)
		return nil
	}
	name, key := "mimamori_"+random(4), random(32)
	args, what := []string{"helpers"}, ""
	switch {
	case offers && leads:
		what = serveBoth
	case offers:
		what = serveOffer
	}
	if what != "" {
		args = append(args, what)
	}
	list, _ := toolsServed(what)
	tools := &toolServer{name: name, command: program, args: args, list: list, offers: offers,
		env: map[string]string{HelpersSocketEnv: socket.path, HelpersKeyEnv: key}}
	var raw []byte
	switch agentOf(t) {
	case AgentClaude:
		raw, _ = json.Marshal(map[string]any{"mcpServers": map[string]any{name: tools.config()}})
		tools.file = filepath.Join(m.helpersDir(), random(8)+".json")
	case AgentAntigravity:
		tools.file = filepath.Join(m.helpersDir(), name)
	}
	if tools.file != "" {
		if err := writeAtomic(m.helpersDir(), tools.file, raw); err != nil {
			m.opts.Log("thread %s: no tools: the turn's file could not be written", t.id)
			return nil
		}
	}
	t.key, t.leads, t.offered, t.offer = key, leads, false, ""
	if offers {
		t.offer = name
	}
	m.keys[key] = t.id
	return tools
}

// takeTools ends the key with its turn, and what its agent still waited on.
func (m *Manager) takeTools(t *thread, tools *toolServer) {
	if tools == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, t.key)
	t.key, t.leads, t.offer, t.partsRead = "", false, "", nil
	m.resolveAll(t, turnOver)
	t.endOffer(false)
	if tools.file != "" && (agentOf(t) != AgentAntigravity || m.dropAgy(tools.name)) {
		_ = os.Remove(tools.file)
	}
}
