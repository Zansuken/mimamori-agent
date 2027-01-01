package drive

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// OpenCode 2 (MIM-264, decision 0107 as amended), with a stand-in. What the real program does is opencode2_real_test.go's.

// fakeOpenCode2 stands for `opencode` 2.7.0 when MIMA_FAKE_OPENCODE2 names a file: it writes there each command it is
// started with and each line `acp` hears. MIMA_FAKE_OPENCODE_BROKEN breaks one thing.
func playOpenCode2(record string) int {
	dir, _ := os.Getwd()
	f := &fakeOpenCode{in: bufio.NewReader(os.Stdin), record: record, dir: dir, broken: os.Getenv("MIMA_FAKE_OPENCODE_BROKEN")}
	command := strings.Join(os.Args[1:], " ")
	ran, _ := json.Marshal(map[string]any{"ran": command, "flags": os.Getenv("OPENCODE_FLAGS"), "content": os.Getenv("OPENCODE_CONFIG_CONTENT")})
	f.note(string(ran))
	switch command {
	case "--version":
		fmt.Println("opencode v2.7.0")
		return 0
	case "debug config --standalone":
		if f.broken == "config" {
			fmt.Fprintln(os.Stderr, "SECRET-KEY")
			return 1
		}
		fmt.Println(`[{"type":"document","path":"x","info":{"model":{"providerID":"openai","model":"gpt-6-luna"},"default_agent":"mine",
			"agents":{"mine":{"permissions":[{"action":"edit","resource":"*.pem","effect":"deny"}]}},"mcp":{"servers":{"my.server":{"command":["SECRET-COMMAND"]}}}}},
			{"type":"directory","path":"y"}]`)
		return 0
	case "models --standalone":
		if f.broken == "signed-out" {
			fmt.Println("opencode/big-pickle")
		} else {
			fmt.Println("opencode/big-pickle\nopenai/gpt-6-luna\nollama/a model")
		}
		return 0
	case "auth list --format json --standalone":
		if f.broken == "signed-out" {
			fmt.Println(`[{"id":"openai","name":"OpenAI","connections":[]}]`)
		} else {
			fmt.Println(`[{"id":"openai","name":"OpenAI","connections":[{"id":"SECRET-ACCOUNT"}]}]`)
		}
		return 0
	case "acp":
		return f.acp2()
	}
	return 2
}

type fakeGate2 struct {
	Nonce string          `json:"nonce"`
	Agent string          `json:"agent"`
	Mode  string          `json:"mode"`
	Asked string          `json:"asked"`
	Mark  string          `json:"mark"`
	Rules []openCode2Rule `json:"rules"`
	// What the member set.
	Theirs []openCode2Rule `json:"theirs"`
	MCP    []string        `json:"mcp"`
	Starts string          `json:"starts"`
	Closed []string        `json:"closed"`
}

func (f *fakeOpenCode) acp2() int {
	var gate fakeGate2
	_ = json.Unmarshal([]byte(os.Getenv("MIMA_OPENCODE_GATE")), &gate)
	agent, model := "build", "openai/gpt-6-luna"
	marks := func(session string) {
		until := time.Now().Add(10 * time.Second)
		var asked struct{ Nonce, Session string }
		for {
			raw, err := os.ReadFile(gate.Asked)
			if err == nil && json.Unmarshal(raw, &asked) == nil {
				break
			}
			if time.Now().After(until) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		mark := map[string]any{"nonce": asked.Nonce, "session": asked.Session, "agent": agent, "model": model,
			"rules": slices.Concat([]openCode2Rule{{"*", "*", "allow"}}, gate.Rules, []openCode2Rule{{"browser", "*", "deny"}})}
		switch f.broken {
		case "no-mark":
			return
		case "nonce":
			mark["nonce"] = "another"
		case "session":
			mark["session"] = "ses_other"
		case "agent":
			mark["agent"] = "build"
		case "model":
			mark["model"] = "openai/other"
		case "rules-gone":
			mark["rules"] = []openCode2Rule{{"*", "*", "allow"}}
		case "rules-loosened":
			mark["rules"] = slices.Concat(gate.Rules, []openCode2Rule{{"*", "*", "allow"}})
		case "rules-cut":
			mark["rules"] = gate.Rules[1:]
		}
		raw, _ := json.Marshal(mark)
		if f.broken == "not-json" {
			raw = []byte("marked")
		}
		f.note(`{"marked":true}`)
		_ = os.WriteFile(gate.Mark+".tmp", raw, 0o600)
		_ = os.Rename(gate.Mark+".tmp", gate.Mark)
	}
	for {
		line, ok := f.next()
		if !ok {
			return 0
		}
		answer := func(result string) { f.say(`{"jsonrpc":"2.0","id":` + string(line.ID) + `,"result":` + result + `}`) }
		refuse := func(words string) {
			f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":%s}}`, line.ID, quote(words)))
		}
		switch line.Method {
		case "initialize":
			answer(`{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"2.7.0"}}`)
		case "session/new":
			if f.broken == "no-session" {
				refuse("SECRET words")
				continue
			}
			go marks(openCodeSessionID)
			answer(`{"sessionId":"` + openCodeSessionID + `","configOptions":[]}`)
		case "session/resume":
			go marks(openCodeSessionID)
			answer(`{"configOptions":[]}`)
		case "session/set_config_option":
			var v struct {
				ID    string `json:"configId"`
				Value string `json:"value"`
			}
			_ = json.Unmarshal(line.Params, &v)
			if v.ID == "mode" && f.broken == "no-agent" {
				refuse("SECRET words")
				continue
			}
			if v.ID == "mode" {
				agent = v.Value
			} else {
				model = v.Value
			}
			answer(`{"configOptions":[{"id":"model","currentValue":` + quote(model) + `},{"id":"mode","currentValue":` + quote(agent) + `}]}`)
		case "session/prompt":
			var v struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(line.Params, &v)
			switch word := strings.Fields(v.Prompt[len(v.Prompt)-1].Text + " reply")[0]; {
			case strings.HasPrefix(word, "limit"):
				if !f.limits(word, "", line.ID) {
					return 7
				}
			default:
				reason := f.play2(word)
				if reason == "" {
					return 7
				}
				answer(`{"stopReason":"` + reason + `"}`)
			}
		}
	}
}

// ends is a call's result as version 2 writes it.
func (f *fakeOpenCode) ends(id, text string, exit int) {
	f.update(fmt.Sprintf(`{"sessionUpdate":"tool_call_update","toolCallId":%s,"status":"completed","content":[{"type":"content","content":{"type":"text","text":%s}}],"rawOutput":{"metadata":{"exit":%d}}}`, quote(id), quote(text), exit))
}

func (f *fakeOpenCode) play2(scenario string) string {
	switch scenario {
	case "reply":
		f.call("c1", "read", "read", `{"path":".env"}`)
		f.ends("c1", "DB_HOST=SECRET-HOST", 0)
		f.text("m2", "done")
	case "ask":
		f.call("c1", "shell", "execute", `{"command":"git push"}`)
		f.ask(4, "c1", "shell", "execute", `{"command":"git push"}`, openCodeOptions)
		if said := f.heard(); strings.Contains(said, `"once"`) {
			f.ends("c1", "pushed", 3)
			f.text("m2", said)
		} else {
			f.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed","rawOutput":{"error":"The user rejected it."}}`)
			f.text("m2", said)
		}
	case "edit":
		input := `{"path":".env","oldString":"KEY=SECRET-OLD","newString":"KEY=SECRET-NEW\nNOTE=b"}`
		f.call("c1", "edit", "edit", input)
		f.ask(4, "c1", "edit", "edit", input, openCodeOptions)
		f.text("m2", f.heard())
	case "unasked":
		f.call("c1", "shell", "execute", `{"command":"git push"}`)
		f.ends("c1", "pushed", 0)
		time.Sleep(5 * time.Second)
	case "waits":
		f.call("c1", "read", "read", `{"path":"a.txt"}`)
		until(f.record + ".end")
	}
	return "end_turn"
}

func newOpenCode2Setup(t *testing.T) *setup {
	t.Helper()
	s := newOpenCodeSetup(t)
	onSystem(t, "windows")
	t.Setenv("MIMA_FAKE_OPENCODE", "")
	t.Setenv("MIMA_FAKE_OPENCODE2", s.record)
	t.Setenv("OPENCODE_FLAGS", "home_memory")
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"experimental":{"home_memory":true,"all_flags":true,"theirs":true},"username":"me"}`)
	return s
}

type ran2 struct {
	Ran, Flags, Content string
}

// commands are those the stand-in was started with, in order.
func (s *setup) commands() []ran2 {
	raw, _ := os.ReadFile(s.record)
	var all []ran2
	for line := range strings.Lines(string(raw)) {
		var one ran2
		if json.Unmarshal([]byte(line), &one) == nil && one.Ran != "" {
			all = append(all, one)
		}
	}
	return all
}

func TestAnOpenCode2TurnInEachMode(t *testing.T) {
	// A command, an edit, an edit of a file the agents read their settings from, an unknown tool.
	want := map[string][4]string{
		"plan": {"deny", "deny", "deny", "deny"}, "ask": {"ask", "ask", "ask", "ask"},
		"accept-edits": {"ask", "allow", "ask", "ask"}, "accept-all": {"allow", "allow", "allow", "allow"},
	}
	for mode, expected := range want {
		t.Run(mode, func(t *testing.T) {
			s := newOpenCode2Setup(t)
			s.startOpenCode("reply", mode)
			s.waitTurns(id, 1)
			s.m.Send(id, "reply", "default", mode)
			entries := s.waitTurns(id, 2)
			s.quiet(id)
			if got := kinds(entries); got != "prompt,tool,tool-result,text,turn,prompt,tool,tool-result,text,turn" || lastOf(entries).Status != StatusDone {
				t.Fatalf("entries %s, %v", got, lastOf(entries).Error)
			}
			if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "SECRET") {
				t.Errorf("a secret left: %s", raw)
			}
			agents := map[string]bool{}
			for _, one := range s.commands() {
				if one.Ran != "--version" {
					var content struct {
						Experimental map[string]bool `json:"experimental"`
						Agent        string          `json:"default_agent"`
						Username     string          `json:"username"`
						Shell        string          `json:"shell"`
						Plugins      []string        `json:"plugins"`
						Instructions []string        `json:"instructions"`
						Agents       map[string]struct {
							Permissions []openCode2Rule `json:"permissions"`
						} `json:"agents"`
					}
					_ = json.Unmarshal([]byte(one.Content), &content)
					// OpenCode's own memory is off in every command (decision 0133), and the rest of the member's stays.
					if off, set := content.Experimental["home_memory"]; one.Flags != "" || !set || off || content.Experimental["all_flags"] || !content.Experimental["theirs"] || content.Username != "me" {
						t.Errorf("%s: flags %q, settings %s", one.Ran, one.Flags, one.Content)
					}
					if one.Ran != "acp" {
						continue
					}
					agents[content.Agent] = true
					says := func(action, resource string) string {
						said := ""
						for _, rule := range content.Agents[content.Agent].Permissions {
							if (rule.Action == "*" || rule.Action == action) && (rule.Resource == "*" || rule.Resource == resource) {
								said = rule.Effect
							}
						}
						return said
					}
					if got := [4]string{says("shell", "*"), says("edit", "a.txt"), says("edit", ".claude"), says("some_tool", "*")}; got != expected {
						t.Errorf("rules %v, want %v", got, expected)
					}
					for _, never := range openCode2Never {
						if says(never, "*") != "deny" {
							t.Errorf("%s is offered", never)
						}
					}
					if content.Shell != "powershell.exe" || len(content.Plugins) != 2 || filepath.Base(content.Plugins[0]) != "origin" || filepath.Base(content.Plugins[1]) != "gate" {
						t.Errorf("shell %q, plugins %v", content.Shell, content.Plugins)
					}
					if told := slices.ContainsFunc(content.Instructions, func(file string) bool { return filepath.Base(file) == "plan.md" }); told != (mode == "plan") {
						t.Errorf("instructions %v", content.Instructions)
					}
				} else if one.Flags == "" {
					t.Error("the stand-in does not see the member's variable: nothing is proven")
				}
				// Each other command has a server of its own: none is left behind.
				if one.Ran != "--version" && one.Ran != "acp" && !strings.HasSuffix(one.Ran, " --standalone") {
					t.Errorf("ran %q", one.Ran)
				}
			}
			if len(agents) != 2 {
				t.Errorf("the two turns have the agents %v", agents)
			}
			// The prompt comes after the mark, on a session opened and on one taken again.
			raw, _ := os.ReadFile(s.record)
			var order []string
			for line := range strings.Lines(string(raw)) {
				var v struct {
					Marked bool   `json:"marked"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal([]byte(line), &v)
				if v.Marked {
					order = append(order, "mark")
				} else if v.Method == "session/new" || v.Method == "session/resume" || v.Method == "session/prompt" {
					order = append(order, v.Method)
				}
			}
			if got := strings.Join(order, " "); got != "session/new mark session/prompt session/resume mark session/prompt" {
				t.Errorf("order %s", got)
			}
			// Nothing of the turn is left beside the plugin, and no place to go back to was kept (decision 0116).
			left, _ := filepath.Glob(filepath.Join(s.home, ".mimamori", "agents", "opencode2", "*ed-*"))
			if len(left) > 0 {
				t.Errorf("left %v", left)
			}
			for _, p := range s.m.threads[id].points.List {
				if p.Place != (place{}) {
					t.Errorf("a place was kept: %+v", p.Place)
				}
			}
		})
	}
}

// Nothing is sent to the model unless the plugin's mark says what `mima` gave: OpenCode goes on without a plugin.
func TestOpenCode2ThatCannotBeHeldDoesNotRun(t *testing.T) {
	wait := openCodeMarkWait
	openCodeMarkWait = time.Second
	t.Cleanup(func() { openCodeMarkWait = wait })
	for _, broken := range []string{"no-mark", "nonce", "session", "agent", "model", "rules-gone", "rules-loosened", "rules-cut", "not-json", "no-session", "no-agent", "config"} {
		t.Run(broken, func(t *testing.T) {
			s := newOpenCode2Setup(t)
			t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
			s.startOpenCode("reply", "accept-all")
			entries := s.waitTurns(id, 1)
			if last := lastOf(entries); last.Status != StatusFailed || *last.Error != openCodeUnheld {
				t.Errorf("turn %+v: %v", last, last.Error)
			}
			if strings.Contains(methods(s.told()), "session/prompt") {
				t.Error("the prompt was sent")
			}
		})
	}
}

// A settings file of the member's that doesn't read is not quoted, and nothing runs with half of it.
func TestOpenCode2WithSettingsThatDoNotRead(t *testing.T) {
	s := newOpenCode2Setup(t)
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{/* comment */"apiKey":"SECRET-KEY"}`)
	s.startOpenCode("reply", "ask")
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeBadSettings {
		t.Errorf("turn %+v: %v", last, last.Error)
	}
}

func TestAnOpenCode2ApprovalIsAnsweredOnceOnly(t *testing.T) {
	for _, c := range []struct {
		approve, always bool
		said, output    string
		failed          bool
	}{{true, true, `"once"`, "pushed", true}, {true, false, `"once"`, "pushed", true}, {false, true, `"reject"`, "The user rejected it.", true}} {
		s := newOpenCode2Setup(t)
		s.startOpenCode("ask", "ask")
		approval := s.waitEntry(KindApproval, 1)
		if approval.Name != "shell" || approval.Request != "git push" || approval.Always != "" {
			t.Errorf("approval %+v", approval)
		}
		s.m.Answer(id, approval.ID, c.approve, c.always)
		entries := s.waitTurns(id, 1)
		if said := entries[len(entries)-2].Text; !strings.Contains(said, c.said) {
			t.Errorf("answered %s", said)
		}
		i := slices.IndexFunc(entries, func(e Entry) bool { return e.Kind == KindToolResult })
		if i < 0 || entries[i].Output != c.output || entries[i].IsError != c.failed {
			t.Errorf("result %+v", entries)
		}
	}
}

func TestAnOpenCode2EditIsShownAsItIs(t *testing.T) {
	s := newOpenCode2Setup(t)
	s.startOpenCode("edit", "ask")
	approval := s.waitEntry(KindApproval, 1)
	if !strings.HasPrefix(approval.Request, ".env\n\n-KEY=") || !strings.Contains(approval.Request, "\n+NOTE=") || strings.Contains(approval.Request, "SECRET") {
		t.Errorf("request %q", approval.Request)
	}
	s.m.Answer(id, approval.ID, false, false)
	s.waitTurns(id, 1)
}

func TestAnOpenCode2CommandThatRanUnaskedEndsTheTurn(t *testing.T) {
	s := newOpenCode2Setup(t)
	s.startOpenCode("unasked", "accept-edits")
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeLoose {
		t.Errorf("turn %+v: %v", last, last.Error)
	}
}

func TestOpenCode2SlashCommandsAreRefused(t *testing.T) {
	for _, prompt := range []string{"/init", " \n\t /init"} {
		s := newOpenCode2Setup(t)
		s.startOpenCode(prompt, "accept-all")
		if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || *last.Error != openCodeSlash {
			t.Errorf("turn %+v", last)
		}
		if len(s.commands()) != 0 {
			t.Error("opencode was started")
		}
	}
}

func TestOpenCode2SaysItsLimit(t *testing.T) {
	for prompt, resets := range map[string]time.Time{"limit-go2": resetsAt, "limit-free2": {}} {
		s := newOpenCode2Setup(t)
		s.startOpenCode(prompt, "ask")
		s.stoppedByLimit(s.waitTurns(id, 1), resets)
	}
}

// It refuses a second prompt while one runs, so a message sent now is the next turn's, once.
func TestAMessageSentDuringAnOpenCode2TurnRunsNext(t *testing.T) {
	s := newOpenCode2Setup(t)
	s.startOpenCode("waits", "ask")
	s.waitFor(id, KindTool)
	s.steer(msgA, id, "reply now")
	_ = os.WriteFile(s.record+".end", nil, 0o600)
	entries := s.waitTurns(id, 2)
	if got, want := shape(entries), "prompt(waits) tool turn:done prompt(reply now) tool tool-result text turn:done"; got != want {
		t.Errorf("got %s", got)
	}
	if sent := strings.Count(methods(s.told()), "session/prompt"); sent != 2 {
		t.Errorf("%d prompts", sent)
	}
}

// npm installs version 2 as another package: the script beside it says which one it runs.
func TestFindOpenCodeAsNpmInstallsIt(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("npm leaves a link to the program elsewhere")
	}
	dir := t.TempDir()
	one := filepath.Join(dir, "node_modules", "opencode-ai", "bin", "opencode.exe")
	two := filepath.Join(dir, "node_modules", "@opencode", "cli", "bin", "opencode.exe")
	for _, program := range []string{one, two} {
		_ = os.MkdirAll(filepath.Dir(program), 0o700)
		_ = os.WriteFile(program, nil, 0o700)
	}
	t.Setenv("PATH", dir)
	for script, want := range map[string]string{
		`"%dp0%\node_modules\opencode-ai\bin\opencode.exe"   %*`: one, `"%dp0%\node_modules\@opencode\cli\bin\opencode.exe"   %*`: two,
	} {
		_ = os.WriteFile(filepath.Join(dir, "opencode.cmd"), []byte(script), 0o700)
		if got, err := FindOpenCode(t.TempDir()); err != nil || !strings.EqualFold(got, want) {
			t.Errorf("found %s, want %s: %v", got, want, err)
		}
	}
}

func TestProbeOpenCode2(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	for broken, want := range map[string]string{
		"":           `"signedIn":true,"models":[{"id":"openai/gpt-6-luna","name":"openai/gpt-6-luna"},{"id":"opencode/big-pickle","name":"opencode/big-pickle"}]`,
		"signed-out": `"signedIn":false`,
	} {
		s := newOpenCode2Setup(t)
		t.Setenv("MIMA_FAKE_OPENCODE_BROKEN", broken)
		raw, _ := json.Marshal(Probe(context.Background(), t.TempDir(), none, none, none, none, os.Executable, none)[4])
		if !strings.Contains(string(raw), `"version":"2.7.0"`) || !strings.Contains(string(raw), want) || strings.Contains(string(raw), "SECRET") {
			t.Errorf("says %s", raw)
		}
		for _, one := range s.commands() {
			if one.Ran != "--version" && (!strings.HasSuffix(one.Ran, " --standalone") || one.Flags != "" || !strings.Contains(one.Content, `"home_memory":false`)) {
				t.Errorf("ran %+v", one)
			}
		}
	}
}

func TestOpenCodeSilentPackage(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "opencode.cmd")
	if err := os.WriteFile(shim, []byte("node node_modules/@opencode/cli/bin/opencode"), 0600); err != nil {
		t.Fatal(err)
	}
	if !openCodeNewPackage(shim) || !openCodeNewPackage(filepath.Join(dir, "@opencode", "cli-windows-x64", "bin", "opencode.exe")) || openCodeNewPackage(filepath.Join(dir, "opencode.exe")) {
		t.Fatal("wrong package")
	}
}

func TestOpenCodeCommandSpace(t *testing.T) {
	for _, text := range []string{"\uFEFF/init", "\u0085 \uFEFF \u2002/init"} {
		if !isCommand(text) {
			t.Error("command missed")
		}
	}
}

// gateHarness plays the plugin in Node with the hooks OpenCode 2 gives it, and says what becomes of each call.
const gateHarness = `import { existsSync, readFileSync, renameSync, writeFileSync } from "node:fs"
import { pathToFileURL } from "node:url"
const { gate, directory, calls, asks, rules, starts, unmarked, alone } = JSON.parse(readFileSync(process.argv[4], "utf8"))
process.env.MIMA_OPENCODE_GATE = JSON.stringify(gate)
const hooks = {}
const hook = (kind) => async (name, fn) => { (hooks[kind + "." + name] ??= []).push(fn) }
// OpenCode gives this kind of plugin its tools as they are, and waits for an effect of its own after each call of a hook.
const effect = {}
if (!alone) (await import(pathToFileURL(process.argv[3]))).default.effect({ tool: { list: () => effect, hook: (name, fn) => hook("tool")(name, (e) => { if (fn(e) !== effect) throw new Error("not an effect") }) } })
const plugin = (await import(pathToFileURL(process.argv[2]))).default
await plugin.setup({
	location: { directory },
	session: { hook: hook("session"), get: async ({ sessionID }) => ({ id: sessionID, agent: gate.agent, model: { providerID: "p", id: "m" } }) },
	tool: { hook: hook("tool"), list: async () => gate.helpers.map((id) => ({ id })) },
	permission: { hook: hook("permission") },
	shell: { hook: hook("shell") },
	agent: { get: async ({ agentID }) => ({ data: { permissions: agentID === gate.agent ? rules : starts } }) },
})
const say = async (name, e) => { try { for (const fn of hooks[name] ?? []) await fn(e); return null } catch (error) { return error.message } }
const env = { ...process.env, Mima_OpenCode_Gate: "x", opencode_config_content: "x", OPENCODE_CONFIG_CONTENT: "x", KEPT: "x" }
await say("shell.create.before", { command: "ls", env })
const out = { kept: "MIMA_OPENCODE_GATE" in process.env, env: Object.keys(env).filter((name) => /^(mima_opencode|opencode_config|kept)/i.test(name)), before: await say("session.prompt", { sessionID: "s" }), calls: {}, asks: {} }
const early = { sessionID: "s", agent: gate.agent, action: "read", resources: ["a"], effect: "allow" }
await say("permission.evaluate", early)
out.early = early.effect
if (!unmarked) {
	writeFileSync(gate.asked + ".tmp", JSON.stringify({ nonce: gate.nonce, session: "s" }))
	renameSync(gate.asked + ".tmp", gate.asked)
	for (let n = 0; n < 400 && !existsSync(gate.mark); n++) await new Promise((done) => setTimeout(done, 10))
	if (existsSync(gate.mark)) out.mark = JSON.parse(readFileSync(gate.mark, "utf8"))
	out.after = await say("session.prompt", { sessionID: "s" })
	out.other = await say("session.prompt", { sessionID: "t" })
}
for (const [name, call] of Object.entries(calls)) {
	const e = { sessionID: "s", agent: gate.agent, id: "call", ...call }
	if (call.code) e.info = { options: call.options ?? {}, execute: (0, eval)("(" + call.code + ")") }
	out.calls[name] = { why: await say("tool.execute.before", e), command: e.input?.command ?? "" }
}
for (const [name, ask] of Object.entries(asks)) {
	const e = { sessionID: "s", agent: gate.agent, effect: "allow", ...ask }
	await say("permission.evaluate", e)
	out.asks[name] = e.effect
}
console.log(JSON.stringify(out))
process.exit(0)
`

// gateGuard stands for `mima closed-gate`: it refuses what names a closed place, and breaks on demand.
const gateGuard = `import { readFileSync } from "node:fs"
const said = JSON.parse(readFileSync(0, "utf8"))
const text = JSON.stringify(said.tool_input)
if (text.includes("BREAKS")) process.exit(3)
if (text.includes("CLOSED") || said.tool_name === "shell") console.log(JSON.stringify({ hookSpecificOutput: { permissionDecisionReason: "closed: " + said.tool_name } }))
`

type gateSaid struct {
	Before, After, Other *string
	// Kept: the process still has the plugin's variable. Env is what a command gets of what was there.
	Kept  bool
	Env   []string
	Early string
	Mark  struct {
		Nonce, Session, Agent, Model string
		Rules                        []openCode2Rule
	}
	Calls map[string]struct {
		Why     *string
		Command string
	}
	Asks map[string]string
}

// gateRuns is what stands for the code of a tool: OpenCode's own, each its own, an MCP server's, or a plugin's.
func gateRuns(tool string) string {
	switch {
	case strings.HasPrefix(tool, "srv_"), strings.HasPrefix(tool, "mimamori_"):
		tool = "mcp"
	case openCode2Sources[tool] == nil:
		return gatePlugins
	}
	return "() => \"" + tool + "\""
}

// gatePlugins is how the code of any plugin's tool reads: OpenCode puts the same around each.
const gatePlugins = "(f, p) => re(s, f, p)"

func playGate(t *testing.T, mode, directory string, starts []openCode2Rule, unmarked bool, calls, asks map[string]any) gateSaid {
	t.Helper()
	return playGateWith(t, mode, directory, starts, calls, asks, map[string]any{"unmarked": unmarked})
}

func playGateWith(t *testing.T, mode, directory string, starts []openCode2Rule, calls, asks, more map[string]any) gateSaid {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	rules := openCode2Rules(mode, openCodeThreadFiles{}, []string{"mimamori_start"})
	sources := map[string][]string{}
	for tool := range openCode2Sources {
		sum := sha256.Sum256([]byte("() => \"" + tool + "\""))
		sources[tool] = []string{hex.EncodeToString(sum[:])}
	}
	written := map[string]any{
		"gate": map[string]any{"nonce": "n", "agent": "mima-1", "mode": mode, "line": "Out-Null", "asked": filepath.Join(dir, "asked"), "mark": filepath.Join(dir, "mark"),
			"rules": rules, "starts": "mine", "theirs": []openCode2Rule{}, "mcp": []string{"srv_"}, "helpers": []string{"mimamori_start"}, "own": agentOwn, "sources": sources,
			"closed": []string{node, filepath.Join(dir, "guard.mjs")}},
		"directory": directory, "calls": calls, "asks": asks, "starts": orNone(starts),
		"rules": slices.Concat([]openCode2Rule{{"*", "*", "allow"}}, rules, []openCode2Rule{{"browser", "*", "deny"}}),
	}
	maps.Copy(written, more)
	raw, _ := json.Marshal(written)
	for name, content := range map[string][]byte{"gate.mjs": openCode2Gate, "origin.mjs": openCode2Origin, "play.mjs": []byte(gateHarness), "guard.mjs": []byte(gateGuard), "in.json": raw} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(node, filepath.Join(dir, "play.mjs"), filepath.Join(dir, "gate.mjs"), filepath.Join(dir, "origin.mjs"), filepath.Join(dir, "in.json"))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	var said gateSaid
	if err != nil || json.Unmarshal(out, &said) != nil {
		t.Fatalf("the plugin: %v %s", err, out)
	}
	return said
}

func gateCall(tool string, input map[string]any) map[string]any {
	return map[string]any{"tool": tool, "input": input, "code": gateRuns(tool)}
}

// gateCallOf is a call to a tool whose code is another than its name says.
func gateCallOf(tool, code string, options map[string]any) map[string]any {
	return map[string]any{"tool": tool, "input": map[string]any{"path": "a.txt", "command": "ls"}, "code": code, "options": options}
}

func gateAsk(action, resource, effect string) map[string]any {
	return map[string]any{"action": action, "resources": []string{resource}, "effect": effect}
}

func TestTheOpenCode2PluginInEachMode(t *testing.T) {
	calls := map[string]any{
		"read": gateCall("read", map[string]any{"path": "a.txt"}), "edit": gateCall("edit", map[string]any{"path": "a.txt"}),
		"patch": gateCall("patch", map[string]any{"patchText": "*** Delete File: a.txt"}), "shell": gateCall("shell", map[string]any{"command": "ls"}),
		"twice": gateCall("shell", map[string]any{"command": "Out-Null\nOut-Null\nls"}), "empty": gateCall("shell", map[string]any{"command": " "}),
		"mcp": gateCall("srv_mark", nil), "unknown": gateCall("own_tool", nil), "webfetch": gateCall("webfetch", nil), "helper": gateCall("mimamori_start", nil),
		"closed": gateCall("read", map[string]any{"path": "CLOSED"}), "breaks": gateCall("read", map[string]any{"path": "BREAKS"}),
		"another session": map[string]any{"tool": "read", "sessionID": "t"}, "another agent": map[string]any{"tool": "read", "agent": "build"},
	}
	never := []string{"execute", "subagent", "question", "task", "opencode_session_create", "opencode_worktree_create", "automation_create", "browser_open", "machines", "generate_image"}
	for _, tool := range never {
		calls[tool] = gateCall(tool, nil)
	}
	always := append([]string{"closed", "breaks", "empty", "another session", "another agent"}, never...)
	asks := map[string]any{
		"shell": gateAsk("shell", "ls", "allow"), "edit": gateAsk("edit", "a.txt", "allow"), "env": gateAsk("read", ".env", "allow"), "read": gateAsk("read", "a.txt", "allow"),
		"settings": gateAsk("edit", ".claude/settings.json", "allow"), "above": gateAsk("edit", "../a.txt", "allow"), "outside": gateAsk("external_directory", "/x/*", "allow"),
		"kept denial": gateAsk("read", "a.txt", "deny"), "another": map[string]any{"action": "read", "resources": []string{"a"}, "sessionID": "t"},
		"several": map[string]any{"action": "edit", "resources": []string{"a.txt", ".claude/x"}}, "odd": gateAsk("read", "a.txt", "perhaps"),
	}
	for mode, want := range map[string]struct {
		refused []string
		asks    map[string]string
	}{
		"plan": {[]string{"edit", "patch", "shell", "twice", "mcp", "unknown", "webfetch"},
			map[string]string{"shell": "deny", "edit": "deny", "env": "ask", "read": "allow", "settings": "deny", "above": "deny", "outside": "ask", "several": "deny"}},
		"ask": {[]string{"unknown", "webfetch"},
			map[string]string{"shell": "ask", "edit": "ask", "env": "ask", "read": "allow", "settings": "ask", "above": "ask", "outside": "ask", "several": "ask"}},
		"accept-edits": {[]string{"unknown", "webfetch"},
			map[string]string{"shell": "ask", "edit": "allow", "env": "ask", "read": "allow", "settings": "ask", "above": "ask", "outside": "ask", "several": "ask"}},
		"accept-all": {nil,
			map[string]string{"shell": "allow", "edit": "allow", "env": "allow", "read": "allow", "settings": "allow", "above": "allow", "outside": "allow", "several": "allow"}},
	} {
		t.Run(mode, func(t *testing.T) {
			said := playGate(t, mode, t.TempDir(), nil, false, calls, asks)
			if said.Before == nil || said.Other == nil || said.After != nil || said.Early != "deny" {
				t.Errorf("prompts before the mark %v, in another session %v, after %v; a request before it: %s", said.Before, said.Other, said.After, said.Early)
			}
			if m := said.Mark; m.Nonce != "n" || m.Session != "s" || m.Agent != "mima-1" || m.Model != "p/m" || !openCode2Holds(m.Rules, openCode2Rules(mode, openCodeThreadFiles{}, []string{"mimamori_start"})) {
				t.Errorf("mark %+v", m)
			}
			for name := range calls {
				refused := slices.Contains(want.refused, name) || slices.Contains(always, name)
				if got := said.Calls[name].Why; (got != nil) != refused {
					t.Errorf("%s: refused %v, want %v", name, got != nil, refused)
				}
			}
			if line := said.Calls["twice"].Command; mode == "ask" && line != "Out-Null\nls" {
				t.Errorf("the line is written %q", line)
			}
			want.asks["kept denial"], want.asks["another"] = "deny", "deny"
			for name, effect := range want.asks {
				if got := said.Asks[name]; got != effect {
					t.Errorf("%s: %s, want %s", name, got, effect)
				}
			}
			if said.Asks["odd"] == "allow" {
				t.Error("an effect nobody knows was taken as allowed")
			}
		})
	}
}

// A name says nothing of a tool: where the mode asks, one runs only when its code is OpenCode's own of that name, or that
// of an MCP server's tools.
func TestTheOpenCode2PluginKnowsAToolByItsCode(t *testing.T) {
	names := []string{"srv_tool", "mimamori_start", "read", "glob", "grep", "websearch", "edit", "write", "patch", "shell", "skill"}
	calls := map[string]any{
		"forged server": gateCallOf("srv_tool", gatePlugins, map[string]any{"namespace": "srv", "codemode": true}),
		"bound":         gateCallOf("read", "(() => \"read\").bind(null)", nil),
		"another's":     gateCallOf("grep", gateRuns("read"), nil),
		"unseen":        map[string]any{"tool": "read", "input": map[string]any{"path": "a.txt"}},
		"own server":    gateCallOf("srv_tool", gateRuns("srv_tool"), map[string]any{"namespace": "srv", "codemode": true}),
		"own read":      gateCallOf("read", gateRuns("read"), nil),
	}
	for _, name := range names {
		calls[name] = gateCallOf(name, gatePlugins, nil)
	}
	for _, mode := range modeOrder {
		said := playGate(t, mode, t.TempDir(), nil, false, calls, map[string]any{})
		for name := range calls {
			refused := mode != "accept-all" && name != "own read" && (name != "own server" || mode == "plan")
			if got := said.Calls[name].Why; (got != nil) != refused {
				t.Errorf("%s, %s: refused %v, want %v", mode, name, got != nil, refused)
			}
		}
	}
	for _, tool := range []string{"mcp", "read", "glob", "grep", "websearch", "edit", "write", "patch", "shell", "skill"} {
		if sums := openCode2Sources[tool]; len(sums) != 1 || len(sums[0]) != 2*sha256.Size {
			t.Errorf("%s has the sums %v", tool, sums)
		}
	}
}

// Without the part that reads the tools' code, no mark is left where the mode asks: `mima` ends the turn.
func TestTheOpenCode2PluginWithoutTheToolsCode(t *testing.T) {
	for _, mode := range modeOrder {
		said := playGateWith(t, mode, t.TempDir(), nil, map[string]any{}, map[string]any{}, map[string]any{"alone": true})
		if marked := said.Mark.Nonce != ""; marked != (mode == "accept-all") {
			t.Errorf("%s: marked %v", mode, marked)
		}
	}
}

// What `mima` gives the plugin holds the turn's number and the member's rules: no command gets it, nor the settings.
func TestTheOpenCode2PluginKeepsItsVariablesFromCommands(t *testing.T) {
	said := playGate(t, "accept-all", t.TempDir(), nil, true, map[string]any{}, map[string]any{})
	if said.Kept || !slices.Equal(said.Env, []string{"KEPT"}) {
		t.Errorf("the process keeps it: %v; a command gets %v", said.Kept, said.Env)
	}
}

// Windows writes `.mcp.json::$DATA` in `.mcp.json`, and may drop a final dot or space: rules see neither.
func TestTheOpenCode2PluginRefusesNamesWindowsReadsOtherwise(t *testing.T) {
	dir := t.TempDir()
	calls := map[string]any{}
	refused := []string{
		".mcp.json::$DATA", ".claude::$INDEX_ALLOCATION/settings.json", "a.txt:hidden", filepath.Join(dir, "a.txt") + "::$DATA", "src/a:b/c.txt",
		".git./x", ".git /x", ".opencode./x", ".mcp.json.", ".CLAUDE. ./x", "src/.git./x",
	}
	for _, name := range refused {
		calls["write "+name] = gateCall("write", map[string]any{"path": name})
		calls["edit "+name] = gateCall("edit", map[string]any{"filePath": name})
		calls["patch "+name] = gateCall("patch", map[string]any{"patchText": "*** Add File: " + name + "\n+x"})
		calls["move "+name] = gateCall("patch", map[string]any{"patchText": "*** Update File: a.txt\n*** Move to: " + name + "\n@@\n-x\n+y"})
	}
	plain := map[string]any{"path": filepath.Join(dir, "a.txt")}
	calls["plain"], calls["asked"] = gateCall("write", plain), gateCall("write", map[string]any{"path": ".git/x"})
	said := playGate(t, "accept-edits", dir, nil, false, calls, map[string]any{})
	for name := range calls {
		if got := said.Calls[name].Why; (got == nil) != (name == "plain" || name == "asked") {
			t.Errorf("%q: refused %v", name, got != nil)
		}
	}
	// A read by such a name passes by the rule that asks for .env.
	for _, mode := range modeOrder {
		said := playGate(t, mode, dir, nil, false, map[string]any{"env": gateCall("read", map[string]any{"path": ".env::$DATA"}),
			"grep": gateCall("grep", map[string]any{"path": ".env::$DATA", "pattern": "a:b"}), "pattern": gateCall("grep", map[string]any{"pattern": "a:b"})}, map[string]any{})
		if asks := mode != "accept-all"; (said.Calls["env"].Why != nil) != asks || (said.Calls["grep"].Why != nil) != asks || said.Calls["pattern"].Why != nil {
			t.Errorf("%s: a read says %+v", mode, said.Calls)
		}
	}
}

// Without its mark, the plugin lets nothing through.
func TestTheOpenCode2PluginBeforeItsMark(t *testing.T) {
	said := playGate(t, "accept-all", t.TempDir(), nil, true, map[string]any{"read": gateCall("read", nil)}, map[string]any{"read": gateAsk("read", "a", "allow")})
	if said.Before == nil || said.Calls["read"].Why == nil || said.Asks["read"] != "deny" {
		t.Errorf("says %+v", said)
	}
}

func TestTheOpenCode2PluginKeepsWhatTheMemberDenies(t *testing.T) {
	theirs := []openCode2Rule{{"*", "*", "allow"}, {"edit", "*.pem", "deny"}, {"srv_mark", "*", "deny"}, {"shell", "rm *", "deny"}, {"mimamori_start", "*", "deny"}}
	for _, mode := range modeOrder {
		said := playGate(t, mode, t.TempDir(), theirs, false,
			map[string]any{"mcp": gateCall("srv_mark", nil), "helper": gateCall("mimamori_start", nil)},
			map[string]any{"pem": gateAsk("edit", "k.pem", "allow"), "rm": gateAsk("shell", "rm -rf x", "allow"), "bare": gateAsk("shell", "rm", "allow"), "read": gateAsk("read", "a", "allow")})
		if said.Calls["mcp"].Why == nil || said.Calls["helper"].Why != nil || said.Asks["pem"] != "deny" || said.Asks["rm"] != "deny" || said.Asks["bare"] != "deny" || said.Asks["read"] != "allow" {
			t.Errorf("%s: says %+v", mode, said)
		}
	}
}

// Rules see a name only: an edit whose name is ordinary, and whose way leads elsewhere, is refused.
func TestTheOpenCode2PluginFollowsLinks(t *testing.T) {
	for kind, link := range links(t) {
		t.Run(kind, func(t *testing.T) {
			dir, outside := t.TempDir(), t.TempDir()
			for _, folder := range []string{".claude", "src"} {
				if err := os.MkdirAll(filepath.Join(dir, folder), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for name, target := range map[string]string{"away": outside, "settings": filepath.Join(dir, ".claude"), "alias": filepath.Join(dir, "src")} {
				if err := link(target, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path string) map[string]any { return gateCall("write", map[string]any{"path": path}) }
			said := playGate(t, "accept-edits", dir, nil, false, map[string]any{
				"away": write("away/x.txt"), "deep": write("away/new/x.txt"), "settings": write("settings/x.json"), "alias": write("alias/x.txt"), "plain": write("src/new/x.txt"),
				"patch": gateCall("patch", map[string]any{"patchText": "*** Update File: src/a\n*** Move to: away/x.txt"}),
			}, map[string]any{})
			for name, refused := range map[string]bool{"away": true, "deep": true, "settings": true, "patch": true, "alias": false, "plain": false} {
				if got := said.Calls[name].Why; (got != nil) != refused {
					t.Errorf("%s: refused %v", name, got != nil)
				}
			}
		})
	}
}
