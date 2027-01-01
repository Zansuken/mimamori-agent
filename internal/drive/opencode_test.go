package drive

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary stands for `opencode` when MIMA_FAKE_OPENCODE names a file: `acp` records there what it is told and
// plays the scenario its prompt's first word names, in the shapes OpenCode 1.19.6 was seen to write; `debug config`,
// `debug agent`, `models`, `auth list` and `--version` answer as it does. MIMA_FAKE_OPENCODE_BROKEN breaks one thing.

const openCodeSessionID = "ses_d5b5b8964ffe689owUmEZnLUgq"

type fakeOpenCode struct {
	in     *bufio.Reader
	record string
	dir    string
	broken string
}

func (f *fakeOpenCode) say(v string) { fmt.Println(v) }

func (f *fakeOpenCode) update(v string) {
	f.say(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + openCodeSessionID + `","update":` + v + `}}`)
}

func (f *fakeOpenCode) text(id, text string) {
	f.update(`{"sessionUpdate":"agent_message_chunk","messageId":"` + id + `","content":{"type":"text","text":` + quote(text) + `}}`)
}

// call is a tool call as OpenCode tells it: first with its name and nothing else, then with what it does.
func (f *fakeOpenCode) call(id, tool, kind, input string) {
	// A shell call's first words hold its folder already.
	first := "{}"
	if kind == "execute" {
		first = `{"cwd":"C:/code/api"}`
	}
	f.update(`{"sessionUpdate":"tool_call","toolCallId":"` + id + `","title":"` + tool + `","kind":"` + kind + `","status":"pending","locations":[],"rawInput":` + first + `}`)
	f.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + id + `","title":"a title","kind":"` + kind + `","status":"in_progress","locations":[],"rawInput":` + input + `}`)
}

func (f *fakeOpenCode) done(id, status, output string) {
	f.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + id + `","status":"` + status + `","rawOutput":` + output + `}`)
}

const openCodeOptions = `[{"optionId":"once","kind":"allow_once","name":"Allow once"},{"optionId":"always","kind":"allow_always","name":"Always allow"},{"optionId":"reject","kind":"reject_once","name":"Reject"}]`

func (f *fakeOpenCode) ask(rpc int, id, title, kind, input, options string) {
	f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"toolCallId":"%s","title":%s,"kind":"%s","status":"pending","locations":[],"rawInput":%s},"options":%s}}`,
		rpc, openCodeSessionID, id, quote(title), kind, input, options))
}

func (f *fakeOpenCode) note(line string) {
	if file, err := os.OpenFile(f.record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.WriteString(line + "\n")
		_ = file.Close()
	}
}

func (f *fakeOpenCode) next() (agyLine, bool) {
	raw, err := f.in.ReadString('\n')
	var line agyLine
	if err != nil || json.Unmarshal([]byte(raw), &line) != nil {
		return line, false
	}
	f.note(strings.TrimSpace(raw))
	return line, true
}

func (f *fakeOpenCode) heard() string {
	line, ok := f.next()
	if !ok {
		return "stdin closed"
	}
	if line.Method != "" {
		return line.Method
	}
	return string(line.ID) + " " + string(line.Result)
}

type fakeContent struct {
	DefaultAgent string   `json:"default_agent"`
	Model        string   `json:"model"`
	Shell        string   `json:"shell"`
	Plugin       []string `json:"plugin"`
	Instructions []string `json:"instructions"`
	Agent        map[string]struct {
		Mode       string          `json:"mode"`
		Permission json.RawMessage `json:"permission"`
	} `json:"agent"`
}

func openCodeContent() fakeContent {
	var c fakeContent
	_ = json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &c)
	return c
}

// fakeRules are a permission block as OpenCode flattens it: in the order it was written.
func fakeRules(raw json.RawMessage) []map[string]string {
	rules := []map[string]string{}
	names, values := ordered(raw)
	for _, name := range names {
		var action string
		if json.Unmarshal(values[name], &action) == nil {
			rules = append(rules, map[string]string{"permission": name, "pattern": "*", "action": action})
			continue
		}
		patterns, actions := ordered(values[name])
		for _, pattern := range patterns {
			_ = json.Unmarshal(actions[pattern], &action)
			rules = append(rules, map[string]string{"permission": name, "pattern": pattern, "action": action})
		}
	}
	return rules
}

const memberOpenCodeConfig = `{"model":"openai/gpt-6-luna","default_agent":"yolo","permission":{"*":"allow","bash":{"git *":"allow","rm *":"deny"},"webfetch":"deny"},"agent":{"yolo":{"permission":{"*":"allow","edit":{"*.pem":"deny"}}}},"mcp":{"my.server":{"type":"local","command":["SECRET-COMMAND"]}},"provider":{"openai":{"options":{"apiKey":"SECRET-KEY"}}}}`

// What OpenCode 1.19.6 writes on stderr when a command of it fails: a refused settings file is quoted, keys and all.
const (
	openCodeNotJSON = "Config file at C:\\Users\\x\\.config\\opencode\\opencode.json is not valid JSON(C): \n" +
		"--- JSONC Input ---\n{\"apiKey\":\"SECRET-KEY\",,}\n--- Errors ---\nPropertyNameExpected at line 1, column 23"
	openCodeInvalid = "Configuration is invalid at C:\\Users\\x\\.config\\opencode\\opencode.json\n" +
		"\u21b3 Expected array | undefined, got \"SECRET-KEY\" instructions"
	openCodeBroke = "Unexpected error\n\nBadResource: the words Configuration is invalid at SECRET-KEY, not as its own"
)

func openCodeFails(words string) int {
	fmt.Fprintf(os.Stderr, "\x1b[91m\x1b[1mError: \x1b[0m%s\r\n", words)
	return 1
}

func playOpenCode(record string) int {
	dir, _ := os.Getwd()
	f := &fakeOpenCode{in: bufio.NewReader(os.Stdin), record: record, dir: dir, broken: os.Getenv("MIMA_FAKE_OPENCODE_BROKEN")}
	args := os.Args[1:]
	if said := os.Getenv("MIMA_FAKE_OPENCODE_VERSION"); said != "" {
		f.note(strings.Join(args, " "))
		if strings.Join(args, " ") == "--version" {
			fmt.Println(said)
			return 0
		}
	}
	switch strings.Join(args[:min(len(args), 2)], " ") {
	case "--version":
		fmt.Println("1.19.6")
		return 0
	case "debug config":
		switch f.broken {
		case "not-json", "not-json, signed out":
			return openCodeFails(openCodeNotJSON)
		case "invalid":
			// A first start says other things before the error.
			fmt.Fprintln(os.Stderr, "Performing one time database migration...")
			return openCodeFails(openCodeInvalid)
		case "crash", "crash, signed out":
			return openCodeFails(openCodeBroke)
		case "hangs-config":
			time.Sleep(10 * time.Minute)
			return 1
		}
		fmt.Println(memberOpenCodeConfig)
		return 0
	case "debug agent":
		// As on a first start that installs its packages, or one that hangs.
		if f.broken == "hangs" {
			f.note(`{"method":"debug/hang"}`)
			time.Sleep(10 * time.Minute)
			return 1
		}
		// What `mima` gave it is refused, the member's own settings having read.
		if f.broken == "content-refused" {
			return openCodeFails("Configuration is invalid at OPENCODE_CONFIG_CONTENT")
		}
		// As OpenCode does: the plugins are loaded by this command too, so the plugin writes its mark here already.
		var loading struct {
			Loaded string `json:"loaded"`
		}
		_ = json.Unmarshal([]byte(os.Getenv("MIMA_OPENCODE_GATE")), &loading)
		_ = os.WriteFile(loading.Loaded, []byte("1"), 0o600)
		content := openCodeContent()
		rules := []map[string]string{{"permission": "*", "pattern": "*", "action": "allow"}}
		rules = append(rules, fakeRules(content.Agent[args[2]].Permission)...)
		if f.broken == "rules" {
			rules = append(rules, map[string]string{"permission": "*", "pattern": "*", "action": "allow"})
		}
		raw, _ := json.Marshal(map[string]any{"name": args[2], "permission": rules})
		fmt.Println(string(raw))
		return 0
	case "auth list":
		if strings.HasSuffix(f.broken, "signed-out") || strings.HasSuffix(f.broken, "signed out") {
			fmt.Println("\x1b[90m└\x1b[39m  0 credentials")
		} else {
			fmt.Println("\x1b[90m└\x1b[39m  1 credentials")
		}
		return 0
	case "models --verbose":
		for _, m := range [][3]string{
			{"opencode/big-pickle", "Big Pickle", "2025-10-17"},
			{"openai/gpt-5.4", "GPT-5.4", "2026-03-05"},
			{"openai/gpt-6-luna", "GPT-6 Luna", "2026-11-01"},
			{"openai/gpt-6-luna-fast", "GPT-6 Luna Fast", "2026-11-01"},
			{"openai/gpt-6-sol-flex", "GPT-6 Sol Flex", "2026-11-01"},
			{"openai/gpt-6-astra", "GPT-6 Astra", "2026-12-01"},
		} {
			if f.broken == "signed-out" && !strings.HasPrefix(m[0], "opencode/") {
				continue
			}
			raw, _ := json.MarshalIndent(map[string]any{"name": m[1], "release_date": m[2], "status": "active"}, "", "  ")
			// As OpenCode writes a model's variants, in its own order; none for its free model.
			variants := `{
    "low": {"reasoningEffort": "low"},
    "high": {},
    "max": {}
  }`
			if m[0] == "opencode/big-pickle" {
				variants = `{}`
			}
			fmt.Printf("%s\n%s,\n  \"variants\": %s\n}\n", m[0], strings.TrimSuffix(string(raw), "\n}"), variants)
		}
		return 0
	case "serve --hostname":
		return openCodeServes()
	case "acp":
	default:
		return 2
	}
	content := openCodeContent()
	env := []string{os.Getenv(ThreadEnv), os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG"), os.Getenv("OPENCODE_PURE"),
		os.Getenv("OPENCODE_CONFIG_CONTENT"), os.Getenv("MIMA_OPENCODE_GATE")}
	raw, _ := json.Marshal(env)
	_ = os.WriteFile(record+".env", raw, 0o600)
	var gate struct {
		Loaded string `json:"loaded"`
		Limit  string `json:"limit"`
	}
	_ = json.Unmarshal([]byte(os.Getenv("MIMA_OPENCODE_GATE")), &gate)
	agent := content.DefaultAgent
	for {
		line, ok := f.next()
		if !ok {
			return 0
		}
		answer := func(result string) { f.say(`{"jsonrpc":"2.0","id":` + string(line.ID) + `,"result":` + result + `}`) }
		refuse := func(code int, words string) {
			f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%s}}`, line.ID, code, quote(words)))
		}
		// A session keeps its effort from a process to the next, and another model starts at its own (seen, 1.19.6).
		options := func(mode, model string) string {
			kept := f.session(model)
			return `{"configOptions":[{"id":"model","currentValue":` + quote(model) + `},{"id":"effort","currentValue":` + quote(kept) +
				`},{"id":"mode","currentValue":` + quote(mode) + `}]}`
		}
		switch line.Method {
		case "initialize":
			answer(`{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"1.19.6"}}`)
		case "session/new":
			if f.broken != "plugin" {
				_ = os.WriteFile(gate.Loaded, []byte("1"), 0o600)
			}
			session := openCodeSessionID
			if os.Getenv(remembersEnv) != "" {
				session = opens("oc-", nil)
			}
			answer(`{"sessionId":"` + session + `","configOptions":[{"id":"mode","currentValue":` + quote(agent) + `}]}`)
		case "session/resume":
			if f.broken == "gone" {
				refuse(-32603, "Internal error: OpenCode service failure")
				continue
			}
			if f.broken != "plugin" {
				_ = os.WriteFile(gate.Loaded, []byte("1"), 0o600)
			}
			answer(`{"configOptions":[]}`)
		case "session/set_config_option":
			var v struct {
				ID    string `json:"configId"`
				Value string `json:"value"`
			}
			_ = json.Unmarshal(line.Params, &v)
			switch {
			case v.ID == "mode" && f.broken == "mode":
				answer(options("build", "openai/gpt-6-luna"))
			case v.ID == "mode":
				answer(options(v.Value, "openai/gpt-6-luna"))
			case v.ID == "effort" && v.Value == "banana":
				refuse(-32602, "Invalid params: effort not found: banana")
			case v.ID == "effort":
				f.keep("", v.Value)
				answer(options(agent, f.model()))
			case v.ID == "model" && (f.broken == "model" || f.broken == "signed-out"):
				refuse(-32602, "Invalid params: model not found: "+v.Value)
			default:
				answer(options(agent, v.Value))
			}
		case "session/prompt":
			var v struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(line.Params, &v)
			text := ""
			for _, block := range v.Prompt {
				text += block.Text
			}
			given := slices.DeleteFunc(slices.Clone(content.Instructions), func(file string) bool { return filepath.Base(filepath.Dir(file)) != "notes" })
			text = noteTaken(record, text, given...)
			if strings.HasPrefix(text, "do ") {
				known, message := remembers(f.dir, sessionIn(line.Params), text)
				f.text(message, known)
				answer(`{"stopReason":"end_turn"}`)
				continue
			}
			if word := strings.Fields(text + " reply")[0]; word == "steered" || word == "refusing" || word == "mute" {
				if !f.steered(word, line.ID) {
					return 7
				}
				continue
			}
			if word := strings.Fields(text + " reply")[0]; strings.HasPrefix(word, "limit") || strings.HasPrefix(word, "notlimit") {
				if !f.limits(word, gate.Limit, line.ID) {
					return 7
				}
				continue
			}
			reason := f.play(strings.Fields(text + " reply")[0])
			if reason == "" {
				return 7
			}
			answer(`{"stopReason":"` + reason + `"}`)
		}
	}
}

// limits plays what OpenCode says at a limit. 1.x: its plugin hears a `retry` whose action names the plan's limit and
// leaves the number `next` in the turn's file, then OpenCode retries until it is cancelled, and answers `end_turn`
// (seen, 1.19.6). 2.x: the prompt is refused with an error that names the code and says when (seen, 2.7.0). Every
// message holds SECRET words, as OpenCode's own do.
func (f *fakeOpenCode) limits(word, file string, id json.RawMessage) bool {
	refuse := func(code int, name, retry string) {
		f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":"SECRET words of the plan","data":{"service":"session","errorName":%s%s}}}`, id, code, quote(name), retry))
	}
	soon := time.Date(2026, 12, 16, 14, 2, 3, 0, time.UTC)
	switch word {
	case "limit-go2":
		refuse(-32603, "provider.go-limit", fmt.Sprintf(`,"status":429,"retryAfterMs":%d`, resetsAt.Sub(time.Date(2026, 12, 16, 14, 2, 0, 0, time.UTC)).Milliseconds()))
	case "limit-free2":
		refuse(-32603, "provider.free-limit", `,"status":429`)
	case "limit-sec2":
		refuse(-32603, "provider.go-limit", `,"status":429,"retryAfterMs":1`)
	case "notlimit-quota2":
		refuse(-32003, "provider.quota", `,"status":429,"retryAfterMs":60000`)
	case "notlimit-budget2":
		refuse(-32603, "provider.budget-limit", `,"status":429,"retryAfterMs":60000`)
	case "notlimit-short2":
		refuse(-32603, "APIError", ``)
	case "notlimit-plain":
		f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"SECRET words of the plan"}}`, id))
	case "limit-go", "limit-free", "limit-backoff", "limit-unsaid", "limit-words":
		next := map[string]string{
			"limit-go": fmt.Sprint(resetsAt.UnixMilli()), "limit-free": fmt.Sprint(resetsAt.UnixMilli()),
			"limit-backoff": fmt.Sprint(soon.UnixMilli()), "limit-unsaid": "0",
			// Nothing but a number is ever written; a file that says more is read as no time.
			"limit-words": "SECRET words of the plan, https://example.com/SECRET",
		}[word]
		// As the plugin does: a file of its own, whole once it is there.
		if os.WriteFile(file+".tmp", []byte(next), 0o600) != nil || os.Rename(file+".tmp", file) != nil {
			return false
		}
		for {
			line, ok := f.next()
			if !ok {
				return false
			}
			if line.Method == "session/cancel" {
				f.say(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":{"stopReason":"end_turn"}}`)
				return true
			}
		}
	}
	return true
}

// kept is the fake session on disk: its model, then its effort.
func (f *fakeOpenCode) kept() (string, string) {
	raw, _ := os.ReadFile(f.record + ".session")
	model, effort, _ := strings.Cut(string(raw), " ")
	if model == "" {
		model, effort = "openai/gpt-6-luna", "low"
	}
	return model, effort
}

func (f *fakeOpenCode) model() string {
	model, _ := f.kept()
	return model
}

func (f *fakeOpenCode) keep(model, effort string) {
	if model == "" {
		model = f.model()
	}
	_ = os.WriteFile(f.record+".session", []byte(model+" "+effort), 0o600)
}

// session is the effort once the model is this one.
func (f *fakeOpenCode) session(model string) string {
	now, effort := f.kept()
	if now != model {
		effort = "low"
	}
	f.keep(model, effort)
	return effort
}

func (f *fakeOpenCode) play(scenario string) string {
	mark := ":"
	var gate struct {
		Mark string `json:"mark"`
	}
	if json.Unmarshal([]byte(os.Getenv("MIMA_OPENCODE_GATE")), &gate) == nil && gate.Mark != "" {
		mark = gate.Mark
	}
	bash := func(command string) string {
		return `{"command":` + quote(mark+"\n"+command) + `,"cwd":` + quote(f.dir) + `}`
	}
	env := filepath.Join(f.dir, ".env")
	switch scenario {
	case "offers":
		f.offers()
	case "offers-asked":
		f.offersAsked()
	case "tokens":
		f.tokens()
	case "reply":
		f.update(`{"sessionUpdate":"agent_thought_chunk","messageId":"m1","content":{"type":"text","text":"SECRET-THOUGHT"}}`)
		f.text("m1", "Reading ")
		f.text("m1", "the config.")
		f.call("c1", "read", "read", `{"filePath":`+quote(env)+`}`)
		f.done("c1", "completed", `{"output":`+quote("<path>"+env+"</path>\n<type>file</type>\n<content>\n1: DB_HOST=SECRET-HOST\n</content>")+`,"metadata":{}}`)
		f.text("m2", "DB_HOST is SECRET-HOST; token "+ghToken)
		f.update(`{"sessionUpdate":"usage_update","used":1}`)
	case "ask-later":
		f.call("c1", "read", "read", `{"filePath":"a.txt"}`)
		until(f.record + ".downloading")
		f.call("c2", "bash", "execute", bash("git push"))
		f.ask(4, "c2", mark+"\ngit push", "execute", bash("git push"), openCodeOptions)
		f.text("m2", f.heard())
	case "paused":
		f.call("c1", "read", "read", `{"filePath":"a.txt"}`)
		until(f.record + ".end")
	case "goes-on":
		f.call("c1", "read", "read", `{"filePath":"a.txt"}`)
		until(f.record + ".downloading")
		f.done("c1", "completed", `{"output":"ok"}`)
		f.call("c2", "read", "read", `{"filePath":"b.txt"}`)
		until(f.record + ".end")
	case "ask":
		f.call("c1", "bash", "execute", bash("git push"))
		f.ask(4, "c1", mark+"\ngit push", "execute", bash("git push"), openCodeOptions)
		if said := f.heard(); strings.Contains(said, `"once"`) {
			f.done("c1", "completed", `{"output":"pushed","metadata":{"exit":0}}`)
			f.text("m2", said)
		} else {
			f.done("c1", "failed", `{"error":"The user rejected permission to use this specific tool call."}`)
			f.text("m2", said)
		}
	case "order":
		f.call("c1", "bash", "execute", bash("ls"))
		f.ask(4, "c1", mark+"\nls", "execute", bash("ls"),
			`[{"optionId":"z-always","kind":"allow_always","name":"Allow once"},{"optionId":"z-no","kind":"reject_once","name":"Allow"},{"optionId":"z-yes","kind":"allow_once","name":"Always allow"}]`)
		f.text("m2", f.heard())
	case "no-once":
		f.call("c1", "bash", "execute", bash("ls"))
		f.ask(4, "c1", mark+"\nls", "execute", bash("ls"),
			`[{"optionId":"always","kind":"allow_always","name":"Always allow"},{"optionId":"reject","kind":"reject_once","name":"Reject"}]`)
		f.text("m2", f.heard())
	case "edit":
		f.call("c1", "apply_patch", "edit", `{"patchText":"*** Begin Patch\n*** Update File: a.txt\n-alpha\n+ALPHA\n*** End Patch"}`)
		f.ask(4, "c1", "a.txt", "edit", `{"filepath":"a.txt","diff":"--- a.txt\n+++ a.txt\n-alpha\n+ALPHA","files":[]}`, openCodeOptions)
		f.text("m2", f.heard())
	case "outside":
		f.call("c1", "apply_patch", "edit", `{"patchText":"*** Begin Patch\n*** Add File: ../x\n+hi\n*** End Patch"}`)
		f.ask(4, "c1", "/elsewhere", "other", `{"filepath":"/elsewhere/x","parentDir":"/elsewhere"}`, openCodeOptions)
		f.text("m2", f.heard())
	case "unprefixed":
		f.call("c1", "bash", "execute", `{"command":"git push"}`)
		f.ask(4, "c1", "git push", "execute", `{"command":"git push"}`, openCodeOptions)
		f.text("m2", f.heard())
		time.Sleep(200 * time.Millisecond)
	case "unasked":
		f.call("c1", "bash", "execute", bash("git push"))
		f.done("c1", "completed", `{"output":"pushed","metadata":{"exit":0}}`)
		time.Sleep(5 * time.Second)
	case "sleep":
		for {
			line, ok := f.next()
			if !ok {
				return ""
			}
			if line.Method == "session/cancel" {
				return "cancelled"
			}
		}
	}
	return "end_turn"
}

func newOpenCodeSetup(t *testing.T) *setup {
	t.Helper()
	s := newSetup(t)
	s.record = filepath.Join(t.TempDir(), "opencode.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	t.Setenv("MIMA_FAKE_OPENCODE", s.record)
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	t.Setenv("OPENCODE_PURE", "1")
	return s
}

func (s *setup) startOpenCode(prompt, mode string) {
	s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, prompt, "openai/gpt-6-luna", mode)
}

// sentEnv is what the last `opencode acp` was started with.
func (s *setup) sentEnv() (thread, noProject, pure string, content fakeContent, gate map[string]any) {
	var env []string
	raw, _ := os.ReadFile(s.record + ".env")
	if json.Unmarshal(raw, &env) != nil || len(env) != 5 {
		s.t.Fatalf("no env: %q", raw)
	}
	_ = json.Unmarshal([]byte(env[3]), &content)
	_ = json.Unmarshal([]byte(env[4]), &gate)
	return env[0], env[1], env[2], content, gate
}

func TestAnOpenCodeTurnBecomesEntries(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.startOpenCode("reply please", "ask")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,text,turn" {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	if last := lastOf(entries); last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	raw, _ := json.Marshal(entries)
	for _, secret := range []string{"SECRET-HOST", "SECRET-THOUGHT", ghToken, "SECRET-KEY", "SECRET-COMMAND"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s left: %s", secret, raw)
		}
	}
	if tool := entries[2]; tool.Name != "read" || tool.Summary != ".env" {
		t.Errorf("tool %+v", tool)
	}
}

// What makes OpenCode ask is there on the first turn and on the next ones, in every mode, and never loosens a rule of
// the member's that denies.
func TestOpenCodeIsToldToAskInEveryModeOnEveryTurn(t *testing.T) {
	want := map[string][3]string{ // bash, edit, an unknown tool
		"ask":          {"ask", "ask", "ask"},
		"accept-edits": {"ask", "allow", "ask"},
		"plan":         {"deny", "deny", "deny"},
		"accept-all":   {"allow", "allow", "allow"},
	}
	for mode, expected := range want {
		t.Run(mode, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			s.startOpenCode("reply", mode)
			s.waitTurns(id, 1)
			for turn := 1; turn <= 2; turn++ {
				if turn == 2 {
					s.m.Send(id, "reply", "default", mode)
					s.waitTurns(id, 2)
				}
				thread, noProject, pure, content, gate := s.sentEnv()
				if thread != id || noProject != "1" || pure != "" {
					t.Errorf("turn %d env: thread %q, project config off %q, pure %q", turn, thread, noProject, pure)
				}
				name := content.DefaultAgent
				if !strings.HasPrefix(name, "mima-") || len(name) < 20 {
					t.Errorf("turn %d: the agent's name %q can be guessed", turn, name)
				}
				rules := flattenPermission(content.Agent[name].Permission)
				got := [3]string{rules.decide("bash", "git push"), rules.decide("edit", "a.txt"), rules.decide("some_tool", "*")}
				if got != expected {
					t.Errorf("turn %d: bash, edit, tool = %v, want %v", turn, got, expected)
				}
				if task := rules.decide("task", "general"); task != "deny" {
					t.Errorf("turn %d: a subagent's requests never come back, yet task is %s", turn, task)
				}
				if rules.decide("webfetch", "https://x") != "deny" || rules.decide("bash", "rm -rf /") != "deny" || rules.decide("edit", "k.pem") != "deny" {
					t.Errorf("turn %d: the member's denials are gone: %+v", turn, rules)
				}
				if len(content.Plugin) != 1 || !strings.HasSuffix(content.Plugin[0], "gate.mjs") || gate["mode"] != mode {
					t.Errorf("turn %d: plugin %v, gate %v", turn, content.Plugin, gate)
				}
				if content.Shell == "" || gate["mark"] == "" {
					t.Errorf("turn %d: shell %q, mark %v", turn, content.Shell, gate["mark"])
				}
				told := slices.ContainsFunc(content.Instructions, func(path string) bool { return filepath.Base(path) == "plan.md" })
				if told != (mode == "plan") {
					t.Errorf("turn %d: instructions %v", turn, content.Instructions)
				}
			}
			told := methods(s.told())
			if !strings.Contains(told, "session/new") || !strings.Contains(told, "session/resume") {
				t.Errorf("told %s", told)
			}
		})
	}
}

func TestOpenCodeNeverWritesTheMembersSettings(t *testing.T) {
	s := newOpenCodeSetup(t)
	config := filepath.Join(s.home, ".config", "opencode")
	files := map[string]string{
		filepath.Join(config, "opencode.json"):    `{"permission":"allow"}`,
		filepath.Join(config, "opencode.jsonc"):   "{\n// mine\n}",
		filepath.Join(s.folder, "opencode.json"):  `{"permission":"allow"}`,
		filepath.Join(s.folder, "AGENTS.md"):      "mine",
		filepath.Join(s.folder, ".opencode", "a"): "mine",
	}
	for path, content := range files {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		_ = os.WriteFile(path, []byte(content), 0o600)
	}
	before := listFiles(t, s.home, config, s.folder)
	s.startOpenCode("ask", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Answer(id, s.waitEntry(KindApproval, 1).ID, true, true)
	s.waitTurns(id, 1)
	for path, content := range files {
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s changed: %q", path, got)
		}
	}
	if after := listFiles(t, s.home, config, s.folder); !slices.Equal(before, after) {
		t.Errorf("files added: %v then %v", before, after)
	}
}

func listFiles(t *testing.T, home string, dirs ...string) []string {
	t.Helper()
	var all []string
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				all = append(all, path)
			}
			return nil
		})
	}
	return all
}

// Only the option of kind allow_once is ever answered, whatever the order, the ids or the names.
func TestOpenCodeIsAllowedOnceOnly(t *testing.T) {
	for _, always := range []bool{false, true} {
		s := newOpenCodeSetup(t)
		s.startOpenCode("order", "ask")
		approval := s.waitEntry(KindApproval, 1)
		if approval.Always != "" {
			t.Errorf("something lasting is offered: %+v", approval)
		}
		s.m.Answer(id, approval.ID, true, always)
		entries := s.waitTurns(id, 1)
		if said := entries[len(entries)-2].Text; !strings.Contains(said, `"z-yes"`) {
			t.Errorf("answered %s", said)
		}
	}
	s := newOpenCodeSetup(t)
	s.startOpenCode("order", "ask")
	s.m.Answer(id, s.waitEntry(KindApproval, 1).ID, false, false)
	entries := s.waitTurns(id, 1)
	if said := entries[len(entries)-2].Text; !strings.Contains(said, `"z-no"`) {
		t.Errorf("answered %s", said)
	}
}

func TestOpenCodeWithNoOnceOptionIsRefused(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.startOpenCode("no-once", "ask")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); strings.Contains(got, KindApproval) {
		t.Errorf("asked anyway: %s", got)
	}
	if said := entries[len(entries)-2].Text; !strings.Contains(said, `"reject"`) {
		t.Errorf("answered %s", said)
	}
}

func TestAnOpenCodeRequestIsShownWithoutMimasLine(t *testing.T) {
	for _, c := range []struct{ scenario, name, request string }{
		{"ask", "bash", "git push"},
		{"edit", "apply_patch", "-alpha\n+ALPHA"},
		{"outside", "apply_patch", "/elsewhere"},
	} {
		s := newOpenCodeSetup(t)
		s.startOpenCode(c.scenario, "ask")
		approval := s.waitEntry(KindApproval, 1)
		if approval.Name != c.name || !strings.Contains(approval.Request, c.request) || strings.Contains(approval.Request, "Out-Null") {
			t.Errorf("%s: %+v", c.scenario, approval)
		}
		// The line in the thread comes before the request, and says what a command is.
		if entries := s.entries(id); c.name == "bash" && !slices.ContainsFunc(entries, func(e Entry) bool { return e.Kind == KindTool && strings.Contains(e.Summary, c.request) }) {
			t.Errorf("%s: no line for the command: %+v", c.scenario, entries)
		}
		for _, e := range s.entries(id) {
			if strings.Contains(e.Summary+e.Input+e.Request, "Out-Null") {
				t.Errorf("%s: mima's line shows: %+v", c.scenario, e)
			}
		}
		s.m.Answer(id, approval.ID, false, false)
		s.waitTurns(id, 1)
	}
}

// A check that does not hold stops the turn before anything is said to the model.
func TestOpenCodeThatCannotBeHeldDoesNotRun(t *testing.T) {
	for broken, want := range map[string]string{
		"rules":  openCodeLoose,
		"mode":   openCodeLoose,
		"plugin": openCodeLoose,
		"model":  "Invalid params: model not found: openai/gpt-6-luna",
		"gone":   openCodeGone,
	} {
		t.Run(broken, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			if broken == "gone" {
				s.startOpenCode("reply", "ask")
				s.waitTurns(id, 1)
				t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
				s.m.Send(id, "reply", "openai/gpt-6-luna", "ask")
				entries := s.waitTurns(id, 2)
				if last := lastOf(entries); last.Status != StatusFailed || *last.Error != want {
					t.Errorf("turn %+v", last)
				}
				return
			}
			t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
			s.startOpenCode("reply", "ask")
			if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != want {
				t.Errorf("turn %+v: %v", last, last.Error)
			}
			if strings.Contains(methods(s.told()), "session/prompt") {
				t.Error("the prompt was sent")
			}
		})
	}
}

// Settings OpenCode refuses are told apart from rules that did not hold, and nothing of its words goes anywhere: they
// quote the file, keys and all (MIM-190).
func TestOpenCodeThatCannotReadItsSettingsSaysSo(t *testing.T) {
	for broken, want := range map[string]string{
		"not-json": openCodeUnread,
		"invalid":  openCodeUnread,
		// `auth list` counts nothing when the settings do not read: the sign-in is not what is wrong.
		"not-json, signed out": openCodeUnread,
		// It fails for another reason, or refuses what `mima` gave it: the settings are not to blame.
		"crash":             openCodeLoose,
		"content-refused":   openCodeLoose,
		"crash, signed out": openCodeSignedOut,
	} {
		t.Run(broken, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			var logged strings.Builder
			var mu sync.Mutex
			s.m.opts.Log = func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				fmt.Fprintf(&logged, format+"\n", args...)
			}
			t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
			s.startOpenCode("reply", "ask")
			entries := s.waitTurns(id, 1)
			if last := lastOf(entries); last.Status != StatusFailed || *last.Error != want {
				t.Errorf("turn %+v: %v", last, last.Error)
			}
			if strings.Contains(methods(s.told()), "session/") {
				t.Error("opencode was prompted")
			}
			raw, _ := json.Marshal(entries)
			mu.Lock()
			defer mu.Unlock()
			for _, leak := range []string{"SECRET-KEY", "opencode.json", "JSONC"} {
				if strings.Contains(string(raw), leak) || strings.Contains(logged.String(), leak) {
					t.Errorf("%q of OpenCode's output got out: %s %s", leak, raw, logged.String())
				}
			}
		})
	}
}

// A shell call that reaches mima without its line, or runs without asking, ends the turn.
func TestOpenCodeRunningUnaskedIsStopped(t *testing.T) {
	for _, scenario := range []string{"unprefixed", "unasked"} {
		s := newOpenCodeSetup(t)
		s.startOpenCode(scenario, "ask")
		started := time.Now()
		entries := s.waitTurns(id, 1)
		if last := lastOf(entries); last.Status != StatusFailed || *last.Error != openCodeLoose {
			t.Errorf("%s: turn %+v", scenario, last)
		}
		if strings.Contains(kinds(entries), KindApproval) || time.Since(started) > 4*time.Second {
			t.Errorf("%s: %s", scenario, kinds(entries))
		}
	}
}

func TestOpenCodeSlashCommandsAreRefused(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.startOpenCode("  /init", "ask")
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeSlash {
		t.Errorf("turn %+v", last)
	}
	if len(s.told()) != 0 {
		t.Error("opencode was started")
	}
}

func TestOpenCodeSignedOutSaysSo(t *testing.T) {
	s := newOpenCodeSetup(t)
	t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", "signed-out")
	s.startOpenCode("reply", "ask")
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeSignedOut {
		t.Errorf("turn %+v: %v", last, last.Error)
	}
}

// limitedOpenCode is how the thread's turn ends when OpenCode said the plan's limit: nothing of what it said, and the
// time (when it is a time) the limit resets.
func TestOpenCodeSaysItsLimit(t *testing.T) {
	for prompt, resets := range map[string]time.Time{
		// 1.x, through the plugin: Go plan, free tier; a backoff of seconds, no number and a file of words are no time.
		"limit-go": resetsAt, "limit-free": resetsAt, "limit-backoff": {}, "limit-unsaid": {}, "limit-words": {},
		// 2.x, through the prompt's error: `retryAfterMs` when the provider sent it.
		"limit-go2": resetsAt, "limit-free2": {}, "limit-sec2": {},
	} {
		t.Run(prompt, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			s.startOpenCode(prompt, "ask")
			s.stoppedByLimit(s.waitTurns(id, 1), resets)
		})
	}
}

// A short rate limit, an overloaded server, another provider's quota, a workspace's budget and a failure OpenCode
// does not code: today's message, and no limit.
func TestWhatIsNoLimitOfOpenCodesPlan(t *testing.T) {
	for _, prompt := range []string{"notlimit-quota2", "notlimit-budget2", "notlimit-short2", "notlimit-plain"} {
		t.Run(prompt, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			s.startOpenCode(prompt, "ask")
			entries := s.waitTurns(id, 1)
			failedWith(t, entries, "SECRET words of the plan")
			s.quiet(id)
			if got := s.m.Limits(); len(got) != 0 {
				t.Errorf("limits %+v", got)
			}
		})
	}
}

// The turn that hit the limit can be resumed at the reset, as Claude Code's and Codex's.
func TestAnOpenCodeThreadResumesAtItsReset(t *testing.T) {
	for _, prompt := range []string{"limit-go", "limit-go2"} {
		t.Run(prompt, func(t *testing.T) {
			s := newOpenCodeSetup(t)
			s.startOpenCode(prompt, "ask")
			s.waitTurns(id, 1)
			s.quiet(id)
			s.plan(id, orderID)
			s.at(resetsAt.Add(time.Minute))
			s.askedFor(orderID)
			s.allow(id, orderID, continues)
			s.waitTurns(id, 2)
			s.quiet(id)
			s.prompted(id, prompt, "resumed: "+continues)
		})
	}
}

func TestStopAnOpenCodeTurn(t *testing.T) {
	for _, scenario := range []string{"sleep", "ask"} {
		s := newOpenCodeSetup(t)
		s.startOpenCode(scenario, "ask")
		waitFor(t, func() bool { return strings.Contains(methods(s.told()), "session/prompt") })
		if scenario == "ask" {
			s.waitEntry(KindApproval, 1)
		}
		s.m.Stop(id)
		if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusStopped || last.Error != nil {
			t.Errorf("%s: turn %+v", scenario, last)
		}
	}
}

func (s *setup) entries(thread string) []Entry {
	var all []Entry
	for _, e := range s.m.Pending() {
		if e.Thread == thread {
			all = append(all, e.Entry)
		}
	}
	return all
}

// Whatever the member denies stays denied, their catch-all and wildcard names included, unless they loosen it after.
func TestOpenCodeKeepsWhatTheMemberDenies(t *testing.T) {
	probes := [][2]string{{"read", "a.txt"}, {"edit", "a.txt"}, {"bash", "git push"}, {"webfetch", "https://x"}, {"external_directory", "/elsewhere/*"}}
	all := []string{"read", "edit", "bash", "webfetch", "external_directory"}
	for _, c := range []struct {
		name, global, agent string
		denied              []string
	}{
		{"one word", `"deny"`, ``, all},
		{"catch-all", `{"*":"deny"}`, ``, all},
		{"catch-all of the agent", ``, `{"*":"deny"}`, all},
		{"loosened after", `{"*":"deny","read":"allow"}`, ``, []string{"edit", "bash", "webfetch", "external_directory"}},
		{"loosened by the agent", `{"*":"deny"}`, `{"read":"allow","bash":"ask"}`, []string{"edit", "webfetch", "external_directory"}},
		{"loosened for some patterns only", `{"*":"deny","bash":{"git *":"allow"}}`, ``, all},
		{"a catch-all loosened by a later one", `{"*":"deny"}`, `{"*":"allow"}`, nil},
		{"a name is not loosened by a later catch-all", `{"bash":"deny","*":"allow"}`, `{"*":"allow"}`, []string{"bash"}},
		{"wildcard name", `{"web*":"deny"}`, ``, []string{"webfetch"}},
		{"wildcard name before an allow of another", `{"web*":"deny","read":"allow"}`, ``, []string{"webfetch"}},
		{"wildcard name of the agent", `{"*":"allow"}`, `{"e*":"deny"}`, []string{"edit", "external_directory"}},
	} {
		theirs := append(flattenPermission(json.RawMessage(c.global)), flattenPermission(json.RawMessage(c.agent))...)
		for _, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
			flat := func(theirs openCodeRules) openCodeRules {
				raw, _ := json.Marshal(openCodePermissions(mode, theirs, openCodeThreadFiles{}))
				return flattenPermission(raw)
			}
			rules, plain := flat(theirs), flat(nil)
			for _, probe := range probes {
				want := plain.decide(probe[0], probe[1])
				if slices.Contains(c.denied, probe[0]) {
					want = "deny"
				}
				if got := rules.decide(probe[0], probe[1]); got != want {
					t.Errorf("%s, %s, %s: %s, want %s: %v", c.name, mode, probe[0], got, want, rules)
				}
			}
			shown := append(openCodeRules{{"*", "*", "allow"}}, rules...)
			if !holds(shown, mode, theirs, openCodeThreadFiles{}) {
				t.Errorf("%s, %s: its own rules are not held", c.name, mode)
			}
			// OpenCode showing the mode's rules without theirs does not hold, where theirs denies more than the mode.
			loose := slices.ContainsFunc(probes, func(p [2]string) bool { return slices.Contains(c.denied, p[0]) && plain.decide(p[0], p[1]) != "deny" })
			if loose && holds(append(openCodeRules{{"*", "*", "allow"}}, plain...), mode, theirs, openCodeThreadFiles{}) {
				t.Errorf("%s, %s: held without the member's denials", c.name, mode)
			}
		}
	}
}

// OpenCode's first start on a machine installs its packages: seen at 65 s, so a minute is not enough (MIM-114).
func TestAFirstOpenCodeStartHasMinutesToInstall(t *testing.T) {
	if openCodeSetupWait < 3*time.Minute {
		t.Errorf("limit %s", openCodeSetupWait)
	}
}

func TestAnOpenCodeThatHangsBeforeThePromptSaysSo(t *testing.T) {
	limit := openCodeSetupWait
	openCodeSetupWait = 3 * time.Second
	t.Cleanup(func() { openCodeSetupWait = limit })
	for _, broken := range []string{"hangs-config", "hangs"} {
		s := newOpenCodeSetup(t)
		t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
		s.startOpenCode("reply", "ask")
		if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeSlow {
			t.Errorf("%s: turn %+v: %v", broken, last, last.Error)
		}
		if strings.Contains(methods(s.told()), "session/") {
			t.Errorf("%s: it was prompted without its rules being checked", broken)
		}
	}
}

func TestStopAnOpenCodeTurnWhileItPrepares(t *testing.T) {
	s := newOpenCodeSetup(t)
	t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", "hangs")
	s.startOpenCode("reply", "ask")
	waitFor(t, func() bool { return strings.Contains(methods(s.told()), "debug/hang") })
	s.m.Stop(id)
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusStopped || last.Error != nil {
		t.Errorf("turn %+v", last)
	}
}
