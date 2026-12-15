package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const agyConv = "3b6f1d2e-9a4c-4f7e-8b1d-5c2e7a9f0d41"

func agyHook(transcript, extra string) []byte {
	return []byte(fmt.Sprintf(`{"conversationId":%q,"transcriptPath":%q,"lastUserInput":"  Fix the login bug  ",%s}`, agyConv, transcript, extra))
}

// Antigravity (MIM-67, his choice): the prompt as typed and the tool names come from the hooks, the replies from the
// transcript's PLANNER_RESPONSE text. The transcript's wrapped prompt, tool arguments and results never leave.
func TestAntigravityChatTakesThePromptFromItsHooksAndRepliesFromItsTranscript(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	writeFile(t, transcript,
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-15T17:23:10Z","content":"<USER_REQUEST>SECRET wrapped</USER_REQUEST>"}`+"\n"+
			`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T17:23:19Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"SECRET"}}]}`+"\n"+
			`{"step_index":2,"type":"GENERIC","created_at":"2026-12-15T17:23:25Z","content":"SECRET output"}`+"\n"+
			`{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-15T17:23:31Z","content":"Fixed the check."}`+"\n")
	id := func() string { return "x" }
	at := time.Date(2026, 12, 15, 17, 23, 12, 0, time.UTC)
	for _, extra := range []string{
		`"hookEventName":"SessionStart"`,
		`"hookEventName":"PreInvocation","invocationNum":0,"initialNumSteps":1`,
		`"hookEventName":"PreToolUse","toolCall":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2","name":"run_command","args":{"CommandLine":"SECRET"}}`,
		`"hookEventName":"PostToolUse","toolCall":{"id":"a1b2c3d4e5f6a7b8c9d0e1f2","name":"run_command"},"result":"SECRET"`,
		`"hookEventName":"PreInvocation","invocationNum":1,"initialNumSteps":1`,
		`"hookEventName":"Stop"`,
	} {
		RecordAntigravity(home, agyHook(transcript, extra), agyConv, id, at)
		at = at.Add(4 * time.Second)
	}
	s := newServer(t)
	if got := Send(context.Background(), s.http.Client(), home, creds(s), now); got != Done {
		t.Fatalf("outcome %v", got)
	}
	var sent []Message
	for _, p := range s.got {
		if p.Tool != "antigravity" || p.Session != agyConv {
			t.Errorf("batch %s %s", p.Tool, p.Session)
		}
		sent = append(sent, p.Messages...)
	}
	var order []string
	for _, m := range sent {
		order = append(order, string(m.Role))
	}
	if fmt.Sprint(order) != "[prompt tool reply]" {
		t.Errorf("order %v", order)
	}
	byID := map[string]Message{}
	for _, m := range sent {
		byID[m.ID] = m
	}
	if len(sent) != 3 {
		t.Fatalf("sent %+v", sent)
	}
	if m := byID[agyConv+":prompt:1"]; m.Role != RolePrompt || m.Text != "Fix the login bug" {
		t.Errorf("prompt %+v", m)
	}
	if m := byID[agyConv+":tool:a1b2c3d4e5f6a7b8c9d0e1f2"]; m.Role != RoleTool || m.Text != "run_command" {
		t.Errorf("tool %+v", m)
	}
	if m := byID[agyConv+":reply:3"]; m.Role != RoleReply || m.Text != "Fixed the check." || m.At != "2026-12-15T17:23:31Z" {
		t.Errorf("reply %+v", m)
	}
	raw, _ := json.Marshal(s.got)
	if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), transcript) {
		t.Errorf("content or path left the machine: %s", raw)
	}
	Untrack(home, "antigravity", agyConv)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*")); len(notes) != 0 {
		t.Errorf("left after Untrack: %v", notes)
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Error("Untrack deleted Antigravity's own transcript")
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
