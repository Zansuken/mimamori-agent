package serve

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/ship"
	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

// The test binary stands for `gh` when MIMA_FAKE_GH names a folder.
func init() {
	if dir := os.Getenv("MIMA_FAKE_GH"); dir != "" {
		os.Exit(fakegh.Play(dir))
	}
}

// Ironclad rule 5: what the machine answers about a project's issues is the fixture packages/protocol checks.
func TestIssueAnswersMatchTheContract(t *testing.T) {
	listed := ship.Issue{Number: 12, Title: "The parser drops a line", Labels: []string{"bug", "good first issue"}, CreatedAt: "2026-12-23T14:05:12Z"}
	other := listed
	other.Number, other.Labels = 9, []string{}
	list, none := []ship.Issue{listed, other}, []ship.Issue{}
	for name, message := range map[string]any{
		"issues":        IssuesListed{Type: "issues", Command: commandUUID, Issues: &list},
		"issues-none":   IssuesListed{Type: "issues", Command: commandUUID, Issues: &none},
		"issues-failed": IssuesListed{Type: "issues", Command: commandUUID, Failure: ship.GhSignedOut},
		"issue": IssuePicked{Type: "issue", Command: commandUUID, Issue: &ship.PickedIssue{Number: 12, Title: "The parser drops a line",
			URL: "https://github.com/acme/api/issues/12", Body: "Steps:\n\n1. Paste two lines."}},
		"issue-failed": IssuePicked{Type: "issue", Command: commandUUID, Failure: ship.IssueClosed},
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
			t.Errorf("%s: %s", name, got)
		}
	}
}

const commandUUID = "6f1d2c3b-4a59-4e8d-9c7b-1a2b3c4d5e6f"

func TestParseIssueCommands(t *testing.T) {
	for name, want := range map[string]Command{
		"issues-list":        {Type: "issues-list", ID: commandUUID, Project: "prj_8c1d2e3f4a5b"},
		"issues-list-search": {Type: "issues-list", ID: commandUUID, Project: "prj_8c1d2e3f4a5b", Search: "parser drops a line"},
		"issue-read":         {Type: "issue-read", ID: commandUUID, Project: "prj_8c1d2e3f4a5b", Number: 12},
	} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseCommand(string(raw))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

// A question names a linked project: its folder is this machine's own, gh is the member's, and neither the search nor
// anything of an issue is logged.
func TestIssuesAreReadOverTheChannel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.gh = func() (string, error) { return self, nil }
	folder := filepath.Join(h.home, "code", "api")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:acme/api.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	fake := t.TempDir()
	fakegh.Write(fake, fakegh.State{Issues: []fakegh.Issue{{Number: 7, Title: "PRIVATE-TITLE drops", Body: "PRIVATE-BODY", State: "OPEN", Created: "2026-12-23T14:05:12Z"}}})
	t.Setenv("MIMA_FAKE_GH", fake)
	var logs []string
	h.log = func(line string) { logs = append(logs, line) }
	conn := newFakeConn()
	ask := func(kind, more string) {
		conn.reads <- readResult{text: `{"type":"` + kind + `","command":"` + commandUUID + `",` + more + `}`}
	}
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"prj_1","path":"~/code/api"}]}`}
			ask("issues-list", `"project":"prj_1","search":"PRIVATE-WORDS"`)
			waitFor(t, func() bool {
				return countPrefix(conn.wrote(), `{"type":"issues","command":"`+commandUUID+`","issues":[]}`) == 1
			})
			ask("issue-read", `"project":"prj_1","number":7`)
			waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"issue",`) == 1 })
			ask("issues-list", `"project":"prj_other"`)
			waitFor(t, func() bool {
				return countPrefix(conn.wrote(), `{"type":"issues","command":"`+commandUUID+`","failure":"not-linked"}`) == 1
			})
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	var answers []string
	for _, message := range conn.wrote() {
		if strings.HasPrefix(message, `{"type":"issue`) {
			answers = append(answers, message)
		}
	}
	sent, logged := strings.Join(answers, "\n"), strings.Join(logs, "\n")
	if !strings.Contains(sent, "PRIVATE-BODY") || strings.Contains(sent, "code/api") || countPrefix(conn.wrote(), `{"type":"thread-confirm"`) != 0 {
		t.Errorf("wrote %q", conn.wrote())
	}
	if strings.Contains(logged, "PRIVATE") {
		t.Errorf("logged %q", logged)
	}
}
