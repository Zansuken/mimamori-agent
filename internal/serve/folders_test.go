package serve

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/gitfolders"
)

const contract = "../../testdata/contract"

// Ironclad rule 5: the Git folders message the daemon sends matches the fixture packages/protocol checks (MIM-80).
func TestGitFoldersMessageMatchesTheContract(t *testing.T) {
	remote := "github.com/Acme/api"
	report := gitfolders.Report{V: 1, Folders: []gitfolders.Folder{{Path: "~/code/api", Remote: &remote}, {Path: "~/notes"}}}
	got, err := json.Marshal(NewGitFolders(report))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(contract, "runner", "git-folders.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal(want, &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("message %s\nwant %s", got, want)
	}
}

// What the room sends: the daemon reads every fixture zod accepts, and refuses every one zod refuses.
func TestCommandsMatchTheContract(t *testing.T) {
	valid, _ := filepath.Glob(filepath.Join(contract, "runner-commands", "*.json"))
	invalid, _ := filepath.Glob(filepath.Join(contract, "runner-commands-invalid", "*.json"))
	if len(valid) == 0 || len(invalid) == 0 {
		t.Fatal("no fixtures")
	}
	for _, file := range valid {
		raw, _ := os.ReadFile(file)
		if _, err := ParseCommand(string(raw)); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
	for _, file := range invalid {
		raw, _ := os.ReadFile(file)
		if _, err := ParseCommand(string(raw)); err == nil {
			t.Errorf("%s: accepted", file)
		}
	}
}

func TestParseCommandReadsLinks(t *testing.T) {
	cmd, err := ParseCommand(`{"type":"links","links":[{"project":"p1","path":"~/code/api"}]}`)
	if err != nil || cmd.Type != "links" || !reflect.DeepEqual(cmd.Links, []Link{{Project: "p1", Path: "~/code/api"}}) {
		t.Errorf("command %+v, %v", cmd, err)
	}
	if _, err := ParseCommand(`{"type":"start-thread"}`); !errors.Is(err, ErrUnknownCommand) {
		t.Errorf("an unknown type is ErrUnknownCommand, got %v", err)
	}
}

func TestLinksSurviveARestart(t *testing.T) {
	home := t.TempDir()
	if got := LoadLinks(home); len(got) != 0 {
		t.Errorf("no file: %v", got)
	}
	links := []Link{{Project: "p1", Path: "~/code/api"}, {Project: "p2", Path: "~/notes"}}
	if err := SaveLinks(home, links); err != nil {
		t.Fatal(err)
	}
	if got := LoadLinks(home); !reflect.DeepEqual(got, links) {
		t.Errorf("links %v", got)
	}
	if err := SaveLinks(home, []Link{}); err != nil {
		t.Fatal(err)
	}
	if got := LoadLinks(home); len(got) != 0 {
		t.Errorf("a link gone from the list is gone from the file: %v", got)
	}
	if err := os.WriteFile(LinksPath(home), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadLinks(home); len(got) != 0 {
		t.Errorf("a broken file holds no link: %v", got)
	}
}

// On connection the daemon says hello, then reports its Git folders; a scan request reports them again; a links
// message is kept on disk.
func TestRunReportsFoldersAndKeepsLinks(t *testing.T) {
	h := newHarness(t, "mimr_one")
	conn := newFakeConn()
	h.stopAfter = 1
	var scans atomic.Int32
	remote := "github.com/acme/api"
	h.scan = func() gitfolders.Report {
		scans.Add(1)
		return gitfolders.Report{V: 1, Folders: []gitfolders.Folder{{Path: "~/code/api", Remote: &remote}}}
	}
	h.next = func(n int) (Conn, int, error) {
		if n == 1 {
			go func() {
				waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 1 })
				conn.reads <- readResult{text: `{"type":"scan"}`}
				waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 2 })
				conn.reads <- readResult{text: `{"type":"links","links":[{"project":"p1","path":"~/code/api"}]}`}
				conn.reads <- readResult{text: `{"type":"start-thread"}`}
				conn.reads <- readResult{text: `{"type":"links","links":[{"project":"p1","path":"/etc"}]}`}
				waitFor(t, func() bool { return len(LoadLinks(h.home)) == 1 })
				conn.reads <- readResult{err: errors.New("network gone")}
			}()
			return conn, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	wrote := conn.wrote()
	if !strings.HasPrefix(wrote[0], `{"type":"hello"`) || !strings.HasPrefix(wrote[1], `{"type":"git-folders"`) {
		t.Errorf("hello then the folders, got %q", wrote)
	}
	if want := `{"type":"git-folders","report":{"v":1,"folders":[{"path":"~/code/api","remote":"github.com/acme/api"}]}}`; wrote[1] != want {
		t.Errorf("report %s", wrote[1])
	}
	if scans.Load() != 2 {
		t.Errorf("scans = %d, want 2", scans.Load())
	}
	if got := LoadLinks(h.home); !reflect.DeepEqual(got, []Link{{Project: "p1", Path: "~/code/api"}}) {
		t.Errorf("links %v: a refused links message changes nothing", got)
	}
}

// Decision 0095: the folder used last is said only once the server asked for it on this connection.
func TestRunMarksTheLatestFolderOnlyOnceAsked(t *testing.T) {
	h := newHarness(t, "mimr_one")
	conn := newFakeConn()
	h.stopAfter = 1
	h.scan = func() gitfolders.Report {
		return gitfolders.Report{V: 1, Folders: []gitfolders.Folder{{Path: "~/code/api", Latest: true}}}
	}
	h.next = func(n int) (Conn, int, error) {
		if n == 1 {
			go func() {
				waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 1 })
				conn.reads <- readResult{text: `{"type":"scan"}`}
				waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 2 })
				conn.reads <- readResult{text: `{"type":"scan","latest":true}`}
				waitFor(t, func() bool { return countPrefix(conn.wrote(), `{"type":"git-folders"`) == 3 })
				conn.reads <- readResult{err: errors.New("network gone")}
			}()
			return conn, 0, nil
		}
		return nil, 0, errors.New("down")
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	var marked []bool
	for _, text := range conn.wrote() {
		if strings.HasPrefix(text, `{"type":"git-folders"`) {
			marked = append(marked, strings.Contains(text, `"latest":true`))
		}
	}
	if !reflect.DeepEqual(marked, []bool{false, false, true}) {
		t.Errorf("latest in each report = %v", marked)
	}
}

func TestParseCommandReadsAScan(t *testing.T) {
	plain, err := ParseCommand(`{"type":"scan"}`)
	if err != nil || plain.Latest {
		t.Errorf("command %+v, %v", plain, err)
	}
	asked, err := ParseCommand(`{"type":"scan","latest":true}`)
	if err != nil || !asked.Latest {
		t.Errorf("command %+v, %v", asked, err)
	}
}

func countPrefix(texts []string, prefix string) int {
	n := 0
	for _, text := range texts {
		if strings.HasPrefix(text, prefix) {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Error("timed out")
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
