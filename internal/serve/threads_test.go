package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const threadID = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90"

// Ironclad rule 5: each thread entry the daemon sends is byte for byte the fixture packages/protocol checks.
func TestThreadEntriesMatchTheContract(t *testing.T) {
	failure := "claude exited with status 1"
	reason := "The release needs the person's go-ahead."
	for name, n := range map[string]drive.Numbered{
		"prompt": {Seq: 0, Entry: drive.Entry{Kind: "prompt", At: "2026-12-16T14:02:00.000Z", Text: "Fix the flaky login test", Model: "sonnet", Mode: "accept-all"}},
		"prompt-files": {Seq: 0, Entry: drive.Entry{Kind: "prompt", At: "2026-12-16T14:02:00.000Z", Model: "sonnet", Mode: "plan", Attached: []drive.File{
			{ID: "3f1c9a52-6d1e-4b7a-8c20-5e9d4a7b1c36", Name: "server.log", Size: 2048}, {ID: "c81d4e2e-bcf2-4e1a-9d3b-2b7f0a6c5d18", Name: "Relevé (mai).csv", Size: 0}}}},
		"prompt-images": {Seq: 0, Entry: drive.Entry{Kind: "prompt", At: "2026-12-16T14:02:00.000Z", Model: "sonnet", Mode: "plan", Images: []drive.Image{
			{ID: "3f1c9a52-6d1e-4b7a-8c20-5e9d4a7b1c36", Type: "image/png"}, {ID: "c81d4e2e-bcf2-4e1a-9d3b-2b7f0a6c5d18", Type: "image/jpeg"}}}},
		"tool":        {Seq: 1, Entry: drive.Entry{Kind: "tool", At: "2026-12-16T14:02:03.000Z", ID: "toolu_01", Name: "Bash", Summary: "pnpm test --filter auth", Input: `{"command":"pnpm test --filter auth"}`}},
		"tool-result": {Seq: 2, Entry: drive.Entry{Kind: "tool-result", At: "2026-12-16T14:02:09.000Z", ID: "toolu_01", Output: "Tests  12 passed (12)"}},
		"text":        {Seq: 3, Entry: drive.Entry{Kind: "text", At: "2026-12-16T14:02:12.000Z", Text: "The test passes now.", Model: "claude-sonnet-5-5"}},
		"approval": {Seq: 2, Entry: drive.Entry{Kind: "approval", At: "2026-12-16T14:02:03.000Z", ID: "82eae301-6c29-4b42-9faf-b7b2d248aa4e", Name: "Bash",
			Request: "gh pr create --head dev --base main", Reason: &reason}},
		"approval-answer": {Seq: 3, Entry: drive.Entry{Kind: "approval-answer", At: "2026-12-16T14:03:00.000Z", ID: "82eae301-6c29-4b42-9faf-b7b2d248aa4e", Answer: "approved"}},
		"approval-always": {Seq: 2, Entry: drive.Entry{Kind: "approval", At: "2026-12-16T14:02:03.000Z", ID: "82eae301-6c29-4b42-9faf-b7b2d248aa4e", Name: "Bash",
			Request: "pnpm test --filter auth", Always: "pnpm test"}},
		"question": {Seq: 5, Entry: drive.Entry{Kind: "question", At: "2026-12-16T14:02:06.000Z", ID: "5d1f7a52-9f0e-4a3e-8f8e-2f1c6b7a9d10",
			Questions: []drive.Question{{Question: "Which pages should the audit cover first?", Options: []drive.Option{
				{Label: "Settings and billing", Description: "Most used by team admins"}, {Label: "Everything under /app"}}}}}},
		"question-answer": {Seq: 6, Entry: drive.Entry{Kind: "question-answer", At: "2026-12-16T14:02:07.000Z", ID: "5d1f7a52-9f0e-4a3e-8f8e-2f1c6b7a9d10",
			Answers: []string{"Settings and billing"}}},
		"plan": {Seq: 3, Entry: drive.Entry{Kind: "plan", At: "2026-12-16T14:02:03.000Z", Text: "# Add goodbye.txt\n\n1. Create the file."}},
		"turn": {Seq: 4, Entry: drive.Entry{Kind: "turn", At: "2026-12-16T14:02:13.000Z", Status: "failed", Error: &failure}},
	} {
		n.Thread = threadID
		got, err := json.Marshal(NewThreadEntry(n))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", "thread-entry-"+name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, raw); err != nil {
			t.Fatal(err)
		}
		if string(got) != want.String() {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want.String())
		}
	}
	done, err := json.Marshal(NewThreadEntry(drive.Numbered{Thread: threadID, Entry: drive.Entry{Kind: "turn", At: "x", Status: "done"}}))
	if err != nil || !strings.Contains(string(done), `"error":null`) {
		t.Errorf("a turn that did not fail has a null error: %s", done)
	}
}

func TestParseThreadCommands(t *testing.T) {
	cmd, err := ParseCommand(`{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","worktree":true,"prompt":"Go","model":"opus","mode":"accept-all"}`)
	if err != nil || !reflect.DeepEqual(cmd, Command{Type: "thread-start", Agent: "claude-code", Thread: threadID, Path: "~/code/api", Worktree: true, Text: "Go", Model: "opus", Mode: "accept-all"}) {
		t.Errorf("start %+v %v", cmd, err)
	}
	cmd, err = ParseCommand(`{"type":"thread-ack","thread":"` + threadID + `","seq":7}`)
	if err != nil || cmd.Seq != 7 || cmd.Thread != threadID {
		t.Errorf("ack %+v %v", cmd, err)
	}
	cmd, err = ParseCommand(`{"type":"thread-answer","thread":"` + threadID + `","approval":"req-1","approve":true}`)
	if err != nil || !reflect.DeepEqual(cmd, Command{Type: "thread-answer", Thread: threadID, Approval: "req-1", Approve: true}) {
		t.Errorf("answer %+v %v", cmd, err)
	}
	for _, bad := range []string{
		`{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","prompt":"Go","model":"opus","mode":"plan"}`,
		`{"type":"thread-ack","thread":"` + threadID + `"}`,
		`{"type":"thread-ack","thread":"` + threadID + `","seq":100001}`,
		`{"type":"thread-stop","thread":"` + strings.ToUpper("x") + `"}`,
		`{"type":"thread-send","thread":"` + threadID + `","text":"` + strings.Repeat("a", 100_001) + `","model":"default","mode":"plan"}`,
		`{"type":"thread-stop","thread":"` + threadID + `","extra":1}`,
	} {
		if _, err := ParseCommand(bad); err == nil {
			t.Errorf("accepted %.120s", bad)
		}
	}
}

const commandID = "6f0f3f0c-58a4-4c39-9d0e-0c8f6d0a4b17"

// Ironclad rule 5: the confirmation is the fixture packages/protocol checks, and holds two ids only.
func TestThreadConfirmMatchesTheContract(t *testing.T) {
	cmd, err := ParseCommand(`{"type":"thread-stop","thread":"` + threadID + `","command":"` + commandID + `"}`)
	if err != nil || cmd.ID != commandID {
		t.Fatalf("stop %+v %v", cmd, err)
	}
	got, _ := json.Marshal(NewThreadConfirm(cmd))
	raw, err := os.ReadFile(filepath.Join(contract, "runner", "thread-confirm.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, raw); err != nil || string(got) != want.String() {
		t.Errorf("got %s\nwant %s", got, want.String())
	}
}

// A command is confirmed once taken; sent again after a reconnect, its confirmation lost, it is confirmed and runs
// nothing (decision 0086). One without an id, from an older server, is not confirmed.
func TestACommandIsConfirmedAndRunsOnce(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 2
	send := `{"type":"thread-send","thread":"` + threadID + `","command":"` + commandID + `","text":"Go on","model":"default","mode":"plan"}`
	plain := `{"type":"thread-mode","thread":"` + threadID + `","mode":"plan"}`
	confirmed := `{"type":"thread-confirm","thread":"` + threadID + `","command":"` + commandID + `"}`
	first, second := newFakeConn(), newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		conn := map[int]*fakeConn{1: first, 2: second}[n]
		if conn == nil {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: plain}
			conn.reads <- readResult{text: send}
			h.waitFor(func() bool {
				return countPrefix(conn.wrote(), confirmed) == 1 && countPrefix(conn.wrote(), `{"type":"thread-entry"`) >= 2
			})
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*fakeConn{first, second} {
		if n := countPrefix(conn.wrote(), `{"type":"thread-confirm"`); n != 1 {
			t.Errorf("%d confirmations", n)
		}
		if n := countPrefix(conn.wrote(), `{"type":"thread-entry"`); n != 2 {
			t.Errorf("%d entries: the message ran again", n)
		}
	}
}

// A thread started over the channel sends its entries while connected; entries not acked go again after the next
// hello, and an ack drops them.
func TestThreadEntriesTravelAndResendAfterHello(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 2
	first, second := newFakeConn(), newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		switch n {
		case 1:
			go func() {
				first.reads <- readResult{text: `{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","worktree":false,"prompt":"Fix it","model":"default","mode":"plan"}`}
				h.waitFor(func() bool { return countPrefix(first.wrote(), `{"type":"thread-entry"`) == 2 })
				first.reads <- readResult{text: `{"type":"thread-ack","thread":"` + threadID + `","seq":0}`}
				h.waitFor(func() bool {
					raw, _ := os.ReadFile(filepath.Join(h.home, ".mimamori", "threads", threadID+".journal"))
					return strings.Count(string(raw), "\n") == 1
				})
				first.reads <- readResult{err: errors.New("network gone")}
			}()
			return first, 0, nil
		case 2:
			go func() {
				h.waitFor(func() bool { return countPrefix(second.wrote(), `{"type":"thread-entry"`) == 1 })
				second.reads <- readResult{err: errors.New("network gone")}
			}()
			return second, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	var entries []ThreadEntry
	for _, text := range first.wrote() {
		var e ThreadEntry
		if strings.HasPrefix(text, `{"type":"thread-entry"`) && json.Unmarshal([]byte(text), &e) == nil {
			entries = append(entries, e)
		}
	}
	if len(entries) != 2 || entries[0].Seq != 0 || entries[0].Entry.Kind != "prompt" || entries[1].Entry.Kind != "turn" {
		t.Fatalf("entries %+v", entries)
	}
	if entries[1].Entry.Error == nil || *entries[1].Entry.Error != "This project's folder is not linked on this machine" {
		t.Errorf("turn %+v", entries[1].Entry)
	}
	resent := second.wrote()
	if !strings.HasPrefix(resent[0], `{"type":"hello"`) {
		t.Errorf("hello first, got %q", resent)
	}
	for _, text := range resent {
		if strings.HasPrefix(text, `{"type":"thread-entry"`) && !strings.Contains(text, `"seq":1,`) {
			t.Errorf("an acked entry went again: %s", text)
		}
	}
}

// Ironclad rule 5: a thread's changes are the fixtures packages/protocol checks.
func TestThreadChangesMatchTheContract(t *testing.T) {
	text := func(s string) *string { return &s }
	for name, r := range map[string]drive.Report{
		"thread-changes": {Rev: 3, Changes: drive.Changes{At: "2026-12-20T14:02:13.000Z", Place: "worktree", Branch: text("mimamori/0b9d6c1e"),
			Base: text("dev"), Into: []string{"dev", "main"}, Pulls: true, Added: 3, Removed: 2, Masked: true, Files: []drive.ChangedFile{
				{Path: "src/login.ts", State: "modified", Added: 2, Removed: 1, Patch: text("@@ -1,2 +1,3 @@\n import x\n-old()\n+await old()\n+done()\n")},
				{Path: "src/new.ts", From: text("src/old.ts"), State: "renamed", Patch: text("")},
				{Path: ".env", State: "modified", Added: 1, Removed: 1, Omitted: text("secret")}}}},
		"thread-changes-none": {Rev: 1, Changes: drive.Changes{At: "2026-12-20T14:02:13.000Z", Place: "folder", Into: []string{},
			Files: []drive.ChangedFile{}, Reason: text("no-git")}},
		"thread-changes-nostart": {Rev: 4, Changes: drive.Changes{At: "2026-12-20T14:02:13.000Z", Place: "worktree", Branch: text("mimamori/0b9d6c1e"),
			Into: []string{"dev", "main"}, Pulls: true, Files: []drive.ChangedFile{}, Reason: text("no-start")}},
		"thread-changes-unsure": {Rev: 2, Changes: drive.Changes{At: "2026-12-20T14:02:13.000Z", Place: "worktree", Branch: text("mimamori/0b9d6c1e"),
			Base: text("dev"), Into: []string{"dev"}, Added: 1, Removed: 1, Unsure: true, Files: []drive.ChangedFile{
				{Path: "src/login.ts", State: "modified", Added: 1, Removed: 1, Patch: text("@@ -1 +1 @@\n-old()\n+await old()\n")}}}},
	} {
		r.Thread = threadID
		got, _ := json.Marshal(NewThreadChanges(r))
		want, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

func TestParseChangesCommands(t *testing.T) {
	for text, want := range map[string]Command{
		`{"type":"thread-changes-ack","thread":"` + threadID + `","rev":3}`: {Type: "thread-changes-ack", Thread: threadID, Rev: 3},
		`{"type":"thread-changes-ack","thread":"` + threadID + `","rev":3,"unsure":true}`: {Type: "thread-changes-ack", Thread: threadID, Rev: 3,
			Unsure: true},
		`{"type":"thread-changes-ack","thread":"` + threadID + `","rev":3,"start":true}`: {Type: "thread-changes-ack", Thread: threadID, Rev: 3,
			Start: true},
		`{"type":"thread-look","thread":"` + threadID + `"}`:             {Type: "thread-look", Thread: threadID},
		`{"type":"thread-rest","thread":"` + threadID + `","gone":true}`: {Type: "thread-rest", Thread: threadID, Gone: true},
	} {
		if cmd, err := ParseCommand(text); err != nil || !reflect.DeepEqual(cmd, want) {
			t.Errorf("%s: %+v %v", text, cmd, err)
		}
	}
}

// A thread's changes go over the channel once made, and again after the next hello until the room acks them.
func TestChangesTravelAndResendAfterHello(t *testing.T) {
	h := newHarness(t, "mimr_one")
	if err := os.MkdirAll(filepath.Join(h.home, "code", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveLinks(h.home, []Link{{Project: "p1", Path: "~/code/api"}}); err != nil {
		t.Fatal(err)
	}
	h.stopAfter = 3
	const prefix = `{"type":"thread-changes"`
	conns := []*fakeConn{newFakeConn(), newFakeConn(), newFakeConn()}
	h.next = func(n int) (Conn, int, error) {
		if n > len(conns) {
			return nil, 0, errors.New("down")
		}
		conn := conns[n-1]
		go func() {
			switch n {
			case 1:
				conn.reads <- readResult{text: `{"type":"thread-start","thread":"` + threadID + `","path":"~/code/api","worktree":false,"prompt":"Go","model":"default","mode":"plan"}`}
				h.waitFor(func() bool { return countPrefix(conn.wrote(), prefix) == 1 })
			case 2:
				h.waitFor(func() bool { return countPrefix(conn.wrote(), prefix) == 1 })
				conn.reads <- readResult{text: `{"type":"thread-changes-ack","thread":"` + threadID + `","rev":1}`}
				h.waitFor(func() bool {
					raw, _ := os.ReadFile(filepath.Join(h.home, ".mimamori", "threads", threadID+".json"))
					return len(raw) > 0 && !strings.Contains(string(raw), `"due":true`)
				})
			case 3:
				h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 1 })
			}
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if n := countPrefix(conns[2].wrote(), prefix); n != 0 {
		t.Errorf("acked, and sent %d times again", n)
	}
}

// Ironclad rule 5: where a ship stands is the fixtures packages/protocol checks.
func TestThreadShipStateMatchesTheContract(t *testing.T) {
	text := func(s string) *string { return &s }
	order := &drive.ShipOrder{Message: "Fix the flaky login test\n\nsignIn() returned too early.", Title: "Fix the flaky login test", Into: "dev"}
	pull := drive.ShipPull{Number: 231, Title: "Fix the flaky login test", URL: "https://github.com/acme/api/pull/231", State: "open", Checks: "running", Into: "dev"}
	merged := pull
	merged.State, merged.Checks = "merged", "none"
	head := "a41f9c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b"
	ready := pull
	ready.Checks, ready.Head, ready.Queue, ready.Methods = "passed", head, true, []string{"squash", "merge"}
	for name, s := range map[string]drive.Ship{
		"thread-ship-state": {Step: "done", Commit: text("a41f9c2"), Pushed: text("a41f9c2"), Order: order, Pull: &pull},
		"thread-ship-state-failed": {Step: "push", Commit: text("a41f9c2"), Order: order, Unshipped: true,
			Failure: &drive.ShipFailure{Code: "push-rejected", Detail: " ! [rejected] HEAD -> mimamori/0b9d6c1e (fetch first)"}},
		"thread-ship-state-found": {Step: "done", Pull: &merged},
		"thread-ship-state-merge": {Step: "done", Commit: text("a41f9c2"), Pushed: text("a41f9c2"), Pull: &ready,
			Merge: &drive.ShipMerge{MergeOrder: drive.MergeOrder{Number: 231, Head: head, Into: "dev", Method: "squash"},
				Failure: &drive.ShipFailure{Code: "failed", Detail: "GraphQL: Pull request is not mergeable"}}},
	} {
		got, _ := json.Marshal(NewThreadShipState(drive.ShipReport{Thread: threadID, Rev: 4, Ship: s}))
		want, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

// That files were left out of a comparison waits for the server's word (MIM-217): an older server refuses the field. The
// reports that went without it go again once it is said.
func TestUnsureWaitsForTheServer(t *testing.T) {
	g := &unsureGate{}
	r := drive.Report{Thread: threadID, Rev: 1, Changes: drive.Changes{Unsure: true}}
	if got := g.out(r); got.Changes.Unsure {
		t.Error("sent before the server took it")
	}
	sent, _ := json.Marshal(NewThreadChanges(g.out(r)))
	if strings.Contains(string(sent), "unsure") {
		t.Errorf("sent %s", sent)
	}
	other := drive.Report{Thread: "1c2d3e4f-0000-4000-8000-000000000000", Rev: 4}
	g.out(other)
	if again := g.tell(); !slices.Equal(again, []string{threadID}) {
		t.Errorf("again %q", again)
	}
	if got := g.out(r); !got.Changes.Unsure {
		t.Error("held back once the server took it")
	}
	if again := g.tell(); len(again) > 0 {
		t.Errorf("again %q", again)
	}
}

// That the start of a thread's changes can't be told waits for the server's word too: an older server refuses the reason.
// It reads "failed" until then, and the report goes again once the server says it takes it.
func TestNoStartWaitsForTheServer(t *testing.T) {
	g := &unsureGate{}
	no := "no-start"
	r := drive.Report{Thread: threadID, Rev: 1, Changes: drive.Changes{Reason: &no}}
	if got := g.out(r); got.Changes.Reason == nil || *got.Changes.Reason != "failed" {
		t.Errorf("sent %v before the server took it", got.Changes.Reason)
	}
	if no != "no-start" {
		t.Error("the thread's own report was changed")
	}
	// Unsure alone doesn't tell it.
	g.tell()
	if got := g.out(r); *got.Changes.Reason != "failed" {
		t.Error("the unsure word told it")
	}
	if again := g.tellStart(); !slices.Equal(again, []string{threadID}) {
		t.Errorf("again %q", again)
	}
	if got := g.out(r); *got.Changes.Reason != "no-start" {
		t.Error("held back once the server took it")
	}
}
