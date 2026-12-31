package serve

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

func TestParseClaudeNotesCommands(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", "claude-notes-list.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseCommand(string(raw))
	if want := (Command{Type: "claude-notes-list", ID: commandUUID}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	for _, name := range []string{"claude-notes-list-no-command", "claude-notes-list-path"} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands-invalid", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseCommand(string(raw)); err == nil || errors.Is(err, ErrUnknownCommand) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestClaudeNotesAnswersMatchTheContract(t *testing.T) {
	for name, message := range map[string]ClaudeNotesListed{
		"claude-notes": {Type: "claude-notes", Command: commandUUID, Left: 2, Notes: []drive.ClaudeNote{
			{Project: "prj_8c1d2e3f4a5b", Line: "Never touch the generated files in src/api."},
			{Project: "prj_other", Line: "Explain a bug before you fix it."},
		}},
		"claude-notes-none": {Type: "claude-notes", Command: commandUUID, Notes: []drive.ClaudeNote{}},
	} {
		got, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(contract, "runner", name+".expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(raw, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Errorf("%s: contract mismatch", name)
		}
	}
}

// Out of time, it says nothing rather than that there is none.
func TestALookOutOfTimeIsNoAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	home := t.TempDir()
	if answer := answerClaudeNotes(ctx, Options{Home: home}, &drive.Manager{}, Command{ID: commandUUID}); answer != nil {
		t.Error("unexpected answer")
	}
}

func TestIncompleteClaudeNotesGiveNoAnswer(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	threads, err := drive.Open(drive.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer threads.Close()
	if err := SaveLinks(home, []Link{{Project: "prj_1", Path: "~/code/api"}}); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(home, "code", "api")
	encoded := regexp.MustCompile("[^a-zA-Z0-9]").ReplaceAllString(project, "-")
	folder := filepath.Join(home, ".claude", "projects", encoded, "memory")
	for _, dir := range []string{project, folder} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, words := range map[string]string{"small.md": "Safe", "large.md": strings.Repeat("x", (64<<10)+1)} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(words), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if answerClaudeNotes(t.Context(), Options{Home: home}, threads, Command{ID: commandUUID}) != nil {
		t.Error("answered with an incomplete scan")
	}
}

// Asked, the daemon answers with the notes of the linked projects alone, and logs nothing of them. Before it is asked, it
// reads none.
func TestClaudeNotesAreListedOverTheChannel(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.claude = os.Executable
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home, err := filepath.EvalSymlinks(h.home)
	if err != nil {
		t.Fatal(err)
	}
	encoded := func(dir string) string {
		return strings.Map(func(r rune) rune {
			if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				return r
			}
			return '-'
		}, filepath.Join(home, dir))
	}
	for dir, words := range map[string]string{"code/api": "PRIVATE-NOTE", "code/web": "UNLINKED-NOTE"} {
		path := filepath.Join(h.home, ".claude", "projects", encoded(dir), "memory", "one.md")
		for _, folder := range []string{filepath.Dir(path), filepath.Join(h.home, dir)} {
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, []byte(words+"\nBODY-MARKER\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var logs []string
	h.log = func(line string) { logs = append(logs, line) }
	conn := newFakeConn()
	listed := `{"type":"claude-notes","command":"` + commandUUID + `","notes":[{"project":"prj_1","line":"PRIVATE-NOTE"}],"left":0}`
	none := `{"type":"claude-notes","command":"` + commandUUID + `","notes":[],"left":0}`
	ask := readResult{text: `{"type":"claude-notes-list","command":"` + commandUUID + `"}`}
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"prj_1","path":"~/code/api"}]}`}
			conn.reads <- ask
			h.waitFor(func() bool { return countPrefix(conn.wrote(), listed) == 1 })
			conn.reads <- readResult{text: `{"type":"links","links":[]}`}
			conn.reads <- ask
			h.waitFor(func() bool { return countPrefix(conn.wrote(), none) == 1 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if countPrefix(conn.wrote(), `{"type":"claude-notes"`) != 2 || countPrefix(conn.wrote(), `{"type":"thread-confirm"`) != 0 {
		t.Errorf("%d messages", len(conn.wrote()))
	}
	for _, line := range append(logs, conn.wrote()...) {
		if strings.Contains(line, "BODY-MARKER") {
			t.Error("a note body left the reader")
		}
		if strings.Contains(line, "UNLINKED") {
			t.Error("a note of an unlinked project left")
		}
	}
	for _, line := range logs {
		if strings.Contains(line, "PRIVATE") || strings.Contains(line, "code/api") {
			t.Error("private content logged")
		}
	}
}
