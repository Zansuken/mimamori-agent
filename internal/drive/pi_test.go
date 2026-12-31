package drive

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary stands for `pi` when MIMA_FAKE_PI names a file: it records there its arguments and what it is told,
// then plays the scenario its prompt's first word names, in the shapes pi 1.10.0 was seen to write.

type fakePi struct {
	in     *bufio.Reader
	record string
	asked  int
}

func (f *fakePi) say(v string) { fmt.Println(v) }

// next is the client's next line, noted in the record.
func (f *fakePi) next() (map[string]any, bool) {
	raw, err := f.in.ReadString('\n')
	if err != nil {
		return nil, false
	}
	if file, err := os.OpenFile(f.record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.WriteString(raw)
		_ = file.Close()
	}
	var line map[string]any
	_ = json.Unmarshal([]byte(raw), &line)
	return line, true
}

func (f *fakePi) reply(text, stop, failure string) {
	extra := ""
	if failure != "" {
		extra = `,"errorMessage":` + quote(failure)
	}
	f.say(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"SECRET thought"},{"type":"text","text":` + quote(text) + `}],"provider":"laptop","model":"qwen4","stopReason":"` + stop + `"` + extra + `}}`)
}

// call plays a tool call: its start, mimamori's dialog about it, and its end as the answer says. It returns the answer.
func (f *fakePi) call(id, tool, args, output string) string {
	f.say(`{"type":"tool_execution_start","toolCallId":"` + id + `","toolName":"` + tool + `","args":` + args + `}`)
	f.asked++
	ask := fmt.Sprintf(`{"tool":%q,"call":%q,"input":%s}`, tool, id, args)
	f.say(fmt.Sprintf(`{"type":"extension_ui_request","id":"ui-%d","method":"select","title":%s,"options":["allow","deny"]}`, f.asked, quote(piAsk+ask)))
	answer := "stdin closed"
	for {
		line, ok := f.next()
		if !ok {
			break
		}
		if line["type"] == "extension_ui_response" {
			answer = "cancelled"
			if v, ok := line["value"].(string); ok {
				answer = v
			}
			break
		}
	}
	if answer == piAllow {
		f.say(`{"type":"tool_execution_end","toolCallId":"` + id + `","toolName":"` + tool + `","result":{"content":[{"type":"text","text":` + quote(output) + `}]},"isError":false}`)
	} else {
		f.say(`{"type":"tool_execution_end","toolCallId":"` + id + `","toolName":"` + tool + `","result":{"content":[{"type":"text","text":"The member did not approve this call."}]},"isError":true}`)
	}
	return answer
}

func (f *fakePi) settled(aborted bool) {
	f.say(`{"type":"agent_end","messages":[]}`)
	f.say(fmt.Sprintf(`{"type":"agent_settled","aborted":%t}`, aborted))
}

// limits is what our extension says when a provider's answer matched one of the rules `mima` gave it (decision 0115):
// a notification that holds the time the limit resets in milliseconds, and nothing else. Pi then goes on trying.
func (f *fakePi) limits(scenario string) {
	say := func(words string) {
		f.say(`{"type":"extension_ui_request","id":"n-1","method":"notify","message":` + quote(words) + `,"notifyType":"info"}`)
	}
	switch scenario {
	case "limit", "limit-sent-twice", "limit-norule":
		say(fmt.Sprintf("%s%d", piLimit, resetsAt.UnixMilli()))
		if scenario == "limit-sent-twice" {
			say(fmt.Sprintf("%s%d", piLimit, resetsAt.Add(time.Hour).UnixMilli()))
		}
	case "limit-unsaid":
		say(piLimit + "0")
	case "limit-words":
		// Not a number: no limit, whoever said it.
		say(piLimit + "SECRET words of the plan")
	}
}

// afterLimit plays what Pi does next: it retries until it is aborted, and its words are the provider's.
func (f *fakePi) afterLimit(scenario string) int {
	if scenario == "limit-words" || scenario == "limit-norule" {
		f.reply("", "error", "429: SECRET words of the plan")
		f.settled(false)
	} else {
		for {
			line, ok := f.next()
			if !ok {
				return 0
			}
			if line["type"] == "abort" {
				f.reply("", "aborted", "SECRET words of the plan")
				f.settled(true)
				break
			}
		}
	}
	for {
		if _, ok := f.next(); !ok {
			return 0
		}
	}
}

func playPi(record string) int {
	f := &fakePi{in: bufio.NewReader(os.Stdin), record: record}
	dir, _ := os.Getwd()
	_ = os.WriteFile(record+".args", []byte(os.Getenv(ThreadEnv)+"\n"+dir+"\n"+strings.Join(os.Args[1:], " ")), 0o600)
	if tools := os.Getenv(piToolsEnv); tools != "" {
		_ = os.WriteFile(record+".tools", []byte(tools), 0o600)
	}
	if limits, ok := os.LookupEnv(piLimitsEnv); ok {
		_ = os.WriteFile(record+".limits", []byte(limits), 0o600)
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("1.10.0")
		return 0
	}
	if strings.Join(os.Args[1:], " ") == "--mode rpc --no-session" {
		// The probe: both asks, then the end of stdin.
		for {
			line, ok := f.next()
			if !ok {
				return 0
			}
			switch line["id"] {
			case "state":
				f.say(`{"id":"state","type":"response","command":"get_state","success":true,"data":{"model":{"id":"claude-sonnet-5-5","name":"Claude Sonnet 5.5","provider":"anthropic"},"sessionId":"SECRET"}}`)
			case "models":
				f.say(`{"id":"models","type":"response","command":"get_available_models","success":true,"data":{"models":[` +
					`{"id":"claude-sonnet-5-5","name":"Claude Sonnet 5.5","provider":"anthropic","baseUrl":"https://api.anthropic.com"},` +
					`{"id":"qwen4","name":"Qwen 4","provider":"laptop","baseUrl":"http://localhost:9931/v1"},` +
					`{"id":"bad id","name":"Bad","provider":"x"},{"id":"coder","name":"","provider":"desk","baseUrl":"http://192.168.1.20:8080/v1"}]}}`)
			}
		}
	}
	prompt, ok := f.next()
	if !ok || prompt["type"] != "prompt" {
		return 1
	}
	text, _ := prompt["message"].(string)
	text = noteTaken(record, text, argAfter("--append-system-prompt"))
	scenario, _, _ := strings.Cut(text, " ")
	if scenario == "refuse" {
		f.say(`{"id":"prompt","type":"response","command":"prompt","success":false,"error":"No API key for laptop"}`)
		_, _ = f.next()
		return 0
	}
	f.say(`{"id":"prompt","type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}`)
	f.say(`{"type":"agent_start"}`)
	// Read before its prompt shows, then never delivered.
	if os.Remove(f.record+".slow") == nil {
		if line, ok := f.next(); ok && line["type"] == "steer" {
			scenario = "slow"
		}
	}
	f.say(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":` + quote(text) + `}]}}`)
	f.say(`{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":` + quote(text) + `}]}}`)
	switch scenario {
	case "steered", "refusing", "mute", "late", "resized", "rewritten":
		if !f.steered(scenario) {
			return 7
		}
		for {
			if _, ok := f.next(); !ok {
				return 0
			}
		}
	case "tokens":
		f.tokens()
	case "reply":
		f.reply("Reading the config.", "toolUse", "")
		f.call("c1", "read", `{"path":".env"}`, "DB_HOST=SECRET\n# comment")
		answer := f.call("c2", "bash", `{"command":"pnpm test\necho done"}`, "token "+ghToken+"\nok")
		f.reply("Tests: "+answer+".", "stop", "")
	case "reads":
		// The file its prompt names.
		_, file, _ := strings.Cut(text, " ")
		f.reply("Read: "+f.call("c1", "read", `{"path":`+quote(file)+`}`, "SECRET"), "stop", "")
	case "edit":
		inside := f.call("c1", "write", `{"path":"src/a.ts","content":"x"}`, "written")
		outside := f.call("c2", "edit", `{"path":"../other/b.ts","edits":[]}`, "edited")
		f.reply(inside+" "+outside, "stop", "")
	case "tools":
		// The tools of the server its turn was given, then their like.
		var server struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal([]byte(os.Getenv(piToolsEnv)), &server)
		for i, tool := range []string{server.Name + "__start_helper", server.Name + "__stop_helper", server.Name + "__delete_all",
			server.Name + "_x__start_helper", "irko__start_helper"} {
			f.call(fmt.Sprint("c", i), "mcp__"+tool, `{}`, "ok")
		}
		f.reply("Done.", "stop", "")
	case "stop":
		f.call("c1", "bash", `{"command":"rm -rf build"}`, "")
		line, _ := f.next()
		if line["type"] == "abort" {
			f.settled(true)
			_, _ = f.next()
			return 0
		}
	case "orphan":
		middle := exec.Command(os.Args[0])
		middle.Env = append(os.Environ(), "MIMA_FAKE_ROLE=middle")
		_ = middle.Run()
		if line, _ := f.next(); line["type"] == "abort" {
			f.settled(true)
			_, _ = f.next()
			return 0
		}
	case "question":
		f.say(`{"type":"extension_ui_request","id":"q-1","method":"confirm","title":"Trust project?","message":"/home/x/api"}`)
		for {
			line, ok := f.next()
			if !ok || line["type"] == "extension_ui_response" {
				raw, _ := json.Marshal(line)
				f.reply("Heard "+string(raw), "stop", "")
				break
			}
		}
	case "fail":
		f.reply("", "error", "Connection refused: http://localhost:9931/v1")
	case "limit", "limit-unsaid", "limit-words", "limit-sent-twice", "limit-norule":
		f.limits(scenario)
		return f.afterLimit(scenario)
	case "notlimit":
		// A bare 429: no rule of ours matched, so the extension said nothing.
		f.reply("", "error", "429: SECRET words of the plan")
	}
	f.settled(false)
	// Pi ends once its stdin is closed.
	for {
		if _, ok := f.next(); !ok {
			return 0
		}
	}
}

// newPiSetup is a setup whose pi is the fake.
func newPiSetup(t *testing.T) *setup {
	t.Helper()
	s := newSetup(t)
	s.record = filepath.Join(t.TempDir(), "pi.jsonl")
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	t.Setenv("MIMA_FAKE_PI", s.record)
	s.m.opts.Pi = os.Executable
	return s
}

func (s *setup) startPi(prompt, mode string) {
	s.m.StartAgent(AgentPi, id, "~/code/api", false, prompt, "laptop/qwen4", mode)
}

// piTold is what pi was told, one record per line.
func (s *setup) piTold() []map[string]any {
	raw, _ := os.ReadFile(s.record)
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l map[string]any
		if json.Unmarshal([]byte(line), &l) == nil {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestAPiTurnBecomesEntries(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("reply please", "ask")
	approval := s.waitEntry(KindApproval, 1)
	if approval.Name != "bash" || approval.Request != "pnpm test\necho done" || approval.Always != "" {
		t.Fatalf("approval %+v", approval)
	}
	s.m.Answer(id, approval.ID, true, false)
	entries := s.waitTurns(id, 1)
	if got := kinds(entries); got != "prompt,text,tool,tool-result,tool,approval,approval-answer,tool-result,text,turn" {
		t.Fatalf("kinds %s: %+v", got, entries)
	}
	if e := entries[1]; e.Text != "Reading the config." || e.Model != "laptop/qwen4" {
		t.Errorf("text %+v", e)
	}
	if e := entries[2]; e.ID != "c1" || e.Name != "read" || e.Summary != ".env" {
		t.Errorf("read %+v", e)
	}
	if e := entries[3]; e.Output != "DB_HOST=[masked]\n# comment" {
		t.Errorf(".env read %q", e.Output)
	}
	if e := entries[4]; e.Summary != "pnpm test" || e.Input != `{"command":"pnpm test\necho done"}` {
		t.Errorf("bash %+v", e)
	}
	if e := entries[7]; e.Output != "token [masked]\nok" || e.IsError {
		t.Errorf("bash output %+v", e)
	}
	if e := entries[8]; e.Text != "Tests: allow." {
		t.Errorf("text %q", e.Text)
	}
	if e := entries[9]; e.Status != StatusDone || e.Error != nil {
		t.Errorf("turn %+v", e)
	}
	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), "SECRET") {
		t.Errorf("a thought or a secret leaked: %s", raw)
	}
	args, _ := os.ReadFile(s.record + ".args")
	lines := strings.Split(string(args), "\n")
	dir := filepath.Join(s.home, ".mimamori", "pi")
	want := "--mode rpc --session-id " + id + " --extension " + filepath.Join(dir, "claude-compat.ts") + " --extension " +
		filepath.Join(dir, "mimamori.ts") + " --model laptop/qwen4"
	if len(lines) != 3 || lines[0] != id || !sameDir(lines[1], s.folder) || lines[2] != want {
		t.Errorf("pi ran as %q", args)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "mimamori.ts")); err != nil || !strings.Contains(string(raw), "mimamori:approval") {
		t.Errorf("extension %q %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "claude-compat.ts")); err != nil || !strings.Contains(string(raw), "PreToolUse") {
		t.Errorf("claude-compat %q %v", raw, err)
	}
	told := s.piTold()
	if len(told) < 1 || told[0]["type"] != "prompt" || told[0]["message"] != "reply please" {
		t.Errorf("told %+v", told)
	}
}

// Accept edits lets an edit inside the folder go ahead unasked, and asks for one outside it. A denial goes on.
func TestPiAcceptEditsAsksOutsideTheFolder(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("edit", "accept-edits")
	approval := s.waitEntry(KindApproval, 1)
	if approval.Name != "edit" || !strings.Contains(approval.Request, `"path": "../other/b.ts"`) {
		t.Fatalf("approval %+v", approval)
	}
	s.m.Answer(id, approval.ID, false, false)
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != "allow cancelled" {
		t.Errorf("answers %q", got)
	}
	if e := lastOf(entries); e.Status != StatusDone {
		t.Errorf("turn %+v", e)
	}
	if n := strings.Count(kinds(entries), "approval,"); n != 1 {
		t.Errorf("%d approvals: %s", n, kinds(entries))
	}
}

// Accept everything asks for nothing, and a mode changed during the turn holds for its next call.
func TestPiModeChangesAtOnce(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("edit", "accept-all")
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != "allow allow" || strings.Contains(kinds(entries), "approval") {
		t.Errorf("accept-all %q %s", got, kinds(entries))
	}

	s.m.Send(id, "reply", "laptop/qwen4", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Mode(id, "accept-all")
	// What waits still does: the member answers it.
	if pending := s.waitEntry(KindApproval, 1); pending.Name != "bash" {
		t.Fatalf("approval %+v", pending)
	}
}

func TestStoppingAPiTurnAnswersWhatWaitsThenAborts(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("stop", "ask")
	s.waitEntry(KindApproval, 1)
	s.m.Stop(id)
	entries := s.waitTurns(id, 1)
	if e := lastOf(entries); e.Status != StatusStopped {
		t.Errorf("turn %+v", e)
	}
	told := s.piTold()
	var types []string
	for _, l := range told {
		kind, _ := l["type"].(string)
		if l["cancelled"] == true {
			kind += ":cancelled"
		}
		types = append(types, kind)
	}
	if got := strings.Join(types, ","); got != "prompt,extension_ui_response:cancelled,abort" {
		t.Errorf("told %s", got)
	}
}

// Another extension's dialog becomes a question, and the member's answer goes back as Pi expects it.
func TestAPiExtensionsDialogIsAQuestion(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("question", "ask")
	question := s.waitEntry(KindQuestion, 1)
	if len(question.Questions) != 1 || question.Questions[0].Question != "Trust project?\n\n/home/x/api" || len(question.Questions[0].Options) != 2 {
		t.Fatalf("question %+v", question)
	}
	s.m.Reply(id, question.ID, []Reply{{Choices: []int{0}}})
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != `Heard {"confirmed":true,"id":"q-1","type":"extension_ui_response"}` {
		t.Errorf("answer %q", got)
	}
}

func TestAPiTurnThatFailsSaysWhy(t *testing.T) {
	for _, c := range []struct{ prompt, failure string }{
		{"fail", "Connection refused: http://localhost:9931/v1"},
		{"refuse", "No API key for laptop"},
	} {
		t.Run(c.prompt, func(t *testing.T) {
			s := newPiSetup(t)
			s.startPi(c.prompt, "ask")
			e := lastOf(s.waitTurns(id, 1))
			if e.Status != StatusFailed || e.Error == nil || *e.Error != c.failure {
				t.Errorf("turn %+v", e)
			}
		})
	}
	t.Run("no plan mode", func(t *testing.T) {
		s := newPiSetup(t)
		s.startPi("reply", "plan")
		e := lastOf(s.waitTurns(id, 1))
		if e.Status != StatusFailed || e.Error == nil || *e.Error != piNoMode {
			t.Errorf("turn %+v", e)
		}
	})
	t.Run("not installed", func(t *testing.T) {
		s := newPiSetup(t)
		s.m.opts.Pi = func() (string, error) { return "", os.ErrNotExist }
		s.startPi("reply", "ask")
		e := lastOf(s.waitTurns(id, 1))
		if e.Status != StatusFailed || e.Error == nil || *e.Error != piMissing {
			t.Errorf("turn %+v", e)
		}
	})
}

func TestPiGoesAhead(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "code", "api")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		mode, tool, path string
		want             bool
	}{
		{"ask", "read", "/etc/passwd", true},
		{"ask", "TodoWrite", "", true},
		{"ask", "write", "a.ts", false},
		{"accept-edits", "write", "src/a.ts", true},
		{"accept-edits", "edit", filepath.Join(dir, "b.ts"), true},
		{"accept-edits", "edit", "~/code/api/b.ts", true},
		{"accept-edits", "edit", "../web/b.ts", false},
		{"accept-edits", "edit", "~/.bashrc", false},
		{"accept-edits", "write", "", false},
		{"accept-edits", "bash", "", false},
		{"accept-edits", "write", "@.git/hooks/pre-commit", false},
		{"accept-edits", "mcp__db__query", "", false},
		{"accept-all", "bash", "", true},
	} {
		if got := piGoesAhead(c.mode, c.tool, c.path, dir, home); got != c.want {
			t.Errorf("%s %s %s: %v", c.mode, c.tool, c.path, got)
		}
	}
}

func TestProbePi(t *testing.T) {
	record := filepath.Join(t.TempDir(), "pi.jsonl")
	t.Setenv("MIMA_FAKE_PI", record)
	none := func() (string, error) { return "", os.ErrNotExist }
	agents := Probe(t.Context(), t.TempDir(), none, none, os.Executable, none, none, none)
	if len(agents) != 6 || agents[2].Agent != AgentPi {
		t.Fatalf("agents %+v", agents)
	}
	pi := agents[2]
	if !pi.Installed || pi.Version == nil || *pi.Version != "1.10.0" || pi.SignedIn != nil {
		t.Errorf("pi %+v", pi)
	}
	want := []AgentModel{{ID: "anthropic/claude-sonnet-5-5", Name: "Claude Sonnet 5.5"}, {ID: "laptop/qwen4", Name: "Qwen 4"}, {ID: "desk/coder", Name: "coder"}}
	if fmt.Sprint(pi.Models) != fmt.Sprint(want) {
		t.Errorf("models %+v", pi.Models)
	}
	if missing := probePi(t.Context(), t.TempDir(), none); missing.Installed || len(missing.Models) != 0 {
		t.Errorf("missing %+v", missing)
	}
}

// A rule of ours matched: the turn ends on the limit and its owner reads nothing of it (decision 0115).
// withPiRule gives the turn one rule, as a later provider would, for the length of a test.
func withPiRule(t *testing.T) {
	old := piLimits
	piLimits = []piLimitRule{{Provider: "plan", Status: 429, Header: "x-plan-status", Equals: "exhausted"}}
	t.Cleanup(func() { piLimits = old })
}

// With no rule, which is the list today, our extension's notification is no limit either: another extension may send it.
func TestNoRuleNoPiLimit(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("limit-norule", "ask")
	failedWith(t, s.waitTurns(id, 1), "429: SECRET words of the plan")
	s.quiet(id)
	if got := s.m.Limits(); len(got) != 0 {
		t.Errorf("limits %+v", got)
	}
}

func TestPiSaysItsLimit(t *testing.T) {
	withPiRule(t)
	for prompt, resets := range map[string]time.Time{"limit": resetsAt, "limit-sent-twice": resetsAt, "limit-unsaid": {}} {
		t.Run(prompt, func(t *testing.T) {
			s := newPiSetup(t)
			s.startPi(prompt, "ask")
			s.stoppedByLimit(s.waitTurns(id, 1), resets)
			// Pi was told to stop trying.
			if !slices.ContainsFunc(s.piTold(), func(line map[string]any) bool { return line["type"] == "abort" }) {
				t.Error("Pi was not aborted")
			}
		})
	}
}

// What no rule says is no limit: a bare 429, a notification that holds no number, a local model. Today's message.
func TestWhatIsNoLimitOfPi(t *testing.T) {
	for _, prompt := range []string{"notlimit", "limit-words"} {
		t.Run(prompt, func(t *testing.T) {
			s := newPiSetup(t)
			s.startPi(prompt, "ask")
			entries := s.waitTurns(id, 1)
			failedWith(t, entries, "429: SECRET words of the plan")
			s.quiet(id)
			if got := s.m.Limits(); len(got) != 0 {
				t.Errorf("limits %+v", got)
			}
		})
	}
}

func TestAPiThreadResumesAtItsReset(t *testing.T) {
	withPiRule(t)
	s := newPiSetup(t)
	s.startPi("limit", "ask")
	s.waitTurns(id, 1)
	s.quiet(id)
	s.plan(id, orderID)
	s.at(resetsAt.Add(time.Minute))
	s.askedFor(orderID)
	s.allow(id, orderID, continues)
	s.waitTurns(id, 2)
	s.quiet(id)
	s.prompted(id, "limit", "resumed: "+continues)
}

// The rules are given to the extension in its environment, and only when there are some: none is the list today, as no
// provider can be told for sure (decision 0115), and then the extension listens to nothing.
func TestPiIsGivenItsRulesOnlyWhenThereAreSome(t *testing.T) {
	s := newPiSetup(t)
	s.startPi("reply", "accept-all")
	s.waitTurns(id, 1)
	if _, err := os.Stat(s.record + ".limits"); err == nil {
		t.Error("an empty list is given")
	}
	if len(piLimits) != 0 {
		t.Fatalf("a rule ships: %+v", piLimits)
	}
	rule := piLimitRule{Provider: "plan", Status: 429, Header: "x-plan-status", Equals: "exhausted", Reset: "x-plan-reset", Unit: "epoch"}
	s = newPiSetup(t)
	defer func(old []piLimitRule) { piLimits = old }(piLimits)
	piLimits = []piLimitRule{rule}
	s.startPi("reply", "accept-all")
	s.waitTurns(id, 1)
	raw, err := os.ReadFile(s.record + ".limits")
	var got []piLimitRule
	if err != nil || json.Unmarshal(raw, &got) != nil || len(got) != 1 || got[0] != rule {
		t.Errorf("rules %q (%v)", raw, err)
	}
}
