package serve

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const (
	helperLead  = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"
	helperAsk   = "3d8f2a61-5b7c-4e9d-a1f0-6c4b2e8d7a53"
	helperClaim = "9a1b3c5d-7e2f-4b6a-8d0c-1f3e5a7b9c2d"
)

// Ironclad rule 5: what the daemon sends for helper threads matches the fixtures packages/protocol checks (MIM-135).
func TestHelperMessagesMatchTheContract(t *testing.T) {
	ask := func(action string, number int, more drive.HelperAsk) HelperAsk {
		more.Thread, more.Ask, more.Action, more.Helper = helperLead, helperAsk, action, number
		return NewHelperAsk(more, true)
	}
	prompt := func(thread string, seq int, text, from string) ThreadEntry {
		return NewThreadEntry(drive.Numbered{Thread: thread, Seq: seq, Entry: drive.Entry{Kind: drive.KindPrompt,
			At: "2026-12-25T09:30:00.000Z", Text: text, Model: "sonnet", Mode: "ask", From: from}})
	}
	const task = "Write the tests of the parser."
	for name, message := range map[string]any{
		"thread-helper-ask-start-plain": ask("start", 0, drive.HelperAsk{Text: task}),
		"thread-helper-ask-start-named": ask("start", 0, drive.HelperAsk{Text: task, Name: "Parser tests"}),
		"thread-helper-ask-start": ask("start", 0, drive.HelperAsk{Text: task, Agent: "codex", Model: "default",
			Mode: "accept-edits"}),
		"thread-helper-ask-message":       ask("message", 2, drive.HelperAsk{Text: "Cover empty input too."}),
		"thread-helper-ask-list":          ask("list", 0, drive.HelperAsk{}),
		"thread-helper-ask-read":          ask("read", 2, drive.HelperAsk{}),
		"thread-helper-ask-stop":          ask("stop", 10, drive.HelperAsk{}),
		"thread-helper-claim":             NewHelperClaim(drive.HelperClaim{Thread: helperLead, Claim: helperClaim}),
		"thread-entry-prompt-from-helper": prompt(helperLead, 7, "Helper 2 finished.", drive.FromHelper),
		"thread-entry-prompt-from-lead":   prompt("7c2e4b90-1d3f-4a6b-8c5d-9e0f1a2b3c4d", 0, task, drive.FromLead),
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err := json.Unmarshal(got, &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(want, &b); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: message %s\nwant %s", name, got, want)
		}
	}
}

func TestParseCommandReadsHelpers(t *testing.T) {
	read := func(name string) Command {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return cmd
	}
	start := read("thread-start-helper")
	if start.Helper == nil || start.Helper.Lead != helperLead || start.Helper.Number < 1 || start.Ask != helperAsk || !start.Worktree {
		t.Errorf("start %+v helper %+v", start, start.Helper)
	}
	if first := read("thread-start-helpers"); !first.Helpers || first.Helper != nil || !first.Worktree {
		t.Errorf("a start that may have helpers %+v", first)
	}
	if plain := read("thread-start-worktree"); plain.Helpers {
		t.Errorf("a plain start has helpers %+v", plain)
	}
	if send := read("thread-send-from-lead"); send.Ask != helperAsk || send.Helpers {
		t.Errorf("send from the lead %+v", send)
	}
	if send := read("thread-send-helpers"); !send.Helpers || send.Ask != "" {
		t.Errorf("send with helpers %+v", send)
	}
	if turn := read("thread-watch-go-turn-helpers"); !turn.Go.Helpers {
		t.Errorf("watch turn %+v", turn.Go)
	}
	if yes := read("thread-helper-answer"); !yes.Answer.OK || yes.Answer.Ask != helperAsk || yes.Answer.Why != "" {
		t.Errorf("answer %+v", yes.Answer)
	}
	if no := read("thread-helper-answer-no"); no.Answer.OK || no.Answer.Why == "" {
		t.Errorf("refusal %+v", no.Answer)
	}
	if yes := read("thread-helper-go"); !yes.Wake.OK || yes.Wake.Claim != helperClaim || yes.Wake.Model == "" || yes.Wake.Mode == "" || yes.Wake.Rules != nil {
		t.Errorf("go %+v", yes.Wake)
	}
	if yes := read("thread-helper-go-rules"); yes.Wake.Rules == nil {
		t.Errorf("go with rules %+v", yes.Wake)
	}
	if no := read("thread-helper-go-no"); no.Wake.OK || no.Wake.Why == "" {
		t.Errorf("no go %+v", no.Wake)
	}
}

// Over the channel (decision 0113): a start nobody asked for is neither run nor confirmed; what a helper left before a
// restart is claimed once connected, and a yes gives the lead its turn. The log names threads only.
func TestHelpersTravelOverTheChannel(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	var log []string
	var mu sync.Mutex
	h.log = func(line string) { mu.Lock(); log = append(log, line); mu.Unlock() }
	dir := filepath.Join(h.home, ".mimamori", "threads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state := `{"path":"~/code/api","worktree":true,"next":0,"running":false,"started":true,"results":[{"number":1,"status":"done","task":"PRIVATE-TASK","branch":"mimamori/1c2d3e4f","reply":"PRIVATE-REPLY"}]}`
	if err := os.WriteFile(filepath.Join(dir, helperLead+".json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	conn := newFakeConn()
	start := `{"type":"thread-start","thread":"1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f","command":"` + commandID + `","path":"~/code/api","worktree":true,"prompt":"PRIVATE-TASK","model":"default","mode":"ask","helper":{"lead":"` + helperLead + `","number":2,"ask":"` + helperAsk + `"}}`
	h.next = func(int) (Conn, int, error) {
		go func() {
			conn.reads <- readResult{text: start}
			var claim HelperClaim
			h.waitFor(func() bool {
				for _, text := range conn.wrote() {
					if strings.HasPrefix(text, `{"type":"thread-helper-claim"`) {
						return json.Unmarshal([]byte(text), &claim) == nil
					}
				}
				return false
			})
			conn.reads <- readResult{text: `{"type":"thread-helper-go","thread":"` + helperLead + `","claim":"` + claim.Claim + `","ok":true,"model":"default","mode":"ask"}`}
			h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"thread-entry"`) == 2 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	wrote := strings.Join(conn.wrote(), "\n")
	if strings.Contains(wrote, `"thread":"1c2d3e4f`) || !strings.Contains(wrote, `"from":"helper"`) || !strings.Contains(wrote, "PRIVATE-REPLY") {
		t.Errorf("wrote %s", wrote)
	}
	if countPrefix(conn.wrote(), `{"type":"thread-helper-claim"`) != 1 {
		t.Error("claimed twice")
	}
	mu.Lock()
	defer mu.Unlock()
	if said := strings.Join(log, "\n"); strings.Contains(said, "PRIVATE") || strings.Contains(said, "code/api") {
		t.Errorf("log %s", said)
	}
}

// MIM-220, decision 0126: a helper's name leaves only for a server that has said it takes it, and only on a start.
func TestAHelperNameGoesOnlyToAServerThatTakesIt(t *testing.T) {
	start := drive.HelperAsk{Thread: helperLead, Ask: helperAsk, Action: "start", Text: "Write the tests.", Name: "Parser tests"}
	for name, c := range map[string]struct {
		ask   drive.HelperAsk
		names bool
		want  bool
	}{
		"a server that takes it":  {start, true, true},
		"an older server":         {start, false, false},
		"a message never has one": {drive.HelperAsk{Thread: helperLead, Ask: helperAsk, Action: "message", Helper: 1, Text: "x", Name: "n"}, true, false},
		"a start with no name":    {drive.HelperAsk{Thread: helperLead, Ask: helperAsk, Action: "start", Text: "x"}, true, false},
	} {
		raw, err := json.Marshal(NewHelperAsk(c.ask, c.names))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(raw), `"name"`); got != c.want {
			t.Errorf("%s: %s", name, raw)
		}
	}
}

func TestParseCommandReadsWhatTheServerTakes(t *testing.T) {
	for file, want := range map[string][2]bool{
		"agents-ask":                   {false, false},
		"agents-ask-helpers":           {true, false},
		"agents-ask-helper-names":      {false, true},
		"agents-ask-helpers-and-names": {true, true},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ParseCommand(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if cmd.AgentsHelpers != want[0] || cmd.AgentsHelperNames != want[1] {
			t.Errorf("%s: %+v", file, cmd)
		}
	}
	asked, err := os.ReadFile(filepath.Join(contract, "runner-commands", "agents-ask-model-versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cmd, err := ParseCommand(string(asked)); err != nil || !cmd.AgentsModelVersions {
		t.Errorf("model versions: %+v %v", cmd, err)
	}
	raw, err := os.ReadFile(filepath.Join(contract, "runner-commands-invalid", "agents-ask-helper-names-false.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCommand(string(raw)); err == nil {
		t.Error("a false flag was read")
	}
}
