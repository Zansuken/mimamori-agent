package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The test binary stands for `codex app-server` when MIMA_FAKE_CODEX names a file: it records there what it is told,
// then plays the scenario its prompt's first word names, in the shapes codex-cli 0.179.0's schema gives.

const codexThreadID = "01a28e6d-5bce-7a11-a915-68a7506db91c"

type fakeCodex struct {
	in     *bufio.Reader
	record string
	dir    string
}

func (f *fakeCodex) say(v string) { fmt.Println(v) }

func (f *fakeCodex) notify(method, params string) {
	f.say(`{"method":"` + method + `","params":` + params + `}`)
}

func (f *fakeCodex) item(phase, item string) {
	f.notify("item/"+phase, `{"threadId":"`+codexThreadID+`","turnId":"turn-1","item":`+item+`}`)
}

func (f *fakeCodex) message(text string) {
	f.item("completed", `{"type":"agentMessage","id":"m`+fmt.Sprint(len(text))+`","text":`+quote(text)+`}`)
}

func (f *fakeCodex) completed(status, failure string) {
	turn := `{"id":"turn-1","status":"` + status + `","error":null,"items":[]}`
	if failure != "" {
		turn = `{"id":"turn-1","status":"` + status + `","error":{"message":` + quote(failure) + `},"items":[]}`
	}
	f.notify("turn/completed", `{"threadId":"`+codexThreadID+`","turn":`+turn+`}`)
}

// next is the client's next line, noted in the record.
func (f *fakeCodex) next() (agyLine, bool) {
	raw, err := f.in.ReadString('\n')
	var line agyLine
	if err != nil || json.Unmarshal([]byte(raw), &line) != nil {
		return line, false
	}
	if file, err := os.OpenFile(f.record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.WriteString(raw)
		_ = file.Close()
	}
	return line, true
}

// heard is the client's answer, said back in the agent's reply.
func (f *fakeCodex) heard() string {
	line, ok := f.next()
	if !ok {
		return "stdin closed"
	}
	if line.Method != "" {
		return line.Method
	}
	return string(line.ID) + " " + string(line.Result)
}

func playCodex(record string) int {
	dir, _ := os.Getwd()
	f := &fakeCodex{in: bufio.NewReader(os.Stdin), record: record, dir: dir}
	_ = os.WriteFile(record+".env", []byte(os.Getenv(ThreadEnv)+"\n"+strings.Join(os.Args[1:], " ")), 0o600)
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("codex-cli 0.179.0")
		return 0
	}
	broken := os.Getenv("MIMA_FAKE_CODEX_BROKEN")
	experimental := false
	for {
		line, ok := f.next()
		if !ok {
			return 0
		}
		answer := func(result string) { f.say(`{"id":` + string(line.ID) + `,"result":` + result + `}`) }
		refuse := func(code int, words string) {
			f.say(fmt.Sprintf(`{"id":%s,"error":{"code":%d,"message":%s}}`, line.ID, code, quote(words)))
		}
		opened := `{"thread":{"id":"` + codexThreadID + `","path":"/SECRET/rollout.jsonl"},"model":"gpt-6.3-astra","cwd":"/x",` + codexTakes(line.Params, broken) + `}`
		if line.Method == os.Getenv("MIMA_FAKE_CODEX_STUCK") {
			continue
		}
		switch line.Method {
		case "initialize":
			experimental = strings.Contains(string(line.Params), `"experimentalApi":true`)
			answer(`{"userAgent":"mimamori/0.179.0","codexHome":"/SECRET/.codex"}`)
		case "config/read":
			if broken == "old" {
				refuse(-32601, "unknown method")
				continue
			}
			config := os.Getenv("MIMA_FAKE_CODEX_CONFIG")
			if config == "" {
				config = `{"projects":null,"windows":null,"sandbox_workspace_write":null}`
			}
			answer(`{"config":` + config + `,"origins":{}}`)
		case "hooks/list":
			// The member's own hook, then the turn's as its command line gives it.
			hooks := `{"key":"/SECRET/.codex/config.toml:pre_tool_use:0:0","currentHash":"sha256:theirs","matcher":null}`
			if found := codexHookGiven.FindStringSubmatch(strings.Join(os.Args, " ")); found != nil && broken != "no-hook" {
				hooks += `,{"key":"<session>:pre_tool_use:0:0","currentHash":"sha256:ours","matcher":` + quote(found[1]) + `}`
			}
			answer(`{"data":[{"cwd":"/x","hooks":[` + hooks + `],"errors":[],"warnings":[]}]}`)
		case "account/rateLimits/read":
			// What Codex answers at a real limit has not been seen (decision 0115): each test says it.
			switch read := os.Getenv("MIMA_FAKE_CODEX_READ"); read {
			case "":
				refuse(-32601, "unknown method")
			case "silent":
			default:
				answer(read)
			}
		case "account/read":
			if broken == "signed-out" {
				answer(`{"account":null,"requiresOpenaiAuth":true}`)
				continue
			}
			answer(`{"account":{"type":"chatgpt","email":"SECRET@example.com","planType":"pro"},"requiresOpenaiAuth":true}`)
		case "model/list":
			answer(`{"data":[` +
				`{"id":"gpt-6.2-sol","displayName":"GPT-6.2-Sol","hidden":false,"isDefault":false},` +
				`{"id":"gpt-6.3-astra","displayName":"GPT-6.3-Astra","hidden":false,"isDefault":true,"supportedReasoningEfforts":[` +
				`{"reasoningEffort":"low","description":"Fast"},{"reasoningEffort":"medium"},{"reasoningEffort":"high"},{"reasoningEffort":"xhigh"},` +
				`{"reasoningEffort":"max"},{"reasoningEffort":"ultra"},{"reasoningEffort":"persistent"}]},` +
				`{"id":"secret-preview","displayName":"Hidden","hidden":true,"isDefault":false},` +
				`{"id":"not an id","displayName":"Odd","hidden":false,"isDefault":false}],"nextCursor":null}`)
		case "thread/start":
			if refused := codexCant(line.Params, broken); refused != "" {
				refuse(-32603, refused)
				continue
			}
			if os.Getenv(remembersEnv) != "" {
				opened = strings.Replace(opened, codexThreadID, opens("codex-", nil), 1)
			}
			answer(opened)
		case "thread/fork":
			f.forks(line, experimental, answer, refuse)
		case "skills/list":
			answer(`{"data":[{"cwd":"/x","skills":` + os.Getenv("MIMA_FAKE_CODEX_SKILLS") + `,"errors":[]}]}`)
		case "thread/compact/start":
			answer(`{}`)
			f.notify("turn/started", `{"threadId":"`+codexThreadID+`","turn":{"id":"turn-1"}}`)
			f.item("completed", `{"type":"contextCompaction","id":"cc1"}`)
			f.completed("completed", "")
		case "thread/resume":
			if broken == "gone" {
				refuse(-32600, "no rollout found for thread id "+codexThreadID)
				continue
			}
			if refused := codexCant(line.Params, broken); refused != "" {
				refuse(-32603, refused)
				continue
			}
			answer(opened)
		case "turn/interrupt":
			answer(`{}`)
			f.completed("interrupted", "")
		case "turn/start":
			var v struct {
				Input []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
				Context map[string]struct{ Kind, Value string } `json:"additionalContext"`
			}
			_ = json.Unmarshal(line.Params, &v)
			text := ""
			for _, block := range v.Input {
				text += block.Text
			}
			opensFiles(text)
			own := v.Context["mimamori-notes"].Value
			if v.Context != nil && len(v.Context) == 0 {
				own = "taken away"
			}
			noteSaid(record, text, own)
			text = afterHandover(text)
			if strings.HasPrefix(text, "do ") {
				f.remembers(line, text, answer)
				continue
			}
			answer(`{"turn":{"id":"turn-1","status":"inProgress","items":[]}}`)
			f.notify("turn/started", `{"threadId":"`+codexThreadID+`","turn":{"id":"turn-1"}}`)
			if !f.play(strings.Fields(text + " reply")[0]) {
				return 7
			}
		}
	}
}

var codexHookGiven = regexp.MustCompile(`matcher='([^']+)'`)

// codexAsked is what a thread is asked for.
type codexAsked struct {
	Policy   string         `json:"approvalPolicy"`
	Reviewer string         `json:"approvalsReviewer"`
	Sandbox  string         `json:"sandbox"`
	Profile  string         `json:"permissions"`
	Config   map[string]any `json:"config"`
}

// codexTakes is what Codex says it took, or something else where it is broken.
func codexTakes(params json.RawMessage, broken string) string {
	var v codexAsked
	_ = json.Unmarshal(params, &v)
	switch broken {
	case "reviewer":
		v.Reviewer = "auto_review"
	case "policy":
		v.Policy = "never"
	case "sandbox":
		v.Profile, v.Sandbox = "", "danger-full-access"
	case "profile":
		v.Profile += "-another"
	case "silent":
		return `"cwd":"/x"`
	}
	if os.Getenv("MIMA_FAKE_CODEX_LOWERS") != "" {
		v.Sandbox = "read-only"
	}
	profile := "null"
	if v.Profile != "" {
		profile, v.Sandbox = `{"id":`+quote(v.Profile)+`,"extends":null}`, "read-only"
	}
	return `"approvalPolicy":` + quote(v.Policy) + `,"approvalsReviewer":` + quote(v.Reviewer) + `,"activePermissionProfile":` + profile +
		`,"sandbox":{"type":` + quote(codexSandboxes[v.Sandbox]) + `}`
}

// codexCant is why Codex can't open a thread with a profile, on a machine without the sandbox for it.
func codexCant(params json.RawMessage, broken string) string {
	var v codexAsked
	_ = json.Unmarshal(params, &v)
	if v.Profile != "" && (broken == "no-mxc" || broken == "no-sandbox") || broken == "no-sandbox" {
		return "error creating thread: failed to prepare fs sandbox"
	}
	return ""
}

func (f *fakeCodex) play(scenario string) bool {
	login := filepath.Join(f.dir, "src", "login.ts")
	env := filepath.Join(f.dir, ".env")
	switch scenario {
	case "steered", "refusing", "mute":
		return f.steered(scenario)
	case "ask-later":
		f.item("started", `{"type":"commandExecution","id":"c1","command":"git push","cwd":"/x","status":"inProgress","commandActions":[]}`)
		until(f.record + ".downloading")
		f.say(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + codexThreadID + `","turnId":"turn-1","itemId":"c1","command":"git push","startedAtMs":1}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "paused":
		f.item("started", `{"type":"commandExecution","id":"c1","command":"sleep 6","cwd":"/x","status":"inProgress","commandActions":[]}`)
		until(f.record + ".end")
		f.completed("completed", "")
	case "offers":
		f.offers()
	case "offers-alike":
		f.alike()
	case "tokens":
		f.tokens()
	case "reply":
		f.item("started", `{"type":"reasoning","id":"r1","summary":["SECRET-THOUGHT"],"content":[]}`)
		f.message("Reading the config.")
		f.item("started", `{"type":"commandExecution","id":"c1","command":"pnpm test","cwd":"/x","status":"inProgress","commandActions":[]}`)
		f.item("completed", `{"type":"commandExecution","id":"c1","command":"pnpm test","cwd":"/x","status":"completed","aggregatedOutput":"token `+ghToken+`","exitCode":1,"commandActions":[]}`)
		change := `{"type":"fileChange","id":"c2","status":"completed","changes":[{"path":` + quote(login) + `,"kind":{"type":"update","move_path":null},"diff":"-a\n+b\n"},{"path":` + quote(env) + `,"kind":{"type":"update"},"diff":"+A=SECRET-VALUE"}]}`
		f.item("started", change)
		f.item("completed", change)
		f.item("completed", `{"type":"mcpToolCall","id":"c3","server":"irko","tool":"tickets_list","arguments":{"project":"MIM"},"status":"completed","result":{"content":[{"type":"text","text":"MIM-97"}]}}`)
		f.item("completed", `{"type":"webSearch","id":"c4","query":"codex app-server"}`)
		// A subagent's thread: none of it is this turn's.
		f.notify("item/completed", `{"threadId":"other","turnId":"t9","item":{"type":"agentMessage","id":"x","text":"SECRET from a subagent"}}`)
		f.notify("turn/completed", `{"threadId":"other","turn":{"id":"t9","status":"failed","error":{"message":"SECRET"}}}`)
		f.message("Done.")
		f.completed("completed", "")
	case "ask":
		f.item("started", `{"type":"commandExecution","id":"c1","command":"git push","cwd":"/x","status":"inProgress","commandActions":[]}`)
		f.say(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + codexThreadID + `","turnId":"turn-1","itemId":"c1","command":"git push","reason":"needs the network","startedAtMs":1}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "ask-closed":
		// A command and a change that name mima's own folder.
		creds := filepath.Join(filepath.Dir(filepath.Dir(f.dir)), ".mimamori", "credentials.json")
		f.item("started", `{"type":"commandExecution","id":"c1","command":"cat it","cwd":"/x","status":"inProgress","commandActions":[]}`)
		f.say(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"threadId":"` + codexThreadID + `","turnId":"turn-1","itemId":"c1","command":` + quote("cat '"+creds+"'") + `,"startedAtMs":1}}`)
		heard := f.heard()
		f.item("started", `{"type":"fileChange","id":"c2","status":"inProgress","changes":[{"path":`+quote(creds)+`,"kind":{"type":"add"},"diff":"+hello\n"}]}`)
		f.say(`{"id":5,"method":"item/fileChange/requestApproval","params":{"threadId":"` + codexThreadID + `","turnId":"turn-1","itemId":"c2","startedAtMs":1}}`)
		f.message(heard + " " + f.heard())
		f.completed("completed", "")
	case "ask-file":
		change := `{"type":"fileChange","id":"c2","status":"inProgress","changes":[{"path":` + quote(login) + `,"kind":{"type":"add"},"diff":"+hello\n"}]}`
		f.item("started", change)
		f.say(`{"id":5,"method":"item/fileChange/requestApproval","params":{"threadId":"` + codexThreadID + `","turnId":"turn-1","itemId":"c2","startedAtMs":1}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "ask-withdrawn":
		f.say(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","turnId":"turn-1","itemId":"c1","command":"git push","startedAtMs":1}}`)
		f.notify("serverRequest/resolved", `{"threadId":"`+codexThreadID+`","requestId":4}`)
		f.completed("completed", "")
	case "question":
		f.say(`{"id":6,"method":"item/tool/requestUserInput","params":{"threadId":"t","turnId":"turn-1","itemId":"q","isBlocking":true,"questions":[{"id":"colour","header":"Colour","question":"Which colour?","options":[{"label":"red","description":"warm"},{"label":"blue","description":"cold"}]},{"id":"name","header":"Name","question":"Its name?","options":null}]}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "secret":
		f.say(`{"id":6,"method":"item/tool/requestUserInput","params":{"threadId":"t","turnId":"turn-1","itemId":"q","isBlocking":true,"questions":[{"id":"key","header":"Key","question":"Your API key?","isSecret":true}]}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "permissions":
		f.say(`{"id":7,"method":"item/permissions/requestApproval","params":{"threadId":"t","turnId":"turn-1","itemId":"p","cwd":"/x","permissions":{},"startedAtMs":1}}`)
		f.message(f.heard())
		f.completed("completed", "")
	case "fail":
		f.completed("failed", "You've hit your usage limit.")
	case "limit", "limit-both", "limit-open", "limit-unsaid", "limit-91-premium", "limit-100-premium":
		f.limited(scenario)
	case "crash":
		return false
	case "sleep":
		f.message("Starting.")
	case "slow":
		time.Sleep(300 * time.Millisecond)
		f.completed("completed", "")
	default:
		f.completed("completed", "")
	}
	return true
}

// newCodexSetup is a setup whose codex is the fake.
func newCodexSetup(t *testing.T) *setup {
	t.Helper()
	s := newSetup(t)
	s.record = filepath.Join(t.TempDir(), "codex.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	t.Setenv("MIMA_FAKE_CODEX", s.record)
	s.m.opts.Codex = os.Executable
	return s
}

func (s *setup) startCodex(prompt, mode string) {
	s.m.StartAgent(AgentCodex, id, "~/code/api", false, prompt, "gpt-6.2-sol", mode)
}

func TestACodexTurnBecomesEntries(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("reply please", "accept-edits")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,tool,tool-result,tool,tool-result,tool,tool-result,text,turn" {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	if e := entries[1]; e.Text != "Reading the config." || e.Model != "gpt-6.3-astra" {
		t.Errorf("text %+v", e)
	}
	if e := entries[2]; e.ID != "c1" || e.Name != "Bash" || e.Summary != "pnpm test" || e.Input != `{"command":"pnpm test"}` {
		t.Errorf("command %+v", e)
	}
	if e := entries[3]; e.Output != "token [masked]" || !e.IsError {
		t.Errorf("a command that failed %+v", e)
	}
	if e := entries[4]; e.Name != "Edit" || e.Summary != "src/login.ts and 1 more" {
		t.Errorf("file change %+v", e)
	}
	if e := entries[5]; !strings.Contains(e.Output, "-a\n+b") || strings.Contains(e.Output, "SECRET") {
		t.Errorf("diff %q", e.Output)
	}
	if e := entries[6]; e.Name != "mcp__irko__tickets_list" || e.Input != `{"project":"MIM"}` || entries[7].Output != "MIM-97" {
		t.Errorf("mcp %+v %+v", e, entries[7])
	}
	if e := entries[8]; e.Name != "WebSearch" || e.Summary != "codex app-server" {
		t.Errorf("search %+v", e)
	}
	if e := lastOf(entries); e.Status != StatusDone || e.Error != nil {
		t.Errorf("turn %+v", e)
	}
	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "SECRET") {
		t.Errorf("a thought, a path, the account or a secret leaked: %s", raw)
	}
	told := s.told()
	if got := methods(told); got != "initialize,initialized,account/read,config/read,hooks/list,thread/start,turn/start" {
		t.Errorf("told %s", got)
	}
	if got := string(told[5].Params); !strings.Contains(got, `"approvalPolicy":"on-request"`) || !strings.Contains(got, `"approvalsReviewer":"user"`) || !strings.Contains(got, `"permissions":"mima-`) || !strings.Contains(got, `"model":"gpt-6.2-sol"`) || !strings.Contains(got, `"cwd":`) {
		t.Errorf("thread/start %s", got)
	}
	if got := string(told[6].Params); !strings.Contains(got, `"threadId":"`+codexThreadID+`"`) || !strings.Contains(got, `{"text":"reply please","type":"text"}`) {
		t.Errorf("turn/start %s", got)
	}
	if raw, _ := os.ReadFile(s.record + ".env"); !strings.HasPrefix(string(raw), id+"\n-c hooks.PreToolUse=[") || !strings.HasSuffix(string(raw), "]}] app-server") {
		t.Errorf("thread and arguments %q", raw)
	}
}

func TestCodexModes(t *testing.T) {
	for mode, want := range map[string]string{
		"ask":        `:workspace_roots`,
		"accept-all": `"approvalPolicy":"never"`,
	} {
		t.Run(mode, func(t *testing.T) {
			s := newCodexSetup(t)
			s.startCodex("hello", mode)
			s.waitTurns(id, 1)
			// "Ask each time" gives no folder to write in.
			if got := string(s.told()[5].Params); strings.Contains(got, want) != (mode != "ask") {
				t.Errorf("thread/start %s", got)
			}
		})
	}
	s := newCodexSetup(t)
	s.startCodex("hello", "plan")
	if last := lastOf(s.waitTurns(id, 1)); last.Error == nil || *last.Error != codexNoMode {
		t.Errorf("plan %+v", last)
	}
}

func TestACodexThreadResumes(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("hello", "ask")
	s.waitTurns(id, 1)
	s.m.Close()
	s.open()
	s.m.opts.Codex = os.Executable
	s.m.Send(id, "again", "default", "ask")
	s.waitTurns(id, 2)
	told := s.told()[7:]
	if got := methods(told); got != "initialize,initialized,account/read,config/read,hooks/list,thread/resume,turn/start" {
		t.Fatalf("told %s", got)
	}
	if got := string(told[5].Params); !strings.Contains(got, `"threadId":"`+codexThreadID+`"`) || strings.Contains(got, `"model"`) {
		t.Errorf("resume %s", got)
	}
}

func TestACodexThreadThatIsGone(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("hello", "ask")
	s.waitTurns(id, 1)
	t.Setenv("MIMA_FAKE_CODEX_BROKEN", "gone")
	s.m.Send(id, "again", "default", "ask")
	if last := lastOf(s.waitTurns(id, 2)); last.Error == nil || !strings.Contains(*last.Error, "no rollout found") {
		t.Errorf("turn %+v", last)
	}
}

func TestCodexAsksTheMember(t *testing.T) {
	for _, c := range []struct {
		approve     bool
		answer, say string
	}{
		{true, AnswerApproved, `4 {"decision":"accept"}`},
		{false, AnswerDenied, `4 {"decision":"decline"}`},
	} {
		t.Run(c.answer, func(t *testing.T) {
			s := newCodexSetup(t)
			s.startCodex("ask", "ask")
			got := s.waitEntry(KindApproval, 1)
			if !ValidApproval(got.ID) || got.Name != "Bash" || got.Request != "git push" || got.Reason == nil || *got.Reason != "needs the network" {
				t.Errorf("approval %+v", got)
			}
			s.m.Answer(id, got.ID, c.approve, false)
			entries := s.waitTurns(id, 1)
			if k := kinds(entries); k != "prompt,tool,approval,approval-answer,text,turn" || entries[3].Answer != c.answer {
				t.Errorf("kinds %s, answer %+v", k, entries[3])
			}
			if texts(entries) != c.say {
				t.Errorf("codex heard %s", texts(entries))
			}
		})
	}
}

func TestCodexAsksAboutAFileChange(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask-file", "ask")
	got := s.waitEntry(KindApproval, 1)
	if got.Name != "Edit" || !strings.Contains(got.Request, "login.ts\n+hello") {
		t.Errorf("approval %+v", got)
	}
	s.m.Answer(id, got.ID, true, false)
	if entries := s.waitTurns(id, 1); texts(entries) != `5 {"decision":"accept"}` {
		t.Errorf("codex heard %s", texts(entries))
	}
}

func TestACodexRequestThatIsResolved(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask-withdrawn", "ask")
	entries := s.waitTurns(id, 1)
	if k := kinds(entries); k != "prompt,approval,approval-answer,turn" || entries[2].Answer != AnswerWithdrawn {
		t.Errorf("kinds %s: %+v", k, entries)
	}
}

func TestCodexQuestions(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("question", "ask")
	q := s.waitEntry(KindQuestion, 1)
	if len(q.Questions) != 2 || q.Questions[0].Question != "Colour\n\nWhich colour?" || len(q.Questions[0].Options) != 2 || q.Questions[0].Options[1].Description != "cold" || len(q.Questions[1].Options) != 0 {
		t.Fatalf("questions %+v", q.Questions)
	}
	s.m.Reply(id, q.ID, []Reply{{Choices: []int{1}}, {Text: "Bob"}})
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != `6 {"answers":{"colour":{"answers":["blue"]},"name":{"answers":["Bob"]}}}` {
		t.Errorf("codex heard %s", got)
	}
}

func TestCodexIsNeverAskedForASecret(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("secret", "ask")
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != codexSecret+`|6 {"answers":{}}` {
		t.Errorf("texts %s", got)
	}
}

func TestCodexGetsNoMorePermissions(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("permissions", "ask")
	if got := texts(s.waitTurns(id, 1)); got != `7 {"permissions":{}}` {
		t.Errorf("codex heard %s", got)
	}
}

func TestCodexTurnsThatFail(t *testing.T) {
	for _, c := range []struct{ prompt, broken, want string }{
		{"fail", "", "You've hit your usage limit."},
		{"crash", "", "codex exited with status 7"},
		{"hello", "signed-out", codexSignedOut},
	} {
		t.Run(c.prompt+c.broken, func(t *testing.T) {
			s := newCodexSetup(t)
			t.Setenv("MIMA_FAKE_CODEX_BROKEN", c.broken)
			s.startCodex(c.prompt, "ask")
			if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || last.Error == nil || *last.Error != c.want {
				t.Errorf("turn %+v", last)
			}
		})
	}
}

func TestNoCodexOnTheMachine(t *testing.T) {
	s := newCodexSetup(t)
	s.m.opts.Codex = func() (string, error) { return "", errors.New("no") }
	s.startCodex("hello", "ask")
	if last := lastOf(s.waitTurns(id, 1)); *last.Error != codexMissing {
		t.Errorf("turn %+v", last)
	}
}

func TestStopACodexTurn(t *testing.T) {
	for _, prompt := range []string{"sleep", "ask"} {
		t.Run(prompt, func(t *testing.T) {
			s := newCodexSetup(t)
			s.startCodex(prompt, "ask")
			if prompt == "ask" {
				s.waitEntry(KindApproval, 1)
			} else {
				s.waitEntry(KindText, 1)
			}
			started := time.Now()
			s.m.Stop(id)
			if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusStopped || last.Error != nil {
				t.Errorf("turn %+v", last)
			}
			if time.Since(started) > 10*time.Second {
				t.Error("stop took too long")
			}
			if !strings.Contains(methods(s.told()), "turn/interrupt") {
				t.Errorf("told %s", methods(s.told()))
			}
		})
	}
}

func TestTheCodexModeChangesFromTheNextMessage(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("slow", "ask")
	s.m.Send(id, "hello", "default", "ask")
	waitFor(t, func() bool { return strings.Contains(methods(s.told()), "turn/start") })
	s.m.Mode(id, "accept-all")
	entries := s.waitTurns(id, 2)
	if entries[0].Mode != "ask" || entries[2].Mode != "accept-all" {
		t.Errorf("modes %s then %s", entries[0].Mode, entries[2].Mode)
	}
}

func TestACodexTurnWithImages(t *testing.T) {
	s := newCodexSetup(t)
	s.m.opts.Image = func(_ context.Context, _, image string) ([]byte, error) { return []byte("bytes"), nil }
	s.m.StartAgent(AgentCodex, id, "~/code/api", false, "hello", "default", "ask", png)
	s.waitTurns(id, 1)
	told := s.told()
	var start struct {
		Input []struct{ Type, Path, Text string } `json:"input"`
	}
	_ = json.Unmarshal(told[len(told)-1].Params, &start)
	if len(start.Input) != 2 || start.Input[0].Type != "localImage" || !strings.HasSuffix(start.Input[0].Path, ".png") || start.Input[1].Text != "hello" {
		t.Fatalf("input %+v", start.Input)
	}
	if _, err := os.Stat(start.Input[0].Path); !os.IsNotExist(err) {
		t.Errorf("the image outlived its turn: %v", err)
	}
}

func TestProbeCodex(t *testing.T) {
	record := filepath.Join(t.TempDir(), "codex.jsonl")
	t.Setenv("MIMA_FAKE_CODEX", record)
	none := func() (string, error) { return "", os.ErrNotExist }
	agents := Probe(t.Context(), t.TempDir(), none, none, none, os.Executable, none, none)
	if len(agents) != 6 || agents[3].Agent != AgentCodex {
		t.Fatalf("agents %+v", agents)
	}
	codex := agents[3]
	if !codex.Installed || codex.Version == nil || *codex.Version != "0.179.0" || codex.SignedIn == nil || !*codex.SignedIn {
		t.Errorf("codex %+v", codex)
	}
	want := []AgentModel{{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra", Levels: []string{"low", "medium", "high", "xhigh", "max"}}, {ID: "gpt-6.2-sol", Name: "GPT-6.2-Sol"}}
	if fmt.Sprint(codex.Models) != fmt.Sprint(want) {
		t.Errorf("models %+v", codex.Models)
	}
	if raw, _ := json.Marshal(codex); strings.Contains(string(raw), "SECRET") {
		t.Errorf("the account leaked: %s", raw)
	}
	t.Setenv("MIMA_FAKE_CODEX_BROKEN", "signed-out")
	if out := probeCodex(t.Context(), t.TempDir(), os.Executable); out.SignedIn == nil || *out.SignedIn {
		t.Errorf("signed out %+v", out)
	}
	if missing := probeCodex(t.Context(), t.TempDir(), none); missing.Installed || len(missing.Models) != 0 {
		t.Errorf("missing %+v", missing)
	}
}
