package drive

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A helper's commit is made with nobody clicking: a hook, which its agent may have written, never runs on it, nor when
// its folder is made.
func TestHelperNoHooks(t *testing.T) {
	l := newLed(t)
	hooks := filepath.Join(l.folder, ".husky")
	l.git(l.folder, "config", "core.hooksPath", ".husky")
	ran := filepath.ToSlash(filepath.Join(l.home, "code", "hook-ran"))
	names := []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "post-index-change", "post-checkout", "reference-transaction"}
	if err := os.MkdirAll(filepath.Join(l.tree(id), ".husky"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{hooks, filepath.Join(l.tree(id), ".husky")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			script := "#!/bin/sh\necho " + name + " >>'" + ran + "'\n"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The hooks work: the lead's own commit runs them, and brings them to the helper's folder.
	l.git(l.tree(id), "add", "-A")
	l.git(l.tree(id), "commit", "-q", "-m", "hooks")
	if raw, err := os.ReadFile(ran); err != nil || !strings.Contains(string(raw), "post-commit") {
		t.Fatalf("the hooks of the test don't run: %s %v", raw, err)
	}
	key := l.works("accept-all")
	if err := os.Remove(ran); err != nil {
		t.Fatal(err)
	}
	l.starts(key, otherID, 1, "claude-code", "edit the parser", "accept-all")
	l.waitTurns(otherID, 1)
	l.until("the helper to be idle", func() bool { return !l.busy(otherID) })
	if raw, err := os.ReadFile(ran); err == nil {
		t.Errorf("ran %q", raw)
	}
	if subject := l.git(l.tree(otherID), "log", "-1", "--format=%s"); subject != "Helper 1: edit the parser" {
		t.Errorf("commit %q", subject)
	}
	if left, _ := filepath.Glob(filepath.Join(l.m.helpersDir(), "no-hooks-*")); len(left) != 0 {
		t.Errorf("left %q", left)
	}
	l.m.Stop(id)
}

// The server's name lasts one turn, as its key: nothing on the machine says the next one.
func TestAServerNamePerTurn(t *testing.T) {
	l := newLed(t)
	var names []string
	for i := range 2 {
		l.works("accept-all")
		var calls []invocation
		l.until("the agent to say its call", func() bool { calls = l.calls(); return len(calls) == i+2 })
		l.done()
		names = append(names, ourServer.FindString(strings.Join(calls[len(calls)-1].Args, " ")))
	}
	if names[0] == "" || names[0] == names[1] {
		t.Errorf("names %q", names)
	}
	if _, err := os.Stat(filepath.Join(l.home, ".mimamori", "helpers-name")); err == nil {
		t.Error("a name is kept on the machine")
	}
}

// What a turn could not tell its agent waits: refused by the team's rules, or its daemon dead before the prompt.
func TestResultsWaitForThePrompt(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "reply", "accept-all")
	l.waitTurns(otherID, 1)
	l.until("a result", func() bool { return len(l.state(id).Results) == 1 })
	l.done()

	turns := len(l.waitTurns(id, 1))
	l.m.Wake(id, HelperGo{Claim: l.claims()[0].Claim, OK: true, Model: "default", Mode: "accept-all", Rules: &Rules{Mode: "ask"}})
	l.until("the refusal", func() bool { return len(l.waitTurns(id, 1)) > turns && !l.busy(id) })
	if st := l.state(id); len(st.Results) != 1 {
		t.Fatalf("results %+v", st.Results)
	}
	// Not again by itself: it would end the same way.
	l.later(time.Hour)
	if got := l.claims(); len(got) != 0 {
		t.Fatalf("claims %+v", got)
	}
	l.m.At("").Under(&Rules{Mode: "accept-all"}).SendOnce("", id, "slow", "default", "accept-all")
	l.until("the owner's turn", func() bool { return !l.busy(id) })
	got := l.claims()
	if len(got) != 1 {
		t.Fatalf("claims %+v once the owner wrote", got)
	}

	// The turn is being set up: what is on disk still holds the result.
	reached, on := make(chan bool, 1), make(chan bool)
	l.m.opts.Claude = func() (string, error) { reached <- true; <-on; return "", errors.New("not there") }
	l.m.Wake(id, HelperGo{Claim: got[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	<-reached
	saved, err := os.ReadFile(l.m.statePath(id))
	close(on)
	if err != nil || !strings.Contains(string(saved), `"results":[{`) {
		t.Errorf("not kept: %s %v", saved, err)
	}
	l.until("idle", func() bool { return !l.busy(id) })
	if st := l.state(id); len(st.Results) != 1 || !st.Held {
		t.Errorf("state %+v", st)
	}
}

// Stopped by its lead, then written to before its process ended: that next turn is no longer the one stopped.
func TestQuietEndsWithTheStop(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	l.starts(key, otherID, 1, "claude-code", "sleep", "accept-all")
	l.until("the helper's agent", func() bool {
		l.m.mu.Lock()
		defer l.m.mu.Unlock()
		return l.m.threads[otherID].cmd != nil
	})
	done := l.call(key, HelperCall{Action: "stop", Helper: 1})
	a := l.asked()
	l.m.AnswerHelper(id, HelperAnswer{Ask: a.Ask, OK: true})
	// Before the process is over, or just after: the message waits in the queue in the first case.
	l.m.mu.Lock()
	h := l.m.threads[otherID]
	queued := h.busy && h.stopping
	if queued {
		h.queue = append(h.queue, message{text: "reply", model: "default", mode: "accept-all"})
	}
	l.m.mu.Unlock()
	if !queued {
		t.Skip("the process ended first")
	}
	reply(t, done)
	l.waitTurns(otherID, 2)
	l.until("the result of the owner's turn", func() bool { return len(l.state(id).Results) == 1 })
	if r := l.state(id).Results[0]; r.Status != StatusDone {
		t.Errorf("result %+v", r)
	}
	l.m.Stop(id)
}

// The watch pushes what the owner's turn left, and never what a turn on helpers' results did by itself.
func TestWatchHelperTurn(t *testing.T) {
	w := newWatch(t, passed)
	l := &led{w.setup}
	result := func() {
		w.m.mu.Lock()
		defer w.m.mu.Unlock()
		w.m.threads[id].state.Results = []helperResult{{Number: 1, Status: StatusDone, Branch: "b", Task: "t", Reply: "r"}}
	}
	pushed := func() string { return strings.TrimSpace(w.output(w.remote, "rev-parse", w.branch)) }
	w.quietLook()
	result()
	claims := l.claims()
	if len(claims) != 1 {
		t.Fatalf("claims %+v", claims)
	}
	before, was := w.turns(), pushed()
	l.m.Wake(id, HelperGo{Claim: claims[0].Claim, OK: true, Model: "default", Mode: "accept-all"})
	w.waitTurns(id, before+1)
	w.quiet(id)
	if raw, err := os.ReadFile(filepath.Join(w.dir(), "merged.txt")); err != nil {
		t.Fatalf("the turn did nothing: %s %v", raw, err)
	}
	w.quietLook()
	if pushed() != was {
		t.Fatal("a turn on helpers' results was pushed")
	}

	// The owner's next turn that ends well is, with what that one left; and the results wait until it is.
	w.m.Send(id, "edit", "default", "accept-all")
	w.waitTurns(id, before+2)
	w.quiet(id)
	result()
	if got := l.claims(); len(got) != 0 {
		t.Fatalf("claims %+v while a push is owed", got)
	}
	w.claim("push", "")
	if got := w.push(); got.Failure != nil {
		t.Fatalf("push %+v", got)
	}
	if files := w.output(w.remote, "ls-tree", "--name-only", w.branch); !strings.Contains(files, "merged.txt") {
		t.Errorf("pushed %q", files)
	}
	if got := l.claims(); len(got) != 1 {
		t.Errorf("claims %+v once it is pushed", got)
	}
}

// The rules a watch's turn comes with don't lift the limit a helper has from its running lead.
func TestWatchKeepsLeadLimit(t *testing.T) {
	l := newLed(t)
	key := l.works("ask")
	l.starts(key, otherID, 1, "claude-code", "reply", "ask")
	l.waitTurns(otherID, 1)
	l.until("the helper to be idle", func() bool { return !l.busy(otherID) })
	l.m.mu.Lock()
	h := l.m.threads[otherID]
	h.state.Watch, h.claim = &watchState{ID: watchID, Branch: "b", Until: l.m.opts.Now().Add(time.Hour).UnixMilli()}, &claimed{step: stepTurnClaim}
	l.m.mu.Unlock()
	l.m.Allow(otherID, WatchGo{Watch: watchID, Step: "turn", OK: true, Text: "edit", Model: "default", Mode: "accept-all"})
	mode := ""
	for _, e := range l.waitTurns(otherID, 2) {
		if e.Kind == KindPrompt {
			mode = e.Mode
		}
	}
	if mode != "ask" {
		t.Errorf("ran in %q, its lead in ask", mode)
	}
	l.m.Stop(id)
}

// Antigravity keeps a folder per server name: a turn's goes with it, even when the daemon died first, and no other.
func TestAgyFoldersGo(t *testing.T) {
	l := &led{newAgySetup(t)}
	cache := filepath.Join(l.home, ".gemini", "antigravity-cli", "mcp")
	make := func(name string) string {
		dir := filepath.Join(cache, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "start_helper.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	theirs, others := make("irko"), make("mimamori_0a1b2c3d")
	died := make("mimamori_11111111")
	if err := os.MkdirAll(l.m.helpersDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.m.helpersDir(), "mimamori_11111111"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.turnWithTools(AgentAntigravity, "default", "ask-mcp", "accept-edits")
	asked := l.waitEntry(KindApproval, 1)
	told, _ := os.ReadFile(l.record)
	mine := make(ourServer.FindString(string(told)))
	for i := range 4 {
		if i > 0 {
			asked = l.waitEntry(KindApproval, i+1)
		}
		l.m.Answer(id, asked.ID, true, false)
	}
	l.waitTurns(id, 2)
	l.until("idle", func() bool { return !l.busy(id) })
	for dir, stays := range map[string]bool{theirs: true, others: true, died: false, mine: false} {
		if isDir(dir) != stays {
			t.Errorf("%s: there %v, want %v", filepath.Base(dir), !stays, stays)
		}
	}
	if left, _ := os.ReadDir(l.m.helpersDir()); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// OpenCode's gate knows the five tools by their whole names, and refuses their like, which nobody could be asked about.
func TestOpenCodeGateNames(t *testing.T) {
	s := &toolServer{name: "mimamori_0a1b2c3d", list: helperTools}
	for _, mode := range []string{"plan", "ask", "accept-edits"} {
		for tool, want := range map[string]bool{"mimamori_0a1b2c3d_start_helper": false, "mimamori_0a1b2c3d_stop_helper": false,
			"mimamori_0a1b2c3d_delete_all": true, "mimamori_0a1b2c3d_x_start_helper": true, "irko_start_helper": true} {
			if got := gateRefusesWith(t, s.openCodeTools(), mode, t.TempDir(), tool, map[string]any{}); got != want {
				t.Errorf("%s in %s: refused %v", tool, mode, got)
			}
		}
	}
}

// An error of the system names paths, and none is logged.
func TestNoPathInTheLog(t *testing.T) {
	l := newLed(t)
	var lines []string
	l.m.opts.Log = func(format string, args ...any) {
		raw, _ := json.Marshal(args)
		lines = append(lines, format+string(raw))
	}
	if err := os.WriteFile(l.m.helpersDir(), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(l.home, ".mimamori", "helpers.sock", "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	l.m.mu.Lock()
	th := l.m.threads[id]
	l.m.mu.Unlock()
	if tools := l.m.giveTools(th, message{helpers: true}); tools != nil {
		t.Fatal("tools without a socket")
	}
	said := strings.Join(lines, "\n")
	if !strings.Contains(said, "no tools") || strings.Contains(said, "helpers.sock") || strings.Contains(said, ".mimamori") {
		t.Errorf("logged %s", said)
	}
}
