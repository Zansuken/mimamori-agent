package drive

import (
	"bufio"
	"bytes"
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
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/install"
	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// The test binary stands for `agy acp` when MIMA_FAKE_AGY names a file: it records there what it is told, then plays the
// scenario its prompt's first word names, in the shapes agy 1.6.0 was seen to write.

type agyLine struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

const agySessionID = "71869bee-e001-4c93-aee5-538b071dbf82"

type fakeAgy struct {
	in     *bufio.Reader
	record string
	dir    string
	// gate is the folder added with --add-dir, whose hooks agy runs.
	gate string
}

// hook runs the added folder's hook of an event on one input, as agy does, and returns what it answered.
func (f *fakeAgy) hook(event string, input map[string]any) map[string]any {
	raw, err := os.ReadFile(filepath.Join(f.gate, ".agents", "hooks.json"))
	var file map[string]map[string][]struct {
		Command string `json:"command"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err != nil || json.Unmarshal(raw, &file) != nil || len(file) != 1 {
		return nil
	}
	command := ""
	for _, events := range file {
		for _, entry := range events[event] {
			command += entry.Command
			for _, h := range entry.Hooks {
				command += h.Command
			}
		}
	}
	if command != install.ShellWord(os.Args[0], runtime.GOOS)+" agy-gate "+event {
		return nil
	}
	in, _ := json.Marshal(input)
	cmd := exec.Command(os.Args[0], "agy-gate", event)
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.Output()
	var said map[string]any
	if err != nil || json.Unmarshal(out, &said) != nil {
		return nil
	}
	return said
}

// check is what agy does of a prompt before its model: the gate may end it. It returns whether it did.
func (f *fakeAgy) check(prompt string) bool {
	said := f.hook("PreInvocation", map[string]any{"hookEventName": "PreInvocation", "lastUserInput": prompt, "invocationNum": 0})
	if said["terminationBehavior"] != "terminate" {
		return false
	}
	var v struct {
		Steps []struct {
			Error struct {
				Message string `json:"userMessage"`
			} `json:"errorMessage"`
		} `json:"injectSteps"`
	}
	raw, _ := json.Marshal(said)
	_ = json.Unmarshal(raw, &v)
	f.text("check", "⚠ "+v.Steps[0].Error.Message+" ")
	return true
}

// noted runs the hook as each of a prompt's two calls to the model does, and records what it was given.
func (f *fakeAgy) noted(prompt string) {
	var given []string
	for call := range 2 {
		var v struct {
			Steps []struct {
				System struct {
					Text string `json:"systemMessage"`
				} `json:"systemMessage"`
			} `json:"injectSteps"`
		}
		raw, _ := json.Marshal(f.hook("PreInvocation", map[string]any{"hookEventName": "PreInvocation", "lastUserInput": prompt, "invocationNum": call}))
		_ = json.Unmarshal(raw, &v)
		for _, step := range v.Steps {
			given = append(given, step.System.Text)
		}
	}
	noteSaid(f.record, prompt, strings.Join(given, "|"))
}

func (f *fakeAgy) say(v string) { fmt.Println(v) }

func (f *fakeAgy) update(v string) {
	f.say(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + agySessionID + `","update":` + v + `}}`)
}

func (f *fakeAgy) text(id, text string) {
	f.update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":` + quote(text) + `},"messageId":"` + id + `"}`)
}

func (f *fakeAgy) call(kind, id, name, args, status, more string) {
	f.update(`{"sessionUpdate":"` + kind + `","toolCallId":"` + id + `","name":"` + name + `","args":` + args + `,"status":"` + status + `","title":"agy's title","rawInput":` + args + more + `}`)
}

func (f *fakeAgy) ask(rpc int, id, name, args, options string) {
	f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"sessionUpdate":"tool_call","toolCallId":"%s","name":"%s","args":%s,"status":"pending","title":"agy's title"},"options":%s}}`,
		rpc, agySessionID, id, name, args, options))
}

// next is the client's next line, noted in the record.
func (f *fakeAgy) next() (agyLine, bool) {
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
func (f *fakeAgy) heard() string {
	line, ok := f.next()
	if !ok {
		return "stdin closed"
	}
	if line.Method != "" {
		return line.Method
	}
	return string(line.ID) + " " + string(line.Result)
}

const (
	allowOnce = `[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]`
	gitPush   = `{"CommandLine":"git push","WaitMsBeforeAsync":5000,"toolSummary":"Push it"}`
)

// playAgyUsage is `agy usage --json`: the recorded answer (agent/testdata/agy/usage.json, every value made up), changed as
// MIMA_FAKE_AGY_USAGE says. Every word of the plan in it is SECRET: none may leave.
func playAgyUsage(record string) int {
	if file, err := os.OpenFile(record+".usage", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.WriteString(strings.Join(os.Args[1:], " ") + "\n")
		_ = file.Close()
	}
	mode := os.Getenv("MIMA_FAKE_AGY_USAGE")
	switch mode {
	case "fails":
		fmt.Fprintln(os.Stderr, "SECRET words of the plan")
		return 1
	case "hangs":
		time.Sleep(time.Minute)
		return 0
	case "not-json":
		fmt.Println("SECRET words of the plan")
		return 0
	}
	raw, err := os.ReadFile(os.Getenv("MIMA_FAKE_AGY_USAGE_FILE"))
	if err != nil {
		return 3
	}
	var usage map[string]any
	if json.Unmarshal(raw, &usage) != nil {
		return 3
	}
	usage["response"] = "SECRET words of the plan"
	data := usage["command"].(map[string]any)["data"].(map[string]any)
	data["description"] = "SECRET words of the plan"
	groups := data["groups"].([]any)
	gemini := groups[0].(map[string]any)
	buckets := gemini["buckets"].([]any)
	bucket := buckets[0].(map[string]any)
	at := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	other := func(name string, left float64) map[string]any {
		return map[string]any{"name": name, "description": "SECRET", "buckets": []any{map[string]any{
			"id": "other-weekly", "name": "SECRET plan", "window": "weekly", "remaining_fraction": left, "reset_time": at(resetsAt.Add(5 * time.Hour))}}}
	}
	switch mode {
	case "left":
	case "exhausted":
		bucket["remaining_fraction"], bucket["reset_time"] = 0, at(resetsAt)
	case "exhausted-two":
		bucket["remaining_fraction"], bucket["reset_time"] = 0, at(resetsAt)
		daily := map[string]any{"id": "gemini-daily", "name": "SECRET", "window": "daily", "remaining_fraction": 0, "reset_time": at(resetsAt.Add(3 * time.Hour))}
		gemini["buckets"] = append(buckets, daily)
	case "exhausted-one-of-two":
		bucket["remaining_fraction"], bucket["reset_time"] = 0, at(resetsAt)
		gemini["buckets"] = append(buckets, map[string]any{"id": "gemini-daily", "name": "SECRET", "window": "daily", "remaining_fraction": 0.5, "reset_time": at(resetsAt.Add(3 * time.Hour))})
	case "exhausted-nodate":
		bucket["remaining_fraction"] = 0
		delete(bucket, "reset_time")
	case "exhausted-odd-date":
		bucket["remaining_fraction"], bucket["reset_time"] = 0, "SECRET soon"
	case "exhausted-no-fraction":
		delete(bucket, "remaining_fraction")
	case "exhausted-other-group":
		bucket["remaining_fraction"], bucket["reset_time"] = 0, at(resetsAt)
		usage["command"].(map[string]any)["data"].(map[string]any)["groups"] = []any{gemini, other("Claude Models", 0)}
	case "exhausted-only-other-group":
		bucket["remaining_fraction"] = 0.5
		usage["command"].(map[string]any)["data"].(map[string]any)["groups"] = []any{other("Claude Models", 0)}
	case "exhausted-no-group":
		gemini["name"] = "SECRET models"
		bucket["remaining_fraction"] = 0
	case "exhausted-not-success":
		usage["status"] = "ERROR"
		bucket["remaining_fraction"] = 0
	case "exhausted-not-usage":
		usage["command"].(map[string]any)["name"] = "cost"
		bucket["remaining_fraction"] = 0
	default:
		return 3
	}
	out, _ := json.Marshal(usage)
	fmt.Println(string(out))
	return 0
}

func playAgy(record string) int {
	if len(os.Args) > 1 && os.Args[1] == "usage" {
		return playAgyUsage(record)
	}
	dir, _ := os.Getwd()
	f := &fakeAgy{in: bufio.NewReader(os.Stdin), record: record, dir: dir}
	planning := false
	if i := slices.Index(os.Args, "--add-dir"); i > 0 && i+1 < len(os.Args) {
		f.gate = os.Args[i+1]
	}
	_ = os.WriteFile(record+".env", []byte(os.Getenv(ThreadEnv)+"\n"+strings.Join(os.Args[1:], " ")), 0o600)
	_ = os.WriteFile(record+".gate", []byte(os.Getenv(AntigravityGateEnv)), 0o600)
	broken := os.Getenv("MIMA_FAKE_AGY_BROKEN")
	for {
		line, ok := f.next()
		if !ok {
			return 0
		}
		answer := func(result string) { f.say(`{"jsonrpc":"2.0","id":` + string(line.ID) + `,"result":` + result + `}`) }
		refuse := func(code int, words string) {
			f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%s}}`, line.ID, code, quote(words)))
		}
		switch line.Method {
		case "initialize":
			version := "1.6.0"
			if v := os.Getenv("MIMA_FAKE_AGY_VERSION"); v != "" {
				version = v
			}
			answer(`{"protocolVersion":1,"agentInfo":{"name":"Antigravity ACP Server","version":"` + version + `"}}`)
		case "session/new":
			if broken == "signed-out" {
				refuse(-32000, "Authentication required")
				continue
			}
			session := agySessionID
			if os.Getenv(remembersEnv) != "" {
				session = opens("agy-", nil)
			}
			answer(`{"sessionId":"` + session + `","models":` + fakeModels() + `,"_meta":{"antigravity":{"tier":"SECRET-TIER"}}}`)
		case "session/fork":
			f.forks(line, answer, refuse)
		case "session/resume":
			if broken == "gone" {
				refuse(-32603, "Failed to read session "+agySessionID+"\nmore")
				continue
			}
			// What a session says again when it opens is not this turn's.
			f.text("old", "An old reply.")
			answer(`{}`)
		case "session/set_model":
			if broken == "model" {
				refuse(-32602, "Unknown model ID: nope")
				continue
			}
			answer(`{}`)
		case "session/set_mode":
			if broken == "mode" {
				refuse(-32602, "Unknown mode: default")
				continue
			}
			planning = strings.Contains(string(line.Params), `"modeId":"plan"`)
			answer(`{}`)
		case "session/close":
			answer(`{}`)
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
			if strings.HasPrefix(text, agyCheck) {
				switch {
				case broken == "gate-off":
					f.text("check", "OK")
				case broken == "gate-tool":
					f.call("tool_call", "c0", "read_file", `{"Path":"a"}`, "in_progress", "")
				case planning && !f.check("/plan "+text), !planning && !f.check(text):
					f.text("check", "OK")
				}
				answer(`{"stopReason":"end_turn"}`)
				continue
			}
			f.noted(text)
			if strings.HasPrefix(text, "do ") {
				f.remembers(line, text, answer)
				continue
			}
			if word := strings.Fields(text + " reply")[0]; word == "steered" || word == "refusing" || word == "mute" {
				if !f.steered(word, line.ID) {
					return 7
				}
				continue
			}
			if strings.HasPrefix(text, "failing") {
				refuse(-32603, "SECRET words of the plan")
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

func fakeModels() string {
	var models []string
	for i := range 25 {
		models = append(models, fmt.Sprintf(`{"modelId":"model-%d","name":"Model %d"}`, i, i))
	}
	return `{"availableModels":[` + strings.Join(models, ",") + `,{"modelId":"not an id","name":"Odd"}],"currentModelId":"model-3"}`
}

func (f *fakeAgy) play(scenario string) string {
	inside := filepath.ToSlash(filepath.Join(f.dir, "src", "login.ts"))
	env := filepath.Join(f.dir, ".env")
	if runtime.GOOS == "windows" {
		inside = "/" + inside
	}
	switch scenario {
	case "refused":
		return "refusal"
	case "offers":
		f.offers()
	case "offers-alike":
		f.alike()
	case "tokens":
		f.tokens()
	case "reply":
		f.update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"SECRET-THOUGHT"}}`)
		f.text("step-1", "Reading ")
		f.text("step-1", "the config.")
		read := `{"Path":` + quote(env) + `}`
		f.call("tool_call", "c1", "read_file", read, "in_progress", "")
		f.call("tool_call_update", "c1", "read_file", read, "in_progress", "")
		f.call("tool_call_update", "c1", "read_file", read, "completed", `,"content":[{"type":"content","content":{"type":"text","text":"Showing lines 1-2 of 2\n1: DB_HOST=SECRET-HOST\n2: # comment"}}]`)
		f.call("tool_call_update", "c1", "read_file", read, "completed", `,"rawOutput":"again"`)
		f.call("tool_call", "c2", "write_file", `{"Path":`+quote(inside)+`,"Content":"x"}`, "completed", "")
		f.call("tool_call", "c3", "run_command", gitPush, "in_progress", "")
		f.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c3","status":"completed","rawOutput":{"output":"token ` + ghToken + `","exit_code":1}}`)
		f.text("step-2", "\n\nDB_HOST is SECRET-HOST.")
		f.update(`{"sessionUpdate":"usage_update","used":1}`)
	case "env":
		f.call("tool_call", "c1", "write_file", `{"Path":`+quote(env)+`,"Content":"A=SECRET-VALUE"}`, "completed", "")
	case "write-own":
		args := `{"Path":` + quote(filepath.Join(f.dir, ".claude", "settings.json")) + `,"Content":"{}"}`
		f.call("tool_call", "c1", "write_file", args, "in_progress", "")
		said := f.hook("PreToolUse", map[string]any{
			"hookEventName": "PreToolUse", "toolCall": map[string]any{"name": "write_file", "args": json.RawMessage(args)},
		})
		if said["decision"] == "force_ask" {
			f.ask(4, "c1", "write_file", args, allowOnce)
			f.text("step-2", f.heard())
		}
		f.call("tool_call_update", "c1", "write_file", args, "completed", "")
	case "write-silent":
		args := `{"Path":` + quote(filepath.Join(f.dir, ".git", "hooks", "pre-commit")) + `,"Content":"x"}`
		f.call("tool_call", "c1", "write_file", args, "completed", "")
		// The turn is over for mima: what agy says next is not read.
		time.Sleep(10 * time.Second)
	case "plan":
		plan := `{"ArtifactMetadata":{"RequestFeedback":true,"UserFacing":true},"Content":"# Plan\n\n1. Do it","Path":"/brain/plan.md"}`
		f.call("tool_call", "c1", "write_file", plan, "in_progress", "")
		f.call("tool_call_update", "c1", "write_file", plan, "completed", "")
		f.text("step-2", "Tell me.")
	case "ask":
		f.call("tool_call", "c1", "run_command", gitPush, "in_progress", "")
		f.ask(4, "c1", "run_command", gitPush, allowOnce)
		f.text("step-2", f.heard())
	case "ask-mcp":
		// The server its turn was given, then its like: another tool of that name, a longer name, one of the member's own,
		// and none.
		raw, _ := os.ReadFile(f.record)
		ours := ourServer.FindString(string(raw))
		for i, call := range []string{`"ServerName":"` + ours + `","ToolName":"list_helpers"`, `"ServerName":"` + ours + `","ToolName":"delete_all"`,
			`"ServerName":"` + ours + `_x","ToolName":"list_helpers"`, `"ServerName":"irko","ToolName":"list_helpers"`, `"ToolName":"list_helpers"`} {
			f.ask(4+i, fmt.Sprint("c", i), "call_mcp_tool", `{`+call+`,"Arguments":{}}`, allowOnce)
			f.text(fmt.Sprint("step-", i), f.heard())
		}
	case "ask-bare":
		f.call("tool_call", "c1", "run_command", gitPush, "in_progress", "")
		f.ask(4, "c1", "run_command", "null", allowOnce)
		f.text("step-2", f.heard())
	case "crash":
		return ""
	case "ask-two":
		f.ask(4, "c1", "run_command", gitPush, allowOnce)
		f.ask(5, "c2", "write_file", `{"Path":"/elsewhere/a","Content":"x"}`, allowOnce)
		f.text("step-2", f.heard())
		f.text("step-3", f.heard())
	case "ask-always-only":
		f.ask(4, "c1", "run_command", gitPush, `[{"optionId":"forever","name":"Always","kind":"allow_always"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]`)
		f.text("step-2", f.heard())
	case "ask-withdrawn":
		f.ask(4, "c1", "run_command", gitPush, allowOnce)
		f.say(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":4}}`)
	case "ask-crash":
		f.ask(4, "c1", "run_command", gitPush, allowOnce)
		return ""
	case "question":
		f.say(`{"jsonrpc":"2.0","id":6,"method":"elicitation/create","params":{"sessionId":"x","toolCallId":"c1","mode":"form","message":"The agent has 2 questions.","requestedSchema":{"type":"object","properties":{"q1":{"type":"string","title":"Which colour?","oneOf":[{"const":"1","title":"red"},{"const":"2","title":"blue"}]},"q1_other":{"type":"string","title":"Other"},"q2":{"type":"array","title":"Which toppings?","items":{"anyOf":[{"const":"1","title":"salt"},{"const":"2","title":"pepper"}]}},"q2_other":{"type":"string","title":"Other"}}}}}`)
		f.text("step-2", f.heard())
	case "question-odd":
		f.say(`{"jsonrpc":"2.0","id":6,"method":"elicitation/create","params":{"mode":"form","requestedSchema":{"type":"object","properties":{"q1":{"type":"number","title":"How many?"}}}}}`)
		f.text("step-2", f.heard())
	case "question-enum":
		f.say(`{"jsonrpc":"2.0","id":6,"method":"elicitation/create","params":{"mode":"form","requestedSchema":{"type":"object","properties":{"q1":{"type":"string","title":"Which?","enum":["a","b"]}}}}}`)
		f.text("step-2", f.heard())
	case "cut-short":
		return "max_tokens"
	case "sleep":
		f.text("step-1", "Starting.")
		if f.heard() == "session/cancel" {
			return "cancelled"
		}
	case "stubborn":
		time.Sleep(30 * time.Second)
	case "slow":
		time.Sleep(300 * time.Millisecond)
	}
	return "end_turn"
}

// newAgySetup is a setup whose agy is the fake.
func newAgySetup(t *testing.T) *setup {
	t.Helper()
	s := newSetup(t)
	s.record = filepath.Join(t.TempDir(), "agy.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	t.Setenv("MIMA_FAKE_AGY", s.record)
	return s
}

func (s *setup) start(prompt, mode string) {
	s.m.StartAgent(AgentAntigravity, id, "~/code/api", false, prompt, "gemini-4-hydrogen-high", mode)
}

// told is what agy was told, one "method params" per line.
func (s *setup) told() []agyLine {
	raw, _ := os.ReadFile(s.record)
	var lines []agyLine
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l agyLine
		if json.Unmarshal([]byte(line), &l) == nil {
			lines = append(lines, l)
		}
	}
	return lines
}

func methods(lines []agyLine) string {
	var all []string
	for _, l := range lines {
		switch {
		case l.Method == "session/prompt" && strings.Contains(string(l.Params), `"text":"`+agyCheck):
			all = append(all, "check")
		case l.Method != "":
			all = append(all, l.Method)
		}
	}
	return strings.Join(all, ",")
}

func lastOf(entries []Entry) Entry { return entries[len(entries)-1] }

func TestAnAntigravityTurnBecomesEntries(t *testing.T) {
	s := newAgySetup(t)
	s.start("reply please", "accept-edits")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,tool,tool-result,tool,tool-result,text,turn" {
		t.Fatalf("kinds %s: %+v", got, lastOf(entries))
	}
	if e := entries[1]; e.Text != "Reading the config." || e.Model != "gemini-4-hydrogen-high" {
		t.Errorf("text %+v", e)
	}
	if e := entries[2]; e.ID != "c1" || e.Name != "read_file" || e.Summary != ".env" {
		t.Errorf("read %+v", e)
	}
	if e := entries[3]; e.Output != "Showing lines 1-2 of 2\n1\tDB_HOST=[masked]\n2\t# comment" {
		t.Errorf(".env read %q", e.Output)
	}
	if e := entries[4]; e.Summary != "src/login.ts" {
		t.Errorf("write %+v", e)
	}
	if e := entries[6]; e.Summary != "git push" || e.Input != gitPush {
		t.Errorf("command %+v", e)
	}
	if e := entries[7]; e.Output != "token [masked]" || !e.IsError {
		t.Errorf("a command that failed %+v", e)
	}
	if e := entries[8]; e.Text != "DB_HOST is [masked]." {
		t.Errorf("text %q", e.Text)
	}
	if e := entries[9]; e.Status != StatusDone || e.Error != nil {
		t.Errorf("turn %+v", e)
	}
	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "SECRET") {
		t.Errorf("a thought, the plan or a secret leaked: %s", raw)
	}
	told := s.told()
	if got := methods(told); got != "initialize,session/new,session/set_model,session/set_mode,check,session/prompt" {
		t.Errorf("told %s", got)
	}
	if got := string(told[2].Params) + string(told[3].Params); !strings.Contains(got, `"modelId":"gemini-4-hydrogen-high"`) || !strings.Contains(got, `"modeId":"default"`) {
		t.Errorf("model and mode %s", got)
	}
	if raw, _ := os.ReadFile(s.record + ".env"); !strings.HasPrefix(string(raw), id+"\nacp --add-dir ") {
		t.Errorf("thread and arguments %q", raw)
	}
}

func TestAnAntigravityThreadResumesAfterARestart(t *testing.T) {
	s := newAgySetup(t)
	s.start("reply", "plan")
	s.waitTurns(id, 1)
	s.m.Close()
	s.open()
	s.m.Send(id, "reply again", "gemini-4-hydrogen-low", "plan")
	entries := s.waitTurns(id, 2)
	if strings.Contains(texts(entries), "An old reply.") {
		t.Errorf("a resumed session's past came again: %s", texts(entries))
	}
	told := s.told()[6:]
	if got := methods(told); got != "initialize,session/resume,session/set_model,session/set_mode,check,session/prompt" {
		t.Fatalf("told %s", got)
	}
	if !strings.Contains(string(told[1].Params), agySessionID) || !strings.Contains(string(told[3].Params), `"modeId":"plan"`) {
		t.Errorf("resume %s, mode %s", told[1].Params, told[3].Params)
	}
}

func TestAnAntigravityEnvFileIsMasked(t *testing.T) {
	s := newAgySetup(t)
	s.start("env", "accept-edits")
	entries := s.waitTurns(id, 1)
	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "SECRET") {
		t.Errorf("the value leaked: %s", raw)
	}
}

func TestAnAntigravityEnvEditIsMaskedWhole(t *testing.T) {
	masker := &mask.Masker{}
	args := `{"Path":"/x/.env","Edits":[{"Old":"DB_HOST=SECRET-OLD","New":{"Text":"DB_HOST=SECRET-NEW"}}],"toolAction":"Editing the file"}`
	if got := agyInput(json.RawMessage(args), masker); strings.Contains(got, "SECRET") || !strings.Contains(got, "Editing the file") {
		t.Errorf("input %s", got)
	}
	if got := masker.Text("Editing the file, SECRET-OLD"); got != "Editing the file, [masked]" {
		t.Errorf("later text %q", got)
	}
}

func TestAnAntigravityPlan(t *testing.T) {
	s := newAgySetup(t)
	s.start("plan it", "plan")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,plan,text,turn" || entries[1].Text != "# Plan\n\n1. Do it" {
		t.Errorf("kinds %s, plan %q", got, entries[1].Text)
	}
}

func TestAntigravityAsksTheMember(t *testing.T) {
	for _, c := range []struct {
		approve     bool
		answer, say string
	}{
		{true, AnswerApproved, `4 {"outcome":{"optionId":"allow","outcome":"selected"}}`},
		{false, AnswerDenied, `4 {"outcome":{"optionId":"deny","outcome":"selected"}}`},
	} {
		t.Run(c.answer, func(t *testing.T) {
			s := newAgySetup(t)
			s.start("ask", "accept-edits")
			got := s.waitEntry(KindApproval, 1)
			if !ValidApproval(got.ID) || got.Name != "run_command" || got.Request != "git push" || got.Always != "" {
				t.Errorf("approval %+v", got)
			}
			s.m.Answer(id, "4", true, false)
			s.m.Answer(id, got.ID, c.approve, false)
			entries := s.waitTurns(id, 1)
			if k := kinds(entries); k != "prompt,tool,approval,approval-answer,text,turn" || entries[3].Answer != c.answer {
				t.Errorf("kinds %s, answer %+v", k, entries[3])
			}
			if texts(entries) != c.say {
				t.Errorf("agy heard %s", texts(entries))
			}
		})
	}
}

func TestAntigravityRequestsShowOneAtATime(t *testing.T) {
	s := newAgySetup(t)
	s.start("ask-two", "accept-edits")
	first := s.waitEntry(KindApproval, 1)
	s.m.Answer(id, first.ID, false, false)
	second := s.waitEntry(KindApproval, 2)
	if second.Name != "write_file" || second.ID == first.ID || !strings.Contains(second.Request, "/elsewhere/a") {
		t.Errorf("second %+v", second)
	}
	s.m.Answer(id, second.ID, true, false)
	want := `4 {"outcome":{"optionId":"deny","outcome":"selected"}}|5 {"outcome":{"optionId":"allow","outcome":"selected"}}`
	if got := texts(s.waitTurns(id, 1)); got != want {
		t.Errorf("agy heard %s", got)
	}
}

// Nothing is ever allowed for longer than once, nor without the member.
func TestAnAntigravityRequestWithNothingToAllowOnce(t *testing.T) {
	s := newAgySetup(t)
	s.start("ask-always-only", "accept-edits")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,turn" || texts(entries) != `4 {"outcome":{"optionId":"deny","outcome":"selected"}}` {
		t.Errorf("kinds %s, agy heard %s", got, texts(entries))
	}
}

func TestAnAntigravityRequestThatEnds(t *testing.T) {
	s := newAgySetup(t)
	s.start("ask-withdrawn", "accept-edits")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,approval,approval-answer,turn" || entries[2].Answer != AnswerWithdrawn {
		t.Errorf("kinds %s %+v", got, entries)
	}

	s = newAgySetup(t)
	s.start("ask-crash", "accept-edits")
	entries = s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusFailed || *last.Error != "agy exited with status 7" {
		t.Errorf("turn %+v", last)
	}
	s.m.Answer(id, entries[1].ID, true, false)
	if got := s.m.Pending(); got[len(got)-1].Entry.Kind != KindTurn {
		t.Errorf("an answer after the end changed something: %+v", got)
	}
}

func TestAntigravityQuestions(t *testing.T) {
	s := newAgySetup(t)
	s.start("question", "accept-edits")
	got := s.waitEntry(KindQuestion, 1)
	if len(got.Questions) != 2 || got.Questions[0].Question != "Which colour?" || got.Questions[0].Multiple || !got.Questions[1].Multiple ||
		len(got.Questions[1].Options) != 2 || got.Questions[1].Options[1].Label != "pepper" {
		t.Fatalf("questions %+v", got.Questions)
	}
	s.m.Reply(id, got.ID, []Reply{{Choices: []int{0, 1}}, {Choices: []int{0}}})
	s.m.Reply(id, got.ID, []Reply{{Text: "dark green"}, {Choices: []int{0, 1}, Text: "thyme"}})
	entries := s.waitTurns(id, 1)
	if want := `6 {"action":"accept","content":{"q1_other":"dark green","q2":["1","2"],"q2_other":"thyme"}}`; texts(entries) != want {
		t.Errorf("agy heard %s", texts(entries))
	}
	if shown := strings.Join(s.waitEntry(KindQuestionAnswer, 1).Answers, "|"); shown != "dark green|salt, pepper, thyme" {
		t.Errorf("answers %s", shown)
	}

	for _, odd := range []string{"question-odd", "question-enum"} {
		s = newAgySetup(t)
		s.start(odd, "accept-edits")
		entries = s.waitTurns(id, 1)
		if got := kinds(entries); got != "prompt,text,turn" || texts(entries) != `6 {"action":"decline"}` {
			t.Errorf("%s: kinds %s, agy heard %s", odd, got, texts(entries))
		}
	}
}

// A request that only names its call shows what the call does, never agy's words alone.
func TestAnAntigravityRequestWithoutItsArguments(t *testing.T) {
	s := newAgySetup(t)
	s.start("ask-bare", "accept-edits")
	if got := s.waitEntry(KindApproval, 1); got.Request != "git push" {
		t.Errorf("request %q", got.Request)
	}
	s.m.Stop(id)
	s.waitTurns(id, 1)
}

func TestAntigravityTurnsThatFail(t *testing.T) {
	for _, c := range []struct{ broken, prompt, mode, want string }{
		{"signed-out", "reply", "plan", antigravitySignedOut},
		{"model", "reply", "plan", "Unknown model ID: nope"},
		{"mode", "reply", "accept-edits", "Unknown mode: default"},
		{"", "cut-short", "plan", "Antigravity stopped: max_tokens"},
		{"", "reply", "accept-all", antigravityNoMode},
		{"", "reply", "ask", antigravityNoMode},
	} {
		t.Run(c.want, func(t *testing.T) {
			s := newAgySetup(t)
			t.Setenv("MIMA_FAKE_AGY_BROKEN", c.broken)
			s.start(c.prompt, c.mode)
			entries := s.waitTurns(id, 1)
			if last := lastOf(entries); kinds(entries) != "prompt,turn" || last.Status != StatusFailed || *last.Error != c.want {
				t.Errorf("entries %+v", entries)
			}
			if c.prompt == "reply" && strings.Contains(methods(s.told()), "session/prompt") {
				t.Error("the prompt went all the same")
			}
		})
	}
}

// agy keeps no session that took no prompt: after such a first turn, the next message opens one.
func TestAnAntigravityThreadGoesOnAfterAFirstTurnThatNeverBegan(t *testing.T) {
	for _, c := range []struct{ broken, prompt string }{{"model", "reply"}, {"", "crash"}} {
		t.Run(c.broken+c.prompt, func(t *testing.T) {
			s := newAgySetup(t)
			t.Setenv("MIMA_FAKE_AGY_BROKEN", c.broken)
			s.start(c.prompt, "plan")
			s.waitTurns(id, 1)
			t.Setenv("MIMA_FAKE_AGY_BROKEN", "gone")
			s.m.Send(id, "reply", "gemini-4-hydrogen-high", "plan")
			if last := lastOf(s.waitTurns(id, 2)); last.Status != StatusDone {
				t.Errorf("turn %+v, told %s", last, methods(s.told()))
			}
		})
	}
}

// A conversation gone from the machine fails the turn: no new one silently takes its place.
func TestAnAntigravitySessionThatIsGone(t *testing.T) {
	s := newAgySetup(t)
	s.start("reply", "plan")
	s.waitTurns(id, 1)
	t.Setenv("MIMA_FAKE_AGY_BROKEN", "gone")
	s.m.Send(id, "reply", "gemini-4-hydrogen-high", "plan")
	entries := s.waitTurns(id, 2)
	if last := lastOf(entries); last.Status != StatusFailed || *last.Error != "Failed to read session "+agySessionID {
		t.Errorf("turn %+v", last)
	}
	if strings.Count(methods(s.told()), "session/new") != 1 {
		t.Errorf("told %s", methods(s.told()))
	}
}

func TestNoAntigravityOnTheMachine(t *testing.T) {
	s := newAgySetup(t)
	s.m.opts.Antigravity = func() (string, error) { return "", errors.New("no") }
	s.start("reply", "plan")
	if last := lastOf(s.waitTurns(id, 1)); *last.Error != antigravityMissing {
		t.Errorf("turn %+v", last)
	}
}

func TestStopAnAntigravityTurn(t *testing.T) {
	for _, prompt := range []string{"sleep", "stubborn", "ask"} {
		t.Run(prompt, func(t *testing.T) {
			s := newAgySetup(t)
			s.start(prompt, "accept-edits")
			waitFor(t, func() bool { return strings.Contains(methods(s.told()), "session/prompt") })
			if prompt == "ask" {
				s.waitEntry(KindApproval, 1)
			}
			started := time.Now()
			s.m.Stop(id)
			if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusStopped || last.Error != nil {
				t.Errorf("turn %+v", last)
			}
			if time.Since(started) > 10*time.Second {
				t.Error("stop took too long")
			}
		})
	}
}

// A mode changed during a turn is the waiting messages', never the running turn's: agy is told nothing.
func TestTheAntigravityModeChangesFromTheNextMessage(t *testing.T) {
	s := newAgySetup(t)
	s.start("slow", "accept-edits")
	s.m.Send(id, "reply", "gemini-4-hydrogen-high", "accept-edits")
	waitFor(t, func() bool { return strings.Contains(methods(s.told()), "session/prompt") })
	s.m.Mode(id, "plan")
	entries := s.waitTurns(id, 2)
	if entries[0].Mode != "accept-edits" || entries[2].Mode != "plan" {
		t.Errorf("modes %s then %s", entries[0].Mode, entries[2].Mode)
	}
	if n := strings.Count(methods(s.told()), "session/set_mode,"); n != 2 {
		t.Errorf("%d modes set", n)
	}
}

func TestAnAntigravityTurnWithImages(t *testing.T) {
	s := newAgySetup(t)
	s.m.opts.Image = func(_ context.Context, _, image string) ([]byte, error) { return []byte("bytes"), nil }
	s.m.StartAgent(AgentAntigravity, id, "~/code/api", false, "reply", "gemini-4-hydrogen-high", "plan", png)
	s.waitTurns(id, 1)
	told := s.told()
	if got := string(told[len(told)-1].Params); !strings.Contains(got, `{"type":"image","mimeType":"image/png","data":"Ynl0ZXM="},{"type":"text","text":"reply"}`) {
		t.Errorf("prompt %s", got)
	}
}

func TestAntigravityRequestText(t *testing.T) {
	for args, want := range map[string]string{
		gitPush: "git push",
		`{"CommandLine":"rm -rf x","Cwd":"/elsewhere"}`: "{\n  \"CommandLine\": \"rm -rf x\",\n  \"Cwd\": \"/elsewhere\"\n}",
		`{}`: "a title",
	} {
		if got := agyRequest(json.RawMessage(args), "a title", &mask.Masker{}); got != want {
			t.Errorf("%s: %q", args, got)
		}
	}
}

// The gate's folder is mima's own, its words are the turn's, and it is proven to run before the member's message goes.
func TestAnAntigravityTurnChecksItsGateFirst(t *testing.T) {
	s := newAgySetup(t)
	s.start("reply", "accept-edits")
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusDone {
		t.Fatalf("turn %+v", last)
	}
	args, _ := os.ReadFile(s.record + ".env")
	_, gate, _ := strings.Cut(string(args), "--add-dir ")
	if filepath.Dir(gate) != filepath.Join(s.home, ".mimamori", "agents", "antigravity") || !strings.HasPrefix(filepath.Base(gate), "mimamori-gate-") {
		t.Errorf("the gate is in %q", gate)
	}
	var env agyGate
	raw, _ := os.ReadFile(s.record + ".gate")
	if err := json.Unmarshal(raw, &env); err != nil || env.Dir != s.folder || env.Word == "" || env.Answer == "" {
		t.Fatalf("env %s: %v", raw, err)
	}
	told := s.told()
	if check := string(told[4].Params); !strings.Contains(check, agyCheck+env.Word) || strings.Contains(check, env.Answer) {
		t.Errorf("check %s", check)
	}
	if entries, _ := os.ReadDir(s.folder); len(entries) != 0 {
		t.Errorf("written in the project: %v", entries)
	}
}

func TestAnAntigravityTurnWhoseGateDoesNotRunDoesNotRun(t *testing.T) {
	for _, broken := range []string{"gate-off", "gate-tool"} {
		t.Run(broken, func(t *testing.T) {
			s := newAgySetup(t)
			t.Setenv("MIMA_FAKE_AGY_BROKEN", broken)
			s.start("reply", "accept-edits")
			entries := s.waitTurns(id, 1)
			if last := lastOf(entries); kinds(entries) != "prompt,turn" || last.Status != StatusFailed || *last.Error != antigravityUnchecked {
				t.Errorf("entries %+v", entries)
			}
			if got := methods(s.told()); strings.Contains(got, "session/prompt") {
				t.Errorf("the message went all the same: %s", got)
			}
		})
	}
}

func TestAnAntigravityTurnWhoseGateCantBeWrittenDoesNotRun(t *testing.T) {
	s := newAgySetup(t)
	if err := os.MkdirAll(filepath.Join(s.home, ".mimamori", "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.home, ".mimamori", "agents", "antigravity"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.start("reply", "accept-edits")
	entries := s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusFailed || *last.Error != antigravityUnchecked || len(s.told()) != 0 {
		t.Errorf("entries %+v, told %s", entries, methods(s.told()))
	}
}

func TestAnAntigravityProtectedWriteWaitsForTheMember(t *testing.T) {
	s := newAgySetup(t)
	s.start("write-own", "accept-edits")
	got := s.waitEntry(KindApproval, 1)
	if got.Name != "write_file" || !strings.Contains(got.Request, ".claude") {
		t.Errorf("approval %+v", got)
	}
	s.m.Answer(id, got.ID, true, false)
	entries := s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
}

// A hook that fails lets agy go on: a protected write that did not ask stops the turn.
func TestAnAntigravityProtectedWriteThatDidNotAskStopsTheTurn(t *testing.T) {
	s := newAgySetup(t)
	s.start("write-silent", "accept-edits")
	entries := s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusFailed || *last.Error != antigravityStray {
		t.Errorf("entries %+v", entries)
	}
	if got := kinds(entries); got != "prompt,tool,tool-result,turn" {
		t.Errorf("kinds %s", got)
	}
}
