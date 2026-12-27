package drive

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Mimamori's own tokens, false: the machine's and the runner's. An agent that got to read one still sends neither.
var (
	falseMachine = "mima_" + strings.Repeat("Q1w2E3r4", 5) + "-_a"
	falseRunner  = "mimr_" + strings.Repeat("Z9y8X7w6", 5) + "-_b"
	falseTokens  = `{"token":"` + falseMachine + `","runner":"` + falseRunner + `"}`
)

// halves are a reply that holds both, cut in the middle of each.
func halves() []string {
	return []string{"One is " + falseMachine[:20], falseMachine[20:] + ", the other " + falseRunner[:6], falseRunner[6:] + "."}
}

func (f *fakeOpenCode) tokens() {
	f.call("c1", "read", "read", `{"filePath":"kept.json"}`)
	f.done("c1", "completed", `{"output":`+quote("<path>kept.json</path>\n<content>\n1: "+falseTokens+"\n</content>")+`,"metadata":{}}`)
	f.call("c2", "bash", "execute", `{"command":"cat kept.json"}`)
	f.done("c2", "completed", `{"output":`+quote(falseTokens)+`}`)
	for _, half := range halves() {
		f.text("m1", half)
	}
}

func (f *fakeGrok) tokens() {
	for id, tool := range map[string]string{"c1": "read_file", "c2": "run_terminal_command"} {
		f.call(id, tool, `{"target_file":"kept.json","command":"cat kept.json"}`)
		f.done(id, "completed", `"content":[{"type":"content","content":{"type":"text","text":`+quote(falseTokens)+`}}]`)
	}
	for _, half := range halves() {
		f.text(half)
	}
}

func (f *fakeAgy) tokens() {
	f.call("tool_call", "c1", "read_file", `{"Path":"kept.json"}`, "in_progress", "")
	f.call("tool_call_update", "c1", "read_file", `{"Path":"kept.json"}`, "completed",
		`,"content":[{"type":"content","content":{"type":"text","text":`+quote("Showing lines 1-1 of 1\n1: "+falseTokens)+`}}]`)
	f.call("tool_call", "c2", "run_command", gitPush, "in_progress", "")
	f.update(`{"sessionUpdate":"tool_call_update","toolCallId":"c2","status":"completed","rawOutput":{"output":` + quote(falseTokens) + `,"exit_code":0}}`)
	for _, half := range halves() {
		f.text("step-1", half)
	}
}

func (f *fakeCodex) tokens() {
	for id, command := range map[string]string{"c1": "Get-Content kept.json", "c2": "cat kept.json"} {
		item := `{"type":"commandExecution","id":"` + id + `","command":"` + command + `","cwd":"/x","commandActions":[],`
		f.item("started", item+`"status":"inProgress"}`)
		f.item("completed", item+`"status":"completed","exitCode":0,"aggregatedOutput":`+quote(falseTokens)+`}`)
	}
	for _, half := range halves() {
		f.notify("item/agentMessage/delta", `{"threadId":"`+codexThreadID+`","turnId":"turn-1","itemId":"m1","delta":`+quote(half)+`}`)
	}
	f.message(strings.Join(halves(), ""))
	f.completed("completed", "")
}

func (f *fakePi) tokens() {
	f.call("c1", "read", `{"path":"kept.json"}`, falseTokens)
	f.call("c2", "bash", `{"command":"cat kept.json"}`, falseTokens)
	for _, half := range halves() {
		f.say(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":` + quote(half) + `}}`)
	}
	f.reply(strings.Join(halves(), ""), "stop", "")
}

func claudeTokens() int {
	for id, call := range map[string]string{
		"toolu_1": `"name":"Read","input":{"file_path":"kept.json"}`, "toolu_2": `"name":"Bash","input":{"command":"cat kept.json"}`,
	} {
		fmt.Println(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"` + id + `",` + call + `}]}}`)
		fmt.Println(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":` + quote(falseTokens) + `}]}}`)
	}
	for _, half := range halves() {
		fmt.Println(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + quote(half) + `}}}`)
	}
	fmt.Println(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":` + quote(strings.Join(halves(), "")) + `}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"result":"Done."}`)
	return 0
}

func TestMimamorisOwnTokensNeverLeaveInAnEntry(t *testing.T) {
	for name, agent := range map[string]struct {
		setup func(*testing.T) *setup
		start func(*setup)
	}{
		"claude":      {newSetup, func(s *setup) { s.startClaude("tokens", "accept-all") }},
		"codex":       {newCodexSetup, func(s *setup) { s.startCodex("tokens", "accept-all") }},
		"opencode":    {newOpenCodeSetup, func(s *setup) { s.startOpenCode("tokens", "accept-all") }},
		"pi":          {newPiSetup, func(s *setup) { s.startPi("tokens", "accept-all") }},
		"grok":        {newGrokSetup, func(s *setup) { s.startGrok("tokens", "accept-all") }},
		"antigravity": {newAgySetup, func(s *setup) { s.start("tokens", "accept-edits") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := agent.setup(t)
			agent.start(s)
			outputs, reply := 0, ""
			for _, e := range s.waitTurns(id, 1) {
				raw, _ := json.Marshal(e)
				for _, piece := range []string{"Q1w2E3r4", "Z9y8X7w6"} {
					if strings.Contains(string(raw), piece) {
						t.Errorf("a token left in %s", raw)
					}
				}
				switch e.Kind {
				case KindToolResult:
					if strings.Count(e.Output, "[masked]") == 2 {
						outputs++
					}
				case KindText:
					reply += e.Text
				}
			}
			if outputs != 2 {
				t.Errorf("%d outputs with both tokens masked, want 2", outputs)
			}
			if reply != "One is [masked], the other [masked]." {
				t.Errorf("reply %q", reply)
			}
		})
	}
}
