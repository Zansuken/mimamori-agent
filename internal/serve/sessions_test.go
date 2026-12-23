package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const terminalSession = "9ba4b637-73b7-4215-a2af-da2447fe850c"

// Ironclad rule 5: what the machine answers about a session is the fixture packages/protocol checks: a project's id or
// a code, never a path.
func TestSessionFoundMatchesTheContract(t *testing.T) {
	for name, message := range map[string]any{
		"session-found":        NewSessionFound(commandID, "prj_8c1d2e3f4a5b", ""),
		"session-found-failed": NewSessionFound(commandID, "", "session-gone"),
		"thread-entry-continued": NewThreadEntry(drive.Numbered{Thread: threadID, Seq: 2,
			Entry: drive.Entry{Kind: drive.KindContinued, At: "2026-12-23T14:05:12.000Z"}}),
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, raw); err != nil || string(got) != want.String() {
			t.Errorf("%s: got %s\nwant %s", name, got, want.String())
		}
	}
}

// Decision 0099: the question about a session, and the start that copies it, as the room writes them.
func TestParseSessionCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"session-find": {Type: "session-find", ID: commandID, Session: terminalSession},
		"thread-start-resume": {Type: "thread-start", Thread: threadID, ID: commandID, Agent: "claude-code", Path: "~/code/api",
			Text: "Now add the test", Model: "sonnet", Mode: "ask", Session: terminalSession},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if cmd, err := ParseCommand(string(raw)); err != nil || !reflect.DeepEqual(cmd, want) {
			t.Errorf("%s: %+v %v", name, cmd, err)
		}
	}
}

// The room's question is answered with the id it gave with the link, and nothing of where the session ran.
func TestASessionIsFoundOverTheChannel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	folder := filepath.Join(h.home, "code", "api")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", folder, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "cwd": folder, "message": map[string]any{"content": "SECRET"}})
	transcript := filepath.Join(h.home, ".claude", "projects", "p", terminalSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	const answer = `{"type":"session-found","command":"` + commandID + `","project":"prj_1"}`
	conn := newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"prj_1","path":"~/code/api"}]}`}
			conn.reads <- readResult{text: `{"type":"session-find","command":"` + commandID + `","session":"` + terminalSession + `"}`}
			waitFor(t, func() bool { return countPrefix(conn.wrote(), answer) == 1 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	sent := strings.Join(conn.wrote(), "\n")
	if countPrefix(conn.wrote(), answer) != 1 || countPrefix(conn.wrote(), `{"type":"thread-confirm"`) != 0 ||
		strings.Contains(sent, "SECRET") || strings.Contains(sent, "projects") {
		t.Errorf("wrote %q", conn.wrote())
	}
}
