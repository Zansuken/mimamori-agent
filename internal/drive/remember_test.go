package drive

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Fake agents that remember, for the tests of going back (decision 0116): with MIMA_FAKE_REMEMBERS set to a home folder,
// each keeps its conversations there and answers a prompt that starts with "do" with every prompt it knows. They copy a
// conversation as the real ones were seen to, faults included.

const remembersEnv = "MIMA_FAKE_REMEMBERS"

// remember makes the setup's fake agents remember.
func (s *setup) remember() *setup {
	s.t.Setenv(remembersEnv, s.home)
	return s
}

// act does what a prompt says, "do write a.txt one; remove b.txt; know PLUM", in the turn's folder.
func act(dir, prompt string) {
	for step := range strings.SplitSeq(strings.TrimPrefix(prompt, "do "), "; ") {
		words := strings.SplitN(step, " ", 3)
		switch {
		case words[0] == "write" && len(words) == 3:
			path := filepath.Join(dir, words[1])
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, []byte(words[2]+"\n"), 0o644)
		case words[0] == "remove":
			_ = os.Remove(filepath.Join(dir, words[1]))
		case words[0] == "commit":
			_ = exec.Command("git", "-C", dir, "add", "-A").Run()
			_ = exec.Command("git", "-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-qm", "work").Run()
		case words[0] == "wait":
			until(filepath.Join(os.Getenv(remembersEnv), "go"))
		}
	}
}

func flagOf(name string) string {
	if i := slices.Index(os.Args, name); i >= 0 && i+1 < len(os.Args) {
		return os.Args[i+1]
	}
	return ""
}

func transcriptOf(home, session string) string {
	return filepath.Join(home, ".claude", "projects", "x", session+".jsonl")
}

// claudeRemembers plays a turn of Claude Code, whose memory is its transcript.
func claudeRemembers(dir, prompt string) int {
	home := os.Getenv(remembersEnv)
	session := sessionOf(os.Args)
	from := session
	if slices.Contains(os.Args, "--fork-session") {
		from = flagOf("--resume")
	}
	raw, _ := os.ReadFile(transcriptOf(home, from))
	var lines []string
	known := ""
	at, found := flagOf("--resume-session-at"), false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l struct {
			Type string `json:"type"`
			UUID string `json:"uuid"`
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(line), &l) != nil {
			continue
		}
		lines = append(lines, line)
		if l.Type == "user" {
			known += l.Text + "|"
		}
		if at != "" && l.UUID == at {
			found = true
			break
		}
	}
	if os.Getenv("MIMA_FAKE_CLAUDE_HANGS") != "" {
		until(filepath.Join(home, "go"))
	}
	if at != "" && !found || os.Getenv("MIMA_FAKE_CLAUDE_NOCOPY") != "" && at != "" {
		fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"session_id":"` + newUUID() + `"}`)
		return 1
	}
	fmt.Println(`{"type":"system","subtype":"init","session_id":"` + session + `"}`)
	act(dir, prompt)
	known += prompt
	// The time says what is counted: a copy's lines keep theirs.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	lines = append(lines, fmt.Sprintf(`{"type":"user","uuid":"%s","timestamp":"%s","text":%s}`, newUUID(), now, quote(prompt)),
		fmt.Sprintf(`{"type":"assistant","uuid":"%s","isSidechain":true}`, newUUID()),
		fmt.Sprintf(`{"type":"assistant","uuid":"%s","timestamp":"%s"}`, newUUID(), now), `{"type":"summary"}`)
	_ = os.MkdirAll(filepath.Dir(transcriptOf(home, session)), 0o700)
	_ = os.WriteFile(transcriptOf(home, session), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	fmt.Println(`{"type":"assistant","session_id":"` + session + `","message":{"model":"claude-haiku-5-5","content":[{"type":"text","text":` + quote(known) + `}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"` + session + `"}`)
	return 0
}

// memo is a message a fake agent remembers. ID is its own, or its turn's for Codex.
type memo struct{ ID, Role, Text string }

func memoryPath(home string) string { return filepath.Join(home, "memory.json") }

func memories(home string) map[string][]memo {
	all := map[string][]memo{}
	raw, _ := os.ReadFile(memoryPath(home))
	_ = json.Unmarshal(raw, &all)
	return all
}

func keepMemories(all map[string][]memo) {
	raw, _ := json.Marshal(all)
	_ = os.WriteFile(memoryPath(os.Getenv(remembersEnv)), raw, 0o600)
}

// opens is a new conversation holding these messages.
func opens(prefix string, held []memo) string {
	all := memories(os.Getenv(remembersEnv))
	session := fmt.Sprintf("%s%d", prefix, len(all)+1)
	all[session] = held
	keepMemories(all)
	return session
}

// remembers takes a prompt in and returns what the agent now knows, and the id of its answer.
func remembers(dir, session, prompt string) (string, string) {
	all := memories(os.Getenv(remembersEnv))
	act(dir, prompt)
	n := len(all[session])
	answer := fmt.Sprintf("step-%d", n+1)
	all[session] = append(all[session], memo{fmt.Sprintf("step-%d", n), "user", prompt}, memo{answer, "assistant", "ok"})
	keepMemories(all)
	var known []string
	for _, m := range all[session] {
		if m.Role == "user" {
			known = append(known, m.Text)
		}
	}
	return strings.Join(known, "|"), answer
}

func sessionIn(params json.RawMessage) string {
	var v struct {
		Session string `json:"sessionId"`
		Thread  string `json:"threadId"`
	}
	_ = json.Unmarshal(params, &v)
	return v.Session + v.Thread
}

func (f *fakeAgy) remembers(line agyLine, text string, answer func(string)) {
	if strings.HasPrefix(text, "do silent") {
		f.call("tool_call", "c1", "run_command", gitPush, "completed", "")
		answer(`{"stopReason":"end_turn"}`)
		return
	}
	known, step := remembers(f.dir, sessionIn(line.Params), text)
	f.text(step, known)
	answer(`{"stopReason":"end_turn"}`)
}

// forks is `session/fork`: an unknown message is refused, and the key written elsewhere copies everything without a word.
func (f *fakeAgy) forks(line agyLine, answer func(string), refuse func(int, string)) {
	var v struct {
		Meta struct {
			Jetbrains struct {
				Air struct {
					Fork struct {
						Message string `json:"messageId"`
					} `json:"fork"`
				} `json:"air"`
			} `json:"jetbrains"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(line.Params, &v)
	held := memories(os.Getenv(remembersEnv))[sessionIn(line.Params)]
	at := v.Meta.Jetbrains.Air.Fork.Message
	if os.Getenv("MIMA_FAKE_AGY_BROKEN") == "deaf" {
		at = ""
	}
	if at != "" {
		i := slices.IndexFunc(held, func(m memo) bool { return m.ID == at })
		if i < 0 {
			refuse(-32602, "Unknown message")
			return
		}
		held = held[:i+1]
	}
	answer(`{"sessionId":"` + opens("agy-", held) + `"}`)
}

func (f *fakeCodex) remembers(line agyLine, text string, answer func(string)) {
	session := sessionIn(line.Params)
	turn := fmt.Sprintf("%s-turn-%d", session, len(memories(os.Getenv(remembersEnv))[session]))
	answer(`{"turn":{"id":"` + turn + `","status":"inProgress","items":[]}}`)
	f.notify("turn/started", `{"threadId":"`+session+`","turn":{"id":"`+turn+`"}}`)
	known, _ := remembers(f.dir, session, text)
	all := memories(os.Getenv(remembersEnv))
	for i := range all[session][len(all[session])-2:] {
		all[session][len(all[session])-2+i].ID = turn
	}
	keepMemories(all)
	f.notify("item/completed", `{"threadId":"`+session+`","turnId":"`+turn+`","item":{"type":"agentMessage","id":"m","text":`+quote(known)+`}}`)
	f.notify("turn/completed", `{"threadId":"`+session+`","turn":{"id":"`+turn+`","status":"completed","error":null,"items":[]}}`)
}

func (f *fakeCodex) forks(line agyLine, experimental bool, answer func(string), refuse func(int, string)) {
	var v struct {
		Before string `json:"beforeTurnId"`
	}
	_ = json.Unmarshal(line.Params, &v)
	held := memories(os.Getenv(remembersEnv))[sessionIn(line.Params)]
	i := slices.IndexFunc(held, func(m memo) bool { return m.ID == v.Before })
	switch {
	case !experimental:
		refuse(-32600, "beforeTurnId requires the experimentalApi capability")
	case i < 0:
		refuse(-32600, "turn not found")
	default:
		answer(`{"thread":{"id":"` + opens("codex-", held[:i]) + `"},"model":"gpt-6.3-astra",` + codexTakes(line.Params, os.Getenv("MIMA_FAKE_CODEX_BROKEN")) + `}`)
	}
}

// openCodeServes is `opencode serve`: its fork copies everything when it does not know the message.
func openCodeServes() int {
	home, password := os.Getenv(remembersEnv), os.Getenv("OPENCODE_SERVER_PASSWORD")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil || password == "" {
		return 1
	}
	fmt.Printf("opencode server listening on http://%s\n", listener.Addr())
	type info struct {
		ID   string `json:"id"`
		Role string `json:"role"`
	}
	_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, given, _ := r.BasicAuth(); user != "opencode" || given != password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		parts := strings.Split(r.URL.Path, "/")
		held, ok := memories(home)[parts[2]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if parts[3] == "message" {
			list := []map[string]info{}
			for _, m := range held {
				list = append(list, map[string]info{"info": {m.ID, m.Role}})
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		var v struct {
			Message string `json:"messageID"`
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		if i := slices.IndexFunc(held, func(m memo) bool { return m.ID == v.Message }); i >= 0 {
			held = held[:i]
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": opens("oc-", held)})
	}))
	return 0
}

// remembering is a setup with the agent's fake that remembers.
func remembering(t *testing.T, agent string) *setup {
	t.Helper()
	return newSetup(t).remembers(agent)
}

func (s *setup) remembers(agent string) *setup {
	t := s.t
	s.record = filepath.Join(t.TempDir(), "agent.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	switch agent {
	case AgentAntigravity:
		t.Setenv("MIMA_FAKE_AGY", s.record)
	case AgentCodex:
		t.Setenv("MIMA_FAKE_CODEX", s.record)
	case AgentOpenCode:
		t.Setenv("MIMA_FAKE_OPENCODE", s.record)
		t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	default:
		t.Setenv("MIMA_FAKE_CLAUDE", s.record)
	}
	s.m.opts.Codex = os.Executable
	return s.remember()
}
