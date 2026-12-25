package drive

import (
	"encoding/json"
	"strings"
	"testing"
)

// The fake agents' side of a message sent into the running turn (MIM-151, decision 0114). The prompt's first word says
// what the agent does with it: "steered" takes it, "refusing" refuses it, "mute" ends without saying.

const steerDone = "tool prompt:during(not that) tool-result text turn:done"

// blocksSaid reads a message as an agent got it: its words and the kinds of its blocks.
func blocksSaid(blocks []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) (text, kinds string) {
	var all []string
	for _, block := range blocks {
		text += block.Text
		all = append(all, block.Type)
	}
	return text, strings.Join(all, " ")
}

func (f *fakeCodex) steered(scenario string) bool {
	command := `{"type":"commandExecution","id":"c1","command":"sleep 6","cwd":"/x","status":"inProgress","commandActions":[]}`
	f.item("started", command)
	line, ok := f.next()
	if !ok {
		return false
	}
	var v struct {
		Turn  string `json:"expectedTurnId"`
		ID    string `json:"clientUserMessageId"`
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	_ = json.Unmarshal(line.Params, &v)
	done := func() {
		f.item("completed", `{"type":"commandExecution","id":"c1","command":"sleep 6","cwd":"/x","status":"completed","aggregatedOutput":"","exitCode":0,"commandActions":[]}`)
	}
	switch {
	case scenario == "mute":
		return false
	case scenario == "refusing" || line.Method != "turn/steer" || v.Turn != "turn-1":
		f.say(`{"id":` + string(line.ID) + `,"error":{"code":-32600,"message":"no active turn to steer"}}`)
		done()
	default:
		text, kinds := blocksSaid(v.Input)
		f.say(`{"id":` + string(line.ID) + `,"result":{"turnId":"turn-1"}}`)
		f.item("started", `{"type":"userMessage","id":"u1","clientId":`+quote(v.ID)+`,"content":[]}`)
		done()
		f.message("Got " + text + " with " + kinds)
	}
	f.completed("completed", "")
	return true
}

// steered is agy's: the prompt `first` is running when the second arrives.
func (f *fakeAgy) steered(scenario string, first json.RawMessage) bool {
	read := `{"Path":"a.txt"}`
	f.call("tool_call", "c1", "read_file", read, "in_progress", "")
	line, ok := f.next()
	if !ok || line.Method != "session/prompt" {
		return false
	}
	var v struct {
		Prompt []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(line.Params, &v)
	answer := func(id json.RawMessage, rest string) { f.say(`{"jsonrpc":"2.0","id":` + string(id) + `,` + rest + `}`) }
	done := func() { f.call("tool_call_update", "c1", "read_file", read, "completed", "") }
	switch scenario {
	case "mute":
		return false
	case "refusing":
		answer(line.ID, `"error":{"code":-32600,"message":"a prompt is running"}`)
		done()
		answer(first, `"result":{"stopReason":"end_turn"}`)
	default:
		text, kinds := blocksSaid(v.Prompt)
		// As agy 1.6.4: the first prompt answers at once, and the second owns the run.
		answer(first, `"result":{"stopReason":"end_turn"}`)
		done()
		f.text("step-2", "Got "+text+" with "+kinds)
		answer(line.ID, `"result":{"stopReason":"end_turn"}`)
	}
	return true
}

// steered is OpenCode's: it says nothing of a second prompt until its turn ends, and answers both then.
func (f *fakeOpenCode) steered(scenario string, first json.RawMessage) bool {
	f.call("c1", "read", "read", `{"filePath":"a.txt"}`)
	line, ok := f.next()
	if !ok || line.Method != "session/prompt" {
		return false
	}
	var v struct {
		Prompt []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(line.Params, &v)
	answer := func(id json.RawMessage, rest string) { f.say(`{"jsonrpc":"2.0","id":` + string(id) + `,` + rest + `}`) }
	switch scenario {
	case "mute":
		return false
	case "refusing":
		answer(line.ID, `"error":{"code":-32600,"message":"a prompt is running"}`)
		f.done("c1", "completed", `{"output":"ok"}`)
		answer(first, `"result":{"stopReason":"end_turn"}`)
	default:
		text, kinds := blocksSaid(v.Prompt)
		f.done("c1", "completed", `{"output":"ok"}`)
		f.text("step-2", "Got "+text+" with "+kinds)
		answer(first, `"result":{"stopReason":"end_turn"}`)
		answer(line.ID, `"result":{"stopReason":"end_turn"}`)
	}
	return true
}

// steered is Pi's: `steer` answers success, then the message shows as a user's once delivered.
func (f *fakePi) steered(scenario string) bool {
	f.say(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{"path":"a.txt"}}`)
	line, ok := f.next()
	if !ok || line["type"] != "steer" {
		return false
	}
	id, _ := line["id"].(string)
	text, _ := line["message"].(string)
	answer := func(rest string) {
		f.say(`{"id":` + quote(id) + `,"type":"response","command":"steer",` + rest + `}`)
	}
	done := func() {
		f.say(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"read","result":{"content":[{"type":"text","text":"ok"}]},"isError":false}`)
	}
	switch scenario {
	case "mute":
		return false
	case "refusing":
		answer(`"success":false,"error":"nothing runs"`)
		done()
	case "late":
		// As Pi 1.11.0 once settled: queued, and never delivered.
		done()
		f.reply("All done.", "stop", "")
		f.settled(false)
		answer(`"success":true,"data":{"disposition":"queued"}`)
		return true
	default:
		answer(`"success":true,"data":{"disposition":"queued"}`)
		done()
		said := text
		switch scenario {
		case "resized":
			said += "\n\n[Image: original 4000x3000, displayed at 2000x1500. Multiply coordinates by 2.00 to map to original image.]"
		case "rewritten":
			said = "pas celui-la"
		}
		f.say(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":` + quote(said) + `}]}}`)
		f.reply("Got "+text, "stop", "")
	}
	f.settled(false)
	return true
}

// steers starts a thread of an agent's fake, waits for its first call, then sends a message into the turn.
func (s *setup) steers(start func(prompt, mode string), prompt string) []Entry {
	s.t.Helper()
	start(prompt, "accept-edits")
	s.waitFor(id, KindTool)
	s.m.SteerOnce(msgA, id, "not that", "default", "ask")
	turns := 1
	if strings.HasPrefix(prompt, "refusing") || strings.HasPrefix(prompt, "late") {
		turns = 2
	}
	return s.waitTurns(id, turns)
}

func checkSteered(t *testing.T, prompt string, entries []Entry, want string) {
	t.Helper()
	got := shape(entries)
	if !strings.HasPrefix(got, "prompt("+prompt+") "+want) {
		t.Errorf("entries %s\nwant prompt(%s) %s", got, prompt, want)
	}
	for _, e := range entries {
		if e.Kind == KindPrompt && e.Text == "not that" && (e.Message != msgA || e.Mode != "accept-edits") {
			t.Errorf("sent %+v", e)
		}
	}
}

func TestACodexTurnTakesAMessage(t *testing.T) {
	s := newCodexSetup(t)
	entries := s.steers(s.startCodex, "steered")
	checkSteered(t, "steered", entries, steerDone)
	if e := entries[len(entries)-2]; e.Text != "Got not that with text" {
		t.Errorf("read %q", e.Text)
	}
}

func TestACodexRefusalPutsTheMessageFirst(t *testing.T) {
	s := newCodexSetup(t)
	checkSteered(t, "refusing", s.steers(s.startCodex, "refusing"), "tool tool-result turn:done prompt(not that)")
}

func TestASilentCodexLeavesTheMessageUnsure(t *testing.T) {
	s := newCodexSetup(t)
	checkSteered(t, "mute", s.steers(s.startCodex, "mute"), "tool prompt:unsure(not that) turn:failed")
}

func TestAnAntigravityTurnTakesAMessage(t *testing.T) {
	s := newAgySetup(t)
	entries := s.steers(s.start, "steered")
	checkSteered(t, "steered", entries, "tool prompt:during(not that) tool-result text turn:done")
	if e := entries[len(entries)-2]; e.Text != "Got not that with text" {
		t.Errorf("read %q", e.Text)
	}
}

func TestAnAntigravityRefusalPutsTheMessageFirst(t *testing.T) {
	s := newAgySetup(t)
	checkSteered(t, "refusing", s.steers(s.start, "refusing"), "tool tool-result turn:done prompt(not that)")
}

func TestASilentAntigravityLeavesTheMessageUnsure(t *testing.T) {
	s := newAgySetup(t)
	checkSteered(t, "mute", s.steers(s.start, "mute"), "tool prompt:unsure(not that) turn:failed")
}

func TestAnOpenCodeTurnTakesAMessage(t *testing.T) {
	s := newOpenCodeSetup(t)
	entries := s.steers(s.startOpenCode, "steered")
	// Its entry is written at the next thing OpenCode starts.
	checkSteered(t, "steered", entries, "tool tool-result prompt:during(not that) text turn:done")
}

func TestAnOpenCodeRefusalPutsTheMessageFirst(t *testing.T) {
	s := newOpenCodeSetup(t)
	checkSteered(t, "refusing", s.steers(s.startOpenCode, "refusing"), "tool tool-result turn:done prompt(not that)")
}

func TestASilentOpenCodeLeavesTheMessageUnsure(t *testing.T) {
	s := newOpenCodeSetup(t)
	checkSteered(t, "mute", s.steers(s.startOpenCode, "mute"), "tool prompt:unsure(not that) turn:failed")
}

func TestAPiTurnTakesAMessage(t *testing.T) {
	s := newPiSetup(t)
	entries := s.steers(s.startPi, "steered")
	checkSteered(t, "steered", entries, "tool tool-result prompt:during(not that) text turn:done")
}

func TestAPiRefusalPutsTheMessageFirst(t *testing.T) {
	s := newPiSetup(t)
	checkSteered(t, "refusing", s.steers(s.startPi, "refusing"), "tool tool-result turn:done prompt(not that)")
}

func TestAMessagePiNeverDeliveredRunsNext(t *testing.T) {
	s := newPiSetup(t)
	checkSteered(t, "late", s.steers(s.startPi, "late"), "tool tool-result text turn:done prompt(not that)")
}

func TestASilentPiLeavesTheMessageUnsure(t *testing.T) {
	s := newPiSetup(t)
	checkSteered(t, "mute", s.steers(s.startPi, "mute"), "tool prompt:unsure(not that) turn:failed")
}
