package drive

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// The turns nobody typed a message for carry the notes too, the file that holds them is closed to others and goes however
// the turn ends, and only this turn's own tool offers one.

// noteFiles are what mima's folder of notes holds.
func (s *setup) noteFiles() (paths []string) {
	entries, _ := os.ReadDir(s.m.notesDir())
	for _, entry := range entries {
		paths = append(paths, filepath.Join(s.m.notesDir(), entry.Name()))
	}
	return paths
}

// gives checks that the turn whose prompt holds text was given the first notes.
func (s *setup) gives(what, text string) {
	s.t.Helper()
	all := s.noted()
	i := slices.IndexFunc(all, func(turn notedTurn) bool { return strings.Contains(turn.Prompt, text) })
	if i < 0 || all[i].Own != notes.Block(firstNotes) {
		s.t.Errorf("%s: its agent was given no notes", what)
	}
}

func TestTheNotesFileIsClosedAndGoesWithItsTurn(t *testing.T) {
	missing := func() (string, error) { return "", errors.New("not there") }
	for _, a := range noteAgents {
		filed := a.agent != AgentCodex && a.agent != AgentGrok
		lasts := map[bool]string{true: "stop", false: "sleep"}[a.agent == AgentPi]
		fails := map[string]string{AgentClaude: "fail", AgentCodex: "fail", AgentPi: "fail", AgentAntigravity: "crash", AgentOpenCode: "unasked"}[a.agent]
		t.Run(a.agent+" stopped", func(t *testing.T) {
			s := a.setup(t)
			s.startNoted(a.agent, a.model, lasts, firstNotes)
			s.until("the turn", func() bool { return len(s.noted()) == 1 })
			files := s.noteFiles()
			if (len(files) == 1) != filed {
				t.Fatalf("%d files while it runs", len(files))
			}
			if filed && runtime.GOOS != "windows" {
				file, _ := os.Stat(files[0])
				folder, _ := os.Stat(s.m.notesDir())
				if file.Mode().Perm() != 0o600 || folder.Mode().Perm() != 0o700 {
					t.Errorf("others may read it: %o in %o", file.Mode().Perm(), folder.Mode().Perm())
				}
			}
			s.m.Stop(id)
			if last := lastTurn(s.waitTurns(id, 1)); last.Status != StatusStopped {
				t.Errorf("the turn ended %s", last.Status)
			}
			s.quiet(id)
			if left := s.noteFiles(); len(left) != 0 {
				t.Errorf("%d files are left", len(left))
			}
		})
		if fails != "" {
			t.Run(a.agent+" failed", func(t *testing.T) {
				s := a.setup(t)
				s.startNoted(a.agent, a.model, fails, firstNotes)
				if last := lastTurn(s.waitTurns(id, 1)); last.Status != StatusFailed {
					t.Errorf("the turn ended %s", last.Status)
				}
				s.quiet(id)
				if left := s.noteFiles(); len(s.noted()) != 1 || len(left) != 0 {
					t.Errorf("%d turns, %d files are left", len(s.noted()), len(left))
				}
			})
		}
		t.Run(a.agent+" missing", func(t *testing.T) {
			s := a.setup(t)
			o := &s.m.opts
			o.Claude, o.Codex, o.Antigravity, o.OpenCode, o.Pi, o.Grok = missing, missing, missing, missing, missing, missing
			s.startNoted(a.agent, a.model, "reply", firstNotes)
			if last := lastTurn(s.waitTurns(id, 1)); last.Status != StatusFailed {
				t.Errorf("the turn ended %s", last.Status)
			}
			s.quiet(id)
			if left := s.noteFiles(); len(s.noted()) != 0 || len(left) != 0 {
				t.Errorf("%d turns, %d files are left", len(s.noted()), len(left))
			}
			if len(s.m.NotesRead()) != 0 {
				t.Error("the room was told of notes nobody read")
			}
		})
	}
}

func TestAWatchTurnIsGivenTheNotes(t *testing.T) {
	w := newWatch(t, failed)
	w.claim("turn", "checks")
	w.m.Allow(id, WatchGo{Watch: watchID, Step: "turn", OK: true, Text: "edit the failing checks", Model: "default", Mode: "accept-all", Notes: firstNotes})
	w.waitTurns(id, 2)
	w.quiet(id)
	w.gives("the watch", "edit the failing checks")
}

func TestAResumeIsGivenTheNotes(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(time.Minute))
	s.askedFor(orderID)
	s.m.AllowResume(id, ResumeGo{Order: orderID, OK: true, Text: "slow go", Model: "default", Mode: "ask", Notes: firstNotes})
	s.waitTurns(id, 2)
	s.gives("the resume", "slow go")
}

// Its name is short: see led.
func TestHelpersNotes(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	done := l.call(key, HelperCall{Action: "start", Agent: AgentClaude, Text: "reply helper", Mode: "accept-all"})
	if !l.m.At("").Noting(Noted{Notes: firstNotes}).StartHelper(otherID, "~/code/api", HelperOf{id, 1}, l.asked().Ask, AgentClaude, "reply helper", "default", "accept-all") {
		t.Fatal("the start was not taken")
	}
	reply(t, done)
	l.waitTurns(otherID, 1)
	l.gives("a helper", "reply helper")
	l.until("its result", func() bool { return len(l.state(id).Results) == 1 })
	l.done()
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("%d claims", len(claims))
	}
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all", Notes: firstNotes})
	l.waitTurns(id, 3)
	l.gives("its results", "1 helper")
	l.quiet(id)
}

// A tool named offer_note on another server is no offer: it asks, or has no yes of its own, as any tool.
func TestAnotherServersOfferIsAnyTool(t *testing.T) {
	t.Run(AgentClaude, func(t *testing.T) {
		s := newSetup(t)
		s.startOffering(AgentClaude, "default", "offers-alike", "ask")
		s.alike(3)
	})
	t.Run(AgentAntigravity, func(t *testing.T) {
		s := newAgySetup(t)
		s.startOffering(AgentAntigravity, "gemini-4-hydrogen-high", "offers-alike", "accept-edits")
		s.alike(2)
	})
	t.Run(AgentCodex, func(t *testing.T) {
		s := newCodexSetup(t)
		s.startOffering(AgentCodex, "gpt-6.2-sol", "offers-alike", "ask")
		entries := s.waitTurns(id, 1)
		raw, _ := json.Marshal(entries)
		if n := strings.Count(string(raw), `{\"action\":\"decline\"}`); n != 2 {
			t.Errorf("%d of 2 requests were declined", n)
		}
		// The yes stands on this turn's server alone, for this tool alone.
		for _, line := range s.told() {
			if line.Method != "thread/start" {
				continue
			}
			var v struct {
				Config map[string]json.RawMessage `json:"config"`
			}
			_ = json.Unmarshal(line.Params, &v)
			for name, server := range v.Config {
				if !strings.HasPrefix(name, "mcp_servers") {
					continue
				}
				var given struct {
					Mode    string   `json:"default_tools_approval_mode"`
					Enabled []string `json:"enabled_tools"`
					Tools   map[string]struct {
						Mode string `json:"approval_mode"`
					} `json:"tools"`
				}
				_ = json.Unmarshal(server, &given)
				if name != "mcp_servers."+ourServer.FindString(name) || given.Mode != "" || !slices.Equal(given.Enabled, []string{notes.Tool}) ||
					len(given.Tools) != 1 || given.Tools[notes.Tool].Mode != "approve" {
					t.Error("Codex is told to say yes to something else")
				}
			}
			return
		}
		t.Error("no thread was started")
	})
	t.Run(AgentOpenCode, func(t *testing.T) {
		s := newOpenCodeSetup(t)
		s.startOffering(AgentOpenCode, "openai/gpt-6-luna", "reply", "ask")
		s.waitTurns(id, 1)
		_, _, _, content, gate := s.sentEnv()
		var server string
		for _, line := range s.told() {
			if line.Method == "session/new" {
				server = ourServer.FindString(string(line.Params))
			}
		}
		rules := flattenPermission(content.Agent[content.DefaultAgent].Permission)
		if server == "" || rules.decide(server+"_offer_note", "*") != "allow" {
			t.Error("the tool isn't let through")
		}
		for _, name := range []string{"irko_offer_note", "offer_note", server + "x_offer_note", server + "_offer_note_too"} {
			if rules.decide(name, "*") == "allow" {
				t.Errorf("%s goes ahead", strings.ReplaceAll(name, server, "<ours>"))
			}
			for _, mode := range []string{"plan", "ask", "accept-edits"} {
				if !gateRefusesWith(t, []string{server + "_offer_note"}, mode, t.TempDir(), name, nil) {
					t.Errorf("%s: the plugin lets %s through", mode, strings.ReplaceAll(name, server, "<ours>"))
				}
			}
		}
		if helpers, _ := gate["helpers"].([]any); len(helpers) != 1 || helpers[0] != server+"_offer_note" {
			t.Error("the plugin lets another tool through")
		}
	})
}

// alike answers no to n requests, each shown to the member, and checks that none went ahead.
func (s *setup) alike(n int) {
	s.t.Helper()
	for i := 1; i <= n; i++ {
		var asked []Entry
		s.until("a question to the member", func() bool {
			asked = slices.DeleteFunc(slices.Clone(s.entries(id)), func(e Entry) bool { return e.Kind != KindApproval })
			return len(asked) == i || len(s.turnsOf()) > 0
		})
		if len(asked) != i {
			s.t.Fatalf("%d of %d requests were shown", len(asked), n)
		}
		s.m.Answer(id, asked[i-1].ID, false, false)
	}
	raw, _ := json.Marshal(s.waitTurns(id, 1))
	if strings.Contains(string(raw), "It went ahead.") {
		s.t.Error("one went ahead")
	}
}

func (s *setup) turnsOf() []Entry {
	return slices.DeleteFunc(slices.Clone(s.entries(id)), func(e Entry) bool { return e.Kind != KindTurn })
}
