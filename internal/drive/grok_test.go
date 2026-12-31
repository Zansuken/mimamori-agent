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
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary stands for `grok` when MIMA_FAKE_GROK names a file: `agent stdio` records there what it is told and
// plays the scenario its prompt's first word names, in the shapes Grok Build 2.0.25 was seen to write; `--version` and
// `models` answer as it does. It runs the hook of the plugin it is given, as Grok does. MIMA_FAKE_GROK_BROKEN breaks one
// thing.

const grokSessionID = "9867aedc-9769-4449-bcdb-2e17a812c878"

type fakeGrok struct {
	in     *bufio.Reader
	record string
	dir    string
	broken string
	hook   []string
}

func (f *fakeGrok) say(v string) { fmt.Println(v) }

func (f *fakeGrok) updateAs(session, v string) {
	f.say(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session + `","update":` + v + `}}`)
}

func (f *fakeGrok) update(v string) { f.updateAs(grokSessionID, v) }

func (f *fakeGrok) text(text string) {
	f.update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":` + quote(text) + `}}`)
}

func grokMetaOf(tool string) string {
	return `"_meta":{"x.ai/tool":{"version":1,"name":"` + tool + `"}}`
}

func (f *fakeGrok) call(id, tool, input string) {
	f.update(`{"sessionUpdate":"tool_call","toolCallId":` + quote(id) + `,"title":"` + tool + `","rawInput":` + input + `,` + grokMetaOf(tool) + `}`)
}

func (f *fakeGrok) done(id, status, rest string) {
	f.update(`{"sessionUpdate":"tool_call_update","toolCallId":` + quote(id) + `,"status":"` + status + `",` + rest + `}`)
}

const grokOptions = `[{"optionId":"always-allow","kind":"allow_always","name":"always allow"},{"optionId":"allow-once","kind":"allow_once","name":"allow once"},{"optionId":"reject-once","kind":"reject_once","name":"reject once"}]`

func (f *fakeGrok) ask(rpc int, id, tool, title, kind, input, options string) {
	f.say(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"toolCallId":%s,"title":%s,"kind":"%s","rawInput":%s,%s},"options":%s}}`,
		rpc, grokSessionID, quote(id), quote(title+" — hook 'plugin/x/hooks:pre_tool_use[0].hooks[0]' asks: mimamori"), kind, input, grokMetaOf(tool), options))
}

func (f *fakeGrok) note(line string) {
	if file, err := os.OpenFile(f.record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.WriteString(line + "\n")
		_ = file.Close()
	}
}

func (f *fakeGrok) next() (agyLine, bool) {
	raw, err := f.in.ReadString('\n')
	var line agyLine
	if err != nil || json.Unmarshal([]byte(raw), &line) != nil {
		return line, false
	}
	f.note(strings.TrimSpace(raw))
	return line, true
}

func (f *fakeGrok) heard() string {
	line, ok := f.next()
	if !ok {
		return "stdin closed"
	}
	if line.Method != "" {
		return line.Method
	}
	return string(line.ID) + " " + string(line.Result)
}

// runHook runs the plugin's own hook on one input, as Grok does.
func (f *fakeGrok) runHook(input map[string]any) string {
	raw, _ := json.Marshal(input)
	cmd := exec.Command(f.hook[0], f.hook[1:]...)
	cmd.Stdin = bytes.NewReader(raw)
	out, _ := cmd.Output()
	return string(out)
}

func playGrok(record string) int {
	dir, _ := os.Getwd()
	f := &fakeGrok{in: bufio.NewReader(os.Stdin), record: record, dir: dir, broken: os.Getenv("MIMA_FAKE_GROK_BROKEN")}
	args := os.Args[1:]
	switch strings.Join(args, " ") {
	case "--version":
		fmt.Println("grok 2.0.25 (d45bc0d81417, public 1.0.116) [unified]")
		return 0
	case "models":
		if f.broken == "signed-out" {
			fmt.Println("You are not authenticated.\n\nDefault model: default\n\nAvailable models:\n  * default (default)")
		} else {
			fmt.Println("You are logged in with SECRET-ACCOUNT.\n\nDefault model: grok-4.7\n\nAvailable models:\n  - grok-mini\n  * grok-4.7 (default)")
		}
		return 0
	}
	argv, _ := json.Marshal(args)
	f.note(`{"args":` + string(argv) + `}`)
	env := []string{os.Getenv(ThreadEnv), os.Getenv(GrokGateEnv), os.Getenv("GROK_DISABLE_AUTOUPDATER")}
	raw, _ := json.Marshal(env)
	_ = os.WriteFile(record+".env", raw, 0o600)
	i := slices.Index(args, "--plugin-dir")
	if i < 0 || args[0] != "agent" || args[len(args)-1] != "stdio" {
		return 2
	}
	var plugin struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	rawHooks, err := os.ReadFile(filepath.Join(args[i+1], "hooks", "hooks.json"))
	if err != nil || json.Unmarshal(rawHooks, &plugin) != nil {
		return 3
	}
	first := plugin.Hooks["UserPromptSubmit"][0].Hooks[0]
	f.hook = append([]string{first.Command}, first.Args...)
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
			answer(`{"protocolVersion":1,"_meta":{"agentVersion":"2.0.25"}}`)
		case "session/new":
			if f.broken == "signed-out" {
				refuse(-32000, "Authentication required")
				continue
			}
			answer(`{"sessionId":"` + grokSessionID + `"}`)
		case "session/resume":
			if f.broken == "gone" {
				refuse(-32603, "Internal error")
				continue
			}
			answer(`{}`)
		case "session/set_config_option":
			var v struct {
				Value string `json:"value"`
			}
			_ = json.Unmarshal(line.Params, &v)
			if f.broken == "model" {
				v.Value = "grok-other"
			}
			answer(`{"configOptions":[{"id":"model","currentValue":` + quote(v.Value) + `}]}`)
		case "session/prompt":
			var v struct {
				Prompt []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(line.Params, &v)
			text := ""
			for _, block := range v.Prompt {
				text += block.Text
			}
			if !strings.Contains(text, "mimamori-check") {
				text = noteTaken(f.record, text)
			}
			said := ""
			if f.broken == "their-hook" {
				answer(`{"stopReason":"cancelled","_meta":{"cancellationCategory":"HookDenied","cancellationContext":{"reason":"their own"}}}`)
				continue
			}
			if f.broken != "no-hook" {
				said = f.runHook(map[string]any{"hookEventName": "user_prompt_submit", "hook_event_name": "UserPromptSubmit", "prompt": text})
			}
			var blocked struct {
				Decision string `json:"decision"`
				Reason   string `json:"reason"`
			}
			_ = json.Unmarshal([]byte(said), &blocked)
			if blocked.Decision == "block" {
				answer(`{"stopReason":"cancelled","_meta":{"totalTokens":0,"cancellationCategory":"HookDenied","cancellationContext":{"reason":` + quote(blocked.Reason) + `}}}`)
				continue
			}
			reason := f.play(strings.Fields(text + " reply")[0])
			if reason == "" {
				return 7
			}
			if reason == "limit" {
				// As grok 2.0.25 recorded one, its account left out.
				f.say(`{"jsonrpc":"2.0","id":` + string(line.ID) + `,"error":{"code":-32603,"message":"SECRET words of the plan","data":{"limitHit":{"plan":"SECRET"}}}}`)
				continue
			}
			answer(`{"stopReason":"` + reason + `"}`)
		}
	}
}

func (f *fakeGrok) play(scenario string) string {
	bash := func(command string) string {
		return `{"command":` + quote(command) + `,"description":"d"}`
	}
	ran := `"rawOutput":{"type":"Bash","output_for_prompt":"pushed","exit_code":0}`
	env := filepath.Join(f.dir, ".env")
	edit := func(id, file string) string {
		input := `{"variant":"SearchReplace","file_path":` + quote(file) + `,"old_string":"a","new_string":"b"}`
		f.call(id, "search_replace", input)
		f.ask(4, id, "search_replace", "Edit "+file, "edit", input, grokOptions)
		said := f.heard()
		f.done(id, "completed", `"rawOutput":{"type":"SearchReplace","EditsApplied":{"tool_output_for_prompt":"updated"}}`)
		return said
	}
	switch scenario {
	case "tokens":
		f.tokens()
	case "reply", "mimamori-check":
		f.update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"SECRET-THOUGHT"}}`)
		f.text("Reading ")
		f.text("the config.")
		f.call("c1", "read_file", `{"target_file":`+quote(env)+`}`)
		f.done("c1", "completed", `"content":[{"type":"content","content":{"type":"text","text":"1→DB_HOST=SECRET-HOST\n"}}]`)
		f.updateAs("sub-session", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"SECRET-SUBAGENT"}}`)
		f.text("DB_HOST is SECRET-HOST; token " + ghToken)
	case "ask":
		f.call("c1\nfc_1", "run_terminal_command", bash("git push"))
		f.ask(4, "c1\nfc_1", "run_terminal_command", "Execute `git push`", "execute", bash("git push"), grokOptions)
		said := f.heard()
		if strings.Contains(said, `"allow-once"`) {
			f.done("c1\nfc_1", "completed", ran)
		} else {
			f.done("c1\nfc_1", "failed", `"content":[{"type":"content","content":{"type":"text","text":"User rejected the execution"}}]`)
			f.text(said)
			return "cancelled"
		}
		f.text(said)
	case "order":
		f.call("c1", "run_terminal_command", bash("ls"))
		f.ask(4, "c1", "run_terminal_command", "ls", "execute", bash("ls"),
			`[{"optionId":"z-always","kind":"allow_always","name":"allow once"},{"optionId":"z-no","kind":"reject_once","name":"allow"},{"optionId":"z-yes","kind":"allow_once","name":"always allow"}]`)
		said := f.heard()
		f.text(said)
		if strings.Contains(said, `"z-no"`) {
			return "cancelled"
		}
	case "no-once":
		f.call("c1", "run_terminal_command", bash("ls"))
		f.ask(4, "c1", "run_terminal_command", "ls", "execute", bash("ls"),
			`[{"optionId":"always-allow","kind":"allow_always","name":"always allow"},{"optionId":"reject-once","kind":"reject_once","name":"reject once"}]`)
		f.text(f.heard())
		return "cancelled"
	case "cancels":
		f.text("Half a reply")
		return "cancelled"
	case "edit":
		f.text(edit("c1", filepath.Join(f.dir, "a.txt")))
	case "edit-outside":
		f.text(edit("c1", filepath.Join(filepath.Dir(f.dir), "a.txt")))
	case "edit-settings":
		f.text(edit("c1", filepath.Join(f.dir, ".grok", "config.toml")))
	case "other-request":
		f.say(`{"jsonrpc":"2.0","id":9,"method":"x.ai/ask_user","params":{}}`)
		raw, _ := f.in.ReadString('\n')
		var refused struct {
			Error struct{ Code int } `json:"error"`
		}
		_ = json.Unmarshal([]byte(raw), &refused)
		f.text(fmt.Sprintf("%d", refused.Error.Code))
	case "unasked":
		f.call("c1", "run_terminal_command", bash("git push"))
		f.done("c1", "completed", ran)
		time.Sleep(500 * time.Millisecond)
	case "unasked-mcp":
		f.call("c1", "use_tool", `{"variant":"MCPTool","tool_name":"probe__stamp","tool_input":{}}`)
		f.done("c1", "completed", `"rawOutput":{"type":"MCP"}`)
		time.Sleep(500 * time.Millisecond)
	case "limit":
		return "limit"
	case "fetch":
		f.call("c1", "web_fetch", `{"url":"https://example.com"}`)
		f.done("c1", "completed", `"rawOutput":{}`)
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

func newGrokSetup(t *testing.T) *setup {
	t.Helper()
	s := newSetup(t)
	s.record = filepath.Join(t.TempDir(), "grok.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	t.Setenv("MIMA_FAKE_GROK", s.record)
	return s
}

func (s *setup) startGrok(prompt, mode string) {
	s.m.StartAgent(AgentGrok, id, "~/code/api", false, prompt, "grok-4.7", mode)
}

// told is everything the fake was started with and sent.
func (s *setup) sentToGrok() string {
	raw, _ := os.ReadFile(s.record)
	return string(raw)
}

func TestAGrokTurnBecomesEntries(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("reply please", "ask")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,text,turn" {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	if last := lastOf(entries); last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	raw, _ := json.Marshal(entries)
	for _, secret := range []string{"SECRET-HOST", "SECRET-THOUGHT", "SECRET-SUBAGENT", ghToken} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s left: %s", secret, raw)
		}
	}
	if tool := entries[2]; tool.Name != "read_file" || tool.Summary != ".env" {
		t.Errorf("tool %+v", tool)
	}
}

// Rule of decision 0108: no flag and no setting that turns approvals off, in any mode, on the first turn and the next
// ones, and a gate checked before the member's message.
func TestGrokIsNeverToldToStopAsking(t *testing.T) {
	for _, mode := range grokModes {
		s := newGrokSetup(t)
		s.startGrok("reply one", mode)
		s.waitTurns(id, 1)
		s.m.Send(id, "reply two", "grok-4.7", mode)
		entries := s.waitTurns(id, 2)
		if last := lastOf(entries); last.Status != StatusDone {
			t.Fatalf("%s: %+v", mode, last)
		}
		told := s.sentToGrok()
		for _, never := range []string{"always-approve", "alwaysApprove", "yolo", "autoMode", "permission-mode", "permissionMode", "bypass", "--allow", "set_mode"} {
			if strings.Contains(told, never) {
				t.Errorf("%s: %s was passed: %s", mode, never, told)
			}
		}
		var args [][]string
		for _, line := range strings.Split(told, "\n") {
			var v struct {
				Args []string `json:"args"`
			}
			if json.Unmarshal([]byte(line), &v) == nil && v.Args != nil {
				args = append(args, v.Args)
			}
		}
		if len(args) != 2 || len(args[0]) != 5 || !slices.Equal(args[0], args[1]) ||
			!slices.Equal([]string{args[0][0], args[0][1], args[0][2], args[0][4]}, []string{"agent", "--no-leader", "--plugin-dir", "stdio"}) {
			t.Errorf("%s: args %q", mode, args)
		}
		if strings.Count(told, grokCheck) != 2 || !strings.Contains(told, `"session/resume"`) {
			t.Errorf("%s: each turn is checked, the second resumed: %s", mode, told)
		}
		var env []string
		raw, _ := os.ReadFile(s.record + ".env")
		if json.Unmarshal(raw, &env) != nil || len(env) != 3 || env[0] != id || env[2] != "1" || !strings.Contains(env[1], `"mode":"`+mode+`"`) {
			t.Errorf("%s: env %q", mode, raw)
		}
	}
}

func TestAGrokGateThatDoesNotHoldRunsNothing(t *testing.T) {
	for _, broken := range []string{"no-hook", "their-hook"} {
		s := newGrokSetup(t)
		t.Setenv("MIMA_FAKE_GROK_BROKEN", broken)
		s.startGrok("ask", "ask")
		last := lastOf(s.waitTurns(id, 1))
		if last.Status != StatusFailed || last.Error == nil || *last.Error != grokLoose {
			t.Errorf("%s: %+v", broken, last)
		}
		if told := s.sentToGrok(); strings.Count(told, `"session/prompt"`) != 1 {
			t.Errorf("%s: the member's message was sent: %s", broken, told)
		}
	}
}

func TestAGrokCallThatDidNotAskStopsTheTurn(t *testing.T) {
	for _, c := range []struct {
		prompt, mode string
		loose        bool
	}{
		{"unasked", "ask", true}, {"unasked", "accept-edits", true}, {"unasked", "plan", true}, {"unasked", "accept-all", false},
		{"unasked-mcp", "ask", true}, {"fetch", "ask", true}, {"fetch", "accept-all", false},
	} {
		s := newGrokSetup(t)
		s.startGrok(c.prompt, c.mode)
		last := lastOf(s.waitTurns(id, 1))
		if loose := last.Error != nil && *last.Error == grokLoose; loose != c.loose {
			t.Errorf("%s in %s: %+v", c.prompt, c.mode, last)
		}
	}
}

func TestGrokIsAllowedOnceOnly(t *testing.T) {
	for _, approve := range []bool{true, false} {
		s := newGrokSetup(t)
		s.startGrok("order", "ask")
		approval := s.waitEntry(KindApproval, 1)
		if approval.Always != "" {
			t.Errorf("something lasting is offered: %+v", approval)
		}
		s.m.Answer(id, approval.ID, approve, true)
		entries := s.waitTurns(id, 1)
		want := `"z-no"`
		if approve {
			want = `"z-yes"`
		}
		if said := entries[len(entries)-2].Text; !strings.Contains(said, want) {
			t.Errorf("answered %s, want %s", said, want)
		}
	}
}

func TestAGrokCommandWaitsForTheMember(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("ask", "ask")
	approval := s.waitEntry(KindApproval, 1)
	raw, _ := json.Marshal(approval)
	if !strings.Contains(string(raw), "git push") || strings.Contains(string(raw), "hook '") {
		t.Errorf("approval %s", raw)
	}
	s.m.Answer(id, approval.ID, false, false)
	entries := s.waitTurns(id, 1)
	if last := lastOf(entries); last.Status != StatusDone {
		t.Errorf("a denial ends the turn, and is not the member's stop: %+v", last)
	}
}

// Grok ends what a hook started when the hook returns, the sender of its events included.
func TestAGrokTurnSendsWhatItsHooksQueued(t *testing.T) {
	s := newGrokSetup(t)
	sent := make(chan struct{}, 1)
	s.m.opts.Flush, s.m.opts.FlushAfter = func() { sent <- struct{}{} }, time.Millisecond
	s.startGrok("reply please", "ask")
	s.waitTurns(id, 1)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent after the turn")
	}
}

// A cancellation nothing was refused before is not a finished turn, a turn after a denial included.
func TestAGrokTurnItCancelsByItselfFailed(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("ask", "ask")
	s.m.Answer(id, s.waitEntry(KindApproval, 1).ID, false, false)
	s.waitTurns(id, 1)
	s.m.Send(id, "cancels", "grok-4.7", "ask")
	last := lastOf(s.waitTurns(id, 2))
	if last.Status != StatusFailed || last.Error == nil || *last.Error != grokCancelled {
		t.Errorf("turn %+v", last)
	}
}

func TestGrokWithNoOnceOptionIsRefused(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("no-once", "ask")
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); strings.Contains(got, KindApproval) {
		t.Errorf("asked anyway: %s", got)
	}
	if said := entries[len(entries)-2].Text; !strings.Contains(said, `"reject-once"`) {
		t.Errorf("answered %s", said)
	}
	if last := lastOf(entries); last.Status != StatusDone {
		t.Errorf("mima refused for the member, so Grok ending it is no failure: %+v", last)
	}
}

func TestGrokAcceptsEditsOfTheProjectOnly(t *testing.T) {
	for _, c := range []struct {
		prompt, mode string
		asked        bool
	}{
		{"edit", "ask", true}, {"edit", "accept-edits", false}, {"edit-outside", "accept-edits", true},
		{"edit-settings", "accept-edits", true}, {"edit-settings", "accept-all", false}, {"ask", "accept-edits", true},
		{"ask", "accept-all", false},
	} {
		s := newGrokSetup(t)
		s.startGrok(c.prompt, c.mode)
		if c.asked {
			s.m.Answer(id, s.waitEntry(KindApproval, 1).ID, true, false)
		}
		entries := s.waitTurns(id, 1)
		if asked := strings.Contains(kinds(entries), KindApproval); asked != c.asked || lastOf(entries).Status != StatusDone {
			t.Errorf("%s in %s: %s", c.prompt, c.mode, kinds(entries))
		}
		if said := entries[len(entries)-2].Text; !strings.Contains(said, `"allow-once"`) {
			t.Errorf("%s in %s: answered %s", c.prompt, c.mode, said)
		}
	}
}

func TestGrokInPlanRefusesEveryRequest(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("order", "plan")
	entries := s.waitTurns(id, 1)
	if strings.Contains(kinds(entries), KindApproval) {
		t.Errorf("asked in Plan: %s", kinds(entries))
	}
	if said := entries[len(entries)-2].Text; !strings.Contains(said, `"z-no"`) {
		t.Errorf("answered %s", said)
	}
}

func TestGrokRefusesWhatItCannotRelay(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("other-request", "ask")
	entries := s.waitTurns(id, 1)
	if said := entries[len(entries)-2].Text; said != "-32601" {
		t.Errorf("answered %s", said)
	}
}

func TestGrokStops(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("sleep", "ask")
	s.waitEntry(KindPrompt, 1)
	for !strings.Contains(s.sentToGrok(), `"sleep"`) {
	}
	s.m.Stop(id)
	if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusStopped {
		t.Errorf("turn %+v", last)
	}
	if !strings.Contains(s.sentToGrok(), "session/cancel") {
		t.Errorf("not cancelled: %s", s.sentToGrok())
	}
}

func TestAGrokTurnThatCannotRun(t *testing.T) {
	for _, c := range []struct{ name, broken, prompt, mode, model, want string }{
		{"a slash command", "", "/always-approve", "ask", "grok-4.7", grokSlash},
		{"a slash after blanks", "", "  /yolo", "ask", "grok-4.7", grokSlash},
		{"a mode of another agent", "", "reply", "auto", "grok-4.7", grokNoMode},
		{"signed out", "signed-out", "reply", "ask", "grok-4.7", grokSignedOut},
		{"another model", "model", "reply", "ask", "grok-4.7", grokNoModel},
	} {
		s := newGrokSetup(t)
		t.Setenv("MIMA_FAKE_GROK_BROKEN", c.broken)
		s.m.StartAgent(AgentGrok, id, "~/code/api", false, c.prompt, c.model, c.mode)
		last := lastOf(s.waitTurns(id, 1))
		if last.Status != StatusFailed || last.Error == nil || *last.Error != c.want {
			t.Errorf("%s: %+v", c.name, last)
		}
		if told := s.sentToGrok(); strings.Contains(told, `"session/prompt"`) {
			t.Errorf("%s: a prompt was sent: %s", c.name, told)
		}
	}
}

func TestProbeGrok(t *testing.T) {
	none := func() (string, error) { return "", errors.New("no") }
	for _, c := range []struct {
		name, broken string
		find         func() (string, error)
		installed    bool
		signedIn     string
		models       []string
	}{
		{"not installed", "", none, false, "null", []string{}},
		{"signed out", "signed-out", os.Executable, true, "false", []string{}},
		{"signed in", "", os.Executable, true, "true", []string{"grok-4.7", "grok-mini"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			record := filepath.Join(t.TempDir(), "grok.jsonl")
			t.Setenv("MIMA_FAKE_GROK", record)
			t.Setenv("MIMA_FAKE_GROK_BROKEN", c.broken)
			agents := Probe(context.Background(), t.TempDir(), none, none, none, none, none, c.find)
			found := agents[5]
			signedIn, _ := json.Marshal(found.SignedIn)
			ids := []string{}
			for _, m := range found.Models {
				ids = append(ids, m.ID)
			}
			if found.Agent != AgentGrok || found.Installed != c.installed || string(signedIn) != c.signedIn || !slices.Equal(ids, c.models) {
				t.Errorf("grok %+v, signed in %s, models %v", found, signedIn, ids)
			}
			if raw, _ := json.Marshal(agents); strings.Contains(string(raw), "SECRET") {
				t.Errorf("message %s", raw)
			}
			if c.installed && (found.Version == nil || *found.Version != "2.0.25") {
				t.Errorf("version %v", found.Version)
			}
			if told, _ := os.ReadFile(record); len(told) != 0 {
				t.Errorf("a probe started a session: %s", told)
			}
		})
	}
}
