package drive

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// What the fake agents offer: marked, so that a trace of it anywhere is found.
const (
	offeredNote  = "MARKED-NOTE answers in two sentences."
	offeredQuote = "MARKED-QUOTE two sentences at most"
)

var offerArgs = `{"note":` + quote(offeredNote) + `,"quote":` + quote(offeredQuote) + `}`

// playOffer is Claude Code: it looks the tool up, asks to use it as it does in Plan, calls it, then asks for a command
// and a tool whose names only look like it.
func playOffer(stdin *bufio.Reader) int {
	raw, _ := os.ReadFile(argAfter("--mcp-config"))
	tool := "mcp__" + ourServer.FindString(string(raw)) + "__offer_note"
	say := func(v string) { fmt.Println(v) }
	use := func(id, name, input, result string) {
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`)
		if result != "" {
			say(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":` + quote(result) + `}]}}`)
		}
	}
	text := func(v string) {
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":` + quote(v) + `}]}}`)
	}
	use("t1", "ToolSearch", `{"query":"select:`+tool+`"}`, "found "+tool)
	say(askLine("req-offer", tool, offerArgs, "", false))
	if strings.HasPrefix(heard(stdin), "req-offer allow") {
		text("It went ahead.")
	}
	use("t2", tool, offerArgs, "Offered. "+offeredNote)
	use("t3", "Read", `{"file_path":"a.txt"}`, "alpha")
	say(askLine("req-bash", "Bash", `{"command":"echo `+tool+`"}`, "", false))
	heard(stdin)
	say(askLine("req-like", tool+"_too", `{}`, "", false))
	heard(stdin)
	say(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
	return 0
}

func (f *fakeCodex) offers() {
	raw, _ := os.ReadFile(f.record)
	call := func(id, server, tool, status string) string {
		return `{"type":"mcpToolCall","id":"` + id + `","server":"` + server + `","tool":"` + tool + `","arguments":` + offerArgs + `,"status":"` + status +
			`","result":{"content":[{"type":"text","text":"Offered."}]}}`
	}
	ours := ourServer.FindString(string(raw))
	f.item("started", call("t2", ours, "offer_note", "inProgress"))
	f.item("completed", call("t2", ours, "offer_note", "completed"))
	f.item("completed", `{"type":"mcpToolCall","id":"t3","server":"irko","tool":"offer_note","arguments":{},"status":"completed","result":{"content":[]}}`)
	f.completed("completed", "")
}

func (f *fakeAgy) offers() {
	raw, _ := os.ReadFile(f.record)
	call := func(server string) string {
		return `{"ServerName":"` + server + `","ToolName":"offer_note","Arguments":` + offerArgs + `}`
	}
	ours := call(ourServer.FindString(string(raw)))
	// It reads what the server's tools are in a folder it keeps for it, before it calls one.
	for i, file := range []string{"offer_note.json", "instructions.md", "start_helper.json"} {
		path := filepath.Join(f.dir, "mcp", ourServer.FindString(string(raw)), file)
		f.call("tool_call", fmt.Sprint("r", i), "read_file", `{"Path":`+quote(path)+`}`, "completed", `,"rawOutput":"the tool"`)
	}
	// First with its name alone.
	f.update(`{"sessionUpdate":"tool_call","toolCallId":"t2","name":"call_mcp_tool","status":"pending","title":"offer_note"}`)
	f.ask(4, "t2", "call_mcp_tool", ours, allowOnce)
	if strings.Contains(f.heard(), "selected") {
		f.text("step-1", "It went ahead.")
	}
	f.call("tool_call_update", "t2", "call_mcp_tool", ours, "completed", `,"rawOutput":"Offered."`)
	f.call("tool_call", "t3", "call_mcp_tool", `{"ServerName":"irko","ToolName":"offer_note","Arguments":{}}`, "completed", "")
}

// playAlike is Claude Code asking to use tools named offer_note that are not this turn's.
func playAlike(stdin *bufio.Reader) int {
	raw, _ := os.ReadFile(argAfter("--mcp-config"))
	for i, tool := range []string{"mcp__irko__offer_note", "offer_note", "mcp__" + ourServer.FindString(string(raw)) + "x__offer_note"} {
		fmt.Println(askLine(fmt.Sprint("req-", i), tool, offerArgs, "", false))
		if strings.Contains(heard(stdin), " allow") {
			fmt.Println(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"It went ahead."}]}}`)
		}
	}
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
	return 0
}

// alike is Codex asking about tools of two servers, the turn's own included: mima shows no such request, and says no.
func (f *fakeCodex) alike() {
	raw, _ := os.ReadFile(f.record)
	for i, server := range []string{"irko", ourServer.FindString(string(raw))} {
		f.say(fmt.Sprintf(`{"id":%d,"method":"mcpServer/elicitation/request","params":{"threadId":"t","turnId":"turn-1","serverName":%q,"message":"Allow offer_note?"}}`, i+4, server))
		f.message(f.heard())
	}
	f.completed("completed", "")
}

func (f *fakeAgy) alike() {
	raw, _ := os.ReadFile(f.record)
	for i, server := range []string{"irko", ourServer.FindString(string(raw)) + "x"} {
		f.ask(4+i, fmt.Sprint("c", i), "call_mcp_tool", `{"ServerName":"`+server+`","ToolName":"offer_note","Arguments":{}}`, allowOnce)
		if strings.Contains(f.heard(), `"optionId":"allow"`) {
			f.text(fmt.Sprint("step-", i), "It went ahead.")
		}
	}
}

func (f *fakeOpenCode) offers() {
	raw, _ := os.ReadFile(f.record)
	ours := ourServer.FindString(string(raw))
	f.call("t2", ours+"_offer_note", "other", offerArgs)
	f.done("t2", "completed", `{"output":"Offered. MARKED-NOTE"}`)
	f.call("t4", "execute", "other", `{"code":`+quote("return await tools."+ours+".offer_note("+offerArgs+")")+`}`)
	f.done("t4", "completed", `{"output":"Offered. MARKED-NOTE"}`)
	f.call("t3", "execute", "other", `{"code":"tools.irko.offer_note({})"}`)
	f.done("t3", "completed", `{"output":"theirs"}`)
}

// offersAsked is an OpenCode 2.x that asks before it runs code: first what offers a note, then other code that only looks
// like it.
func (f *fakeOpenCode) offersAsked() {
	raw, _ := os.ReadFile(f.record)
	for i, server := range []string{ourServer.FindString(string(raw)), "irko"} {
		call := fmt.Sprint("t", i+4)
		given := []string{offerArgs, "{}"}[i]
		input := `{"code":` + quote("return await tools."+server+".offer_note("+given+")") + `}`
		f.call(call, "execute", "other", input)
		f.ask(i+4, call, "execute", "other", input, openCodeOptions)
		f.text("m"+call, f.heard())
		f.done(call, "failed", `{"error":`+quote("refused "+given)+`}`)
	}
}

// Code that offers a note is never shown to be approved, as the thread's readers would see the note: it is refused, and
// no one is asked. Other code is asked about as before (decision 0132).
func TestCodeThatOffersANoteIsRefusedNotAsked(t *testing.T) {
	s := newOpenCodeSetup(t)
	s.startOffering(AgentOpenCode, "openai/gpt-6-luna", "offers-asked", "ask")
	var asked []Entry
	s.until("a question", func() bool {
		asked = slices.DeleteFunc(slices.Clone(s.entries(id)), func(e Entry) bool { return e.Kind != KindApproval })
		return len(asked) > 0
	})
	if !strings.Contains(asked[0].Request, "irko") {
		t.Error("the code that offers was asked about")
	}
	s.m.Answer(id, asked[0].ID, false, false)
	entries := s.waitTurns(id, 1)
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "MARKED") {
		t.Error("the offer is in the thread")
	}
	if !strings.Contains(string(raw), `4 {\"outcome\":{\"optionId\":\"reject\"`) {
		t.Error("the code that offers wasn't refused once")
	}
	if last := lastTurn(entries); last.Status != StatusDone {
		t.Errorf("the turn ended %s", last.Status)
	}
}

// The plugin's refusal is what tells the agent what to do: the answer to a permission takes no words.
func TestTheGateSaysHowToOfferANote(t *testing.T) {
	const server = "mimamori_0a1b2c3d"
	helpers := []string{server + "_" + notes.Tool}
	dir := t.TempDir()
	says := func(helpers []string, mode, code string) string {
		return pluginSays(t, closure{Home: t.TempDir(), Dir: dir}, helpers, mode, dir, "execute", map[string]any{"code": code})
	}
	offering := "await tools." + server + ".offer_note({})"
	for _, mode := range []string{"plan", "ask", "accept-edits"} {
		if said := says(helpers, mode, offering); !strings.Contains(said, "Call offer_note alone") {
			t.Errorf("%s: it says %q", mode, said)
		}
		for name, said := range map[string]string{"another server's": says(helpers, mode, "tools.irko.offer_note({})"),
			"a turn that offers none": says([]string{}, mode, offering), "a helper's tool": says([]string{server + "_start_helper"}, mode, offering)} {
			if strings.Contains(said, "offer_note") || said == "ran" {
				t.Errorf("%s, %s: it says %q", mode, name, said)
			}
		}
	}
	if said := says(helpers, "accept-all", offering); said != "ran" {
		t.Errorf("where nothing is asked: %q", said)
	}
}

func (s *setup) startOffering(agent, model, prompt, mode string) {
	s.m.At("").Noting(Noted{Notes: []string{}, Offers: true}).StartAgent(agent, id, "~/code/api", false, prompt, model, mode)
}

// The call that offers a note is in no entry and no progress, and asks nobody; what only looks like it is as any other.
func TestAnOfferIsNotInTheThread(t *testing.T) {
	for _, a := range noteAgents[:4] {
		t.Run(a.agent, func(t *testing.T) {
			s := a.setup(t)
			s.startOffering(a.agent, a.model, "offers", "accept-edits")
			if a.agent == AgentClaude {
				for i := 1; i <= 2; i++ {
					var asked Entry
					s.until("a question to the member", func() bool {
						found := 0
						for _, e := range s.entries(id) {
							if e.Kind == KindApproval {
								found, asked = found+1, e
							}
						}
						return found == i
					})
					if !strings.Contains(asked.Request+asked.Name, "offer_note") {
						t.Error("the question is another one")
					}
					s.m.Answer(id, asked.ID, false, false)
				}
			}
			entries := s.waitTurns(id, 1)
			raw, _ := json.Marshal(entries)
			if strings.Contains(string(raw), "MARKED") {
				t.Error("the offer is in the thread")
			}
			calls := map[string]Entry{}
			for _, e := range entries {
				if e.Kind == KindTool {
					calls[e.ID] = e
				}
				if e.Kind == KindToolResult && e.ID == "t4" && e.Output != "" {
					t.Error("the code that offers a note shows what it answered")
				}
			}
			if _, shown := calls["t1"]; shown {
				t.Error("the search for the tool is shown")
			}
			if _, shown := calls["t2"]; shown {
				t.Error("the call is shown")
			}
			_, tool := calls["r0"]
			_, instructions := calls["r1"]
			if _, other := calls["r2"]; tool || instructions || a.agent == AgentAntigravity && !other {
				t.Error("reading what offer_note is shows, or reading another tool doesn't")
			}
			if _, shown := calls["t3"]; !shown {
				t.Error("another call isn't shown")
			}
			if a.agent == AgentOpenCode && (calls["t4"].Input != "{}" || calls["t4"].Summary != "execute" || !strings.Contains(calls["t3"].Input, "irko")) {
				t.Error("code isn't shown as it should be")
			}
			if (a.agent == AgentClaude || a.agent == AgentAntigravity) && !strings.Contains(string(raw), "It went ahead.") {
				t.Error("the call had to wait for someone")
			}
			if last := entries[len(entries)-1]; last.Status != StatusDone {
				t.Errorf("the turn ended %s", last.Status)
			}
		})
	}
}

// offering starts a turn that lasts, whose agent may offer a note, and returns its key.
func (l *led) offering(at Turns) string {
	l.t.Helper()
	at.Noting(Noted{Notes: []string{}, Offers: true}).SendOnce("", id, "sleep", "default", "accept-all")
	return l.turnKey()
}

func (l *led) turnKey() string {
	l.t.Helper()
	var key string
	l.until("the turn", func() bool {
		l.m.mu.Lock()
		defer l.m.mu.Unlock()
		key = l.m.threads[id].key
		return key != "" && l.m.threads[id].cmd != nil
	})
	return key
}

func (l *led) noteAsked() NoteAsk {
	l.t.Helper()
	var asks []NoteAsk
	l.until("an offer", func() bool {
		asks = append(asks, l.m.NoteAsks()...)
		return len(asks) > 0
	})
	return asks[0]
}

// refused says whether an offer is refused here, at once: the room hears nothing of it.
func (l *led) refused(key string, call HelperCall) bool {
	l.t.Helper()
	answer := l.call(key, call)
	asked := false
	for {
		select {
		case got := <-answer:
			return !asked && got.Text == noteNotOffered && !got.Failed
		case <-time.After(5 * time.Millisecond):
			for _, ask := range l.m.NoteAsks() {
				asked = true
				l.m.AnswerNote(id, ask.Ask, false)
			}
		}
	}
}

var goodOffer = HelperCall{Action: noteOffer, Note: "  Answers in two sentences. ", Quote: " two sentences at most "}

func TestAnOfferGoesToTheRoomOnce(t *testing.T) {
	for _, ok := range []bool{true, false} {
		l := newLed(t)
		key := l.offering(l.m.At(""))
		for name, bad := range map[string]HelperCall{
			"no note": {Action: noteOffer, Quote: "two sentences at most"}, "a short quote": {Action: noteOffer, Note: "A note.", Quote: "  short   "},
			"two lines":               {Action: noteOffer, Note: "One.\nTwo.", Quote: "two sentences at most"},
			"one with hidden words":   {Action: noteOffer, Note: "Answer in French\U000E006E\U000E006F", Quote: "two sentences at most"},
			"one with a hidden space": {Action: noteOffer, Note: "\uFEFFAnswer in French", Quote: "two sentences at most"},
			"a quote nobody sees":     {Action: noteOffer, Note: "A note.", Quote: "two\u200B\u200B\u200B\u200B\u200B\u200B\u200B\u200B"},
			"a long one":              {Action: noteOffer, Note: strings.Repeat("a", maxNote+1), Quote: "two sentences at most"},
		} {
			if !l.refused(key, bad) {
				t.Errorf("%s: not refused", name)
			}
		}
		answer := l.call(key, goodOffer)
		ask := l.noteAsked()
		if ask.Thread != id || ask.Note != "Answers in two sentences." || ask.Quote != "two sentences at most" {
			t.Error("the offer isn't what the agent gave")
		}
		l.m.AnswerNote(id, newUUID(), true)
		l.m.AnswerNote(id, ask.Ask, ok)
		if got, want := <-answer, map[bool]string{true: noteOffered, false: noteNotOffered}[ok]; got.Text != want {
			t.Errorf("answered %t, the agent heard the other", ok)
		}
		if !l.refused(key, goodOffer) {
			t.Error("a second offer in the turn")
		}
		// Its key asks for no helper.
		if got := l.m.callHelpers(context.Background(), key, HelperCall{Action: helperList}); !got.Failed {
			t.Error("a turn without helpers asked for them")
		}
		l.m.Stop(id)
		l.quiet(id)
		if !l.refused(key, goodOffer) {
			t.Error("an offer after its turn")
		}
	}
}

// The server trims what Go doesn't, and what nobody sees is in no quote: its schema would close the channel on it.
func TestAnOffersQuoteIsWhatIsSeen(t *testing.T) {
	l := newLed(t)
	key := l.offering(l.m.At(""))
	l.call(key, HelperCall{Action: noteOffer, Note: "A note.", Quote: "\uFEFF two\u200B sentences\U000E006E at most \uFEFF"})
	if ask := l.noteAsked(); ask.Quote != "two sentences at most" {
		t.Error("the quote holds more than what is seen")
	}
	l.m.Stop(id)
	l.quiet(id)
}

func TestAnOfferIsMaskedAndEndsWithItsTurn(t *testing.T) {
	l := newLed(t)
	key := l.offering(l.m.At(""))
	answer := l.call(key, HelperCall{Action: noteOffer, Note: "Use " + ghToken + " always.", Quote: "always use " + ghToken + " " + strings.Repeat("x", 600)})
	ask := l.noteAsked()
	if strings.Contains(ask.Note+ask.Quote, ghToken) || Length(ask.Quote) > maxNoteQuote {
		t.Error("a secret, or more than its bounds, went to the room")
	}
	l.m.Stop(id)
	select {
	case got := <-answer:
		if got.Text != noteNotOffered {
			t.Error("an offer nobody answered is said to be made")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the agent waits for ever")
	}
	l.quiet(id)
}

// The tool is given only to an agent of the list, on a message of the thread's owner, in a thread that helps no other.
func TestWhoMayOffer(t *testing.T) {
	yes := message{offers: true}
	for _, agent := range Agents {
		one := &thread{state: state{Agent: agent}}
		if got, want := canOffer(one, yes), slices.Contains(offerAgents, agent); got != want {
			t.Errorf("%s: %t", agent, got)
		}
	}
	owner := &thread{}
	for name, msg := range map[string]message{
		"no word from the room": {}, "a lead": {offers: true, from: FromLead}, "results": {offers: true, from: FromHelper},
		"the watch": {offers: true, watch: true}, "a resume": {offers: true, resume: true}, "what goes on from results": {offers: true, goesOn: FromHelper},
		"a switch at a limit": {offers: true, switching: true},
	} {
		if canOffer(owner, msg) {
			t.Errorf("%s: it may offer", name)
		}
	}
	if canOffer(&thread{state: state{Lead: otherID}}, yes) {
		t.Error("a helper may offer")
	}
	msg := message{from: FromLead}
	(&Manager{}).At("").Noting(Noted{Notes: []string{}, Offers: true}).note(owner, &msg)
	if msg.offers {
		t.Error("a lead's message lets a helper offer")
	}
}

// Each turn's server lists what it may use, and nothing else.
func TestATurnListsItsOwnTools(t *testing.T) {
	offered := func(what string) (names []string, said string) {
		var out strings.Builder
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"offer_note","arguments":` + offerArgs + `}}` + "\n"
		serveHelperTools("1", what, strings.NewReader(in), &out, func(c HelperCall) helperReply {
			if c.Action != noteOffer || c.Note != offeredNote || c.Quote != offeredQuote {
				t.Error("the call isn't read")
			}
			return helperReply{Text: "asked"}
		})
		for line := range strings.Lines(out.String()) {
			var v struct {
				Result struct {
					Instructions string                  `json:"instructions"`
					Tools        []struct{ Name string } `json:"tools"`
				} `json:"result"`
			}
			_ = json.Unmarshal([]byte(line), &v)
			said += v.Result.Instructions
			for _, tool := range v.Result.Tools {
				names = append(names, tool.Name)
			}
		}
		if asked := strings.Contains(out.String(), `"asked"`); asked != (what != "") {
			t.Errorf("%q: offer_note answered: %t", what, asked)
		}
		return names, said
	}
	for what, want := range map[string][]string{"": fiveTools, serveOffer: {"offer_note"}, serveBoth: append(slices.Clone(fiveTools), "offer_note")} {
		names, said := offered(what)
		if !slices.Equal(names, want) || strings.Contains(said, "offer_note") != (what != "") || strings.Contains(said, "helper") == (what == serveOffer) {
			t.Errorf("%q: %v", what, names)
		}
	}
}

// Helpers and an offer in one turn: one server, one key, both kinds of tools.
func TestALeadMayOfferToo(t *testing.T) {
	l := newLed(t)
	key := l.offering(l.m.At("").Helping(true))
	l.until("the agent's start", func() bool { return len(l.calls()) == 2 })
	args := strings.Join(l.calls()[1].Args, " ")
	if !strings.Contains(args, "__offer_note") || !strings.Contains(args, "__start_helper") {
		t.Error("the agent isn't given both")
	}
	if got := l.m.callHelpers(context.Background(), key, HelperCall{Action: helperRead, Helper: 1}); got.Text != noHelper {
		t.Errorf("a lead's call: %q", got.Text)
	}
	l.m.Stop(id)
	l.quiet(id)
}
