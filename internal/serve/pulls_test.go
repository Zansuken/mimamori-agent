package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/ship"
	"github.com/Zansuken/mimamori-agent/internal/ship/fakegh"
)

// Ironclad rule 5: what the machine answers about a project's pull requests is the fixture packages/protocol checks.
func TestPullsAnswersMatchTheContract(t *testing.T) {
	maya, asked, not := "maya-o", true, false
	first := ship.OpenPull{Number: 12, Title: "The parser keeps the last line", URL: "https://github.com/acme/api/pull/12", Author: &maya,
		OpenedAt: "2026-12-23T14:05:12Z", ChangedAt: "2026-12-30T09:00:00Z", Checks: "passed", Review: "waiting", Asked: &asked}
	other := first
	other.Number, other.URL, other.Author, other.Draft = 9, "https://github.com/acme/api/pull/9", nil, true
	other.Checks, other.Review, other.Asked = "none", "none", &not
	half := first
	half.Checks, half.Review, half.Asked = "unknown", "unknown", nil
	list, none, part, yes, no := []ship.OpenPull{first, other}, []ship.OpenPull{}, []ship.OpenPull{half}, true, false
	const project = "prj_8c1d2e3f4a5b"
	for name, message := range map[string]PullsListed{
		"pulls":         {Type: "pulls", Command: commandUUID, Project: project, Pulls: &list, More: &yes},
		"pulls-none":    {Type: "pulls", Command: commandUUID, Project: project, Pulls: &none, More: &no},
		"pulls-failed":  {Type: "pulls", Command: commandUUID, Project: project, Failure: ship.GhSignedOut},
		"pulls-partial": {Type: "pulls", Command: commandUUID, Project: project, Pulls: &part, More: &no},
		"pulls-limited": {Type: "pulls", Command: commandUUID, Project: project, Failure: "rate-limited"},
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

func TestParsePullsCommand(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contract, "runner-commands", "pulls-list.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseCommand(string(raw))
	want := Command{Type: "pulls-list", ID: commandUUID, Projects: []string{"prj_8c1d2e3f4a5b", "prj_other"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	for _, name := range []string{"none", "21", "twice", "path", "no-command"} {
		raw, err := os.ReadFile(filepath.Join(contract, "runner-commands-invalid", "pulls-list-"+name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseCommand(string(raw)); err == nil || errors.Is(err, ErrUnknownCommand) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// linkedRepos links projects, each to a repository of its own in home, and stands the fake for gh.
func linkedRepos(t *testing.T, home string, state fakegh.State, projects ...string) (gh func() (string, error)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var links []Link
	for _, project := range projects {
		folder := filepath.Join(home, "code", project)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:acme/api.git"}} {
			if out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git: %v %s", err, out)
			}
		}
		links = append(links, Link{Project: project, Path: "~/code/" + project})
	}
	if err := SaveLinks(home, links); err != nil {
		t.Fatal(err)
	}
	fake := t.TempDir()
	fakegh.Write(fake, state)
	t.Setenv("MIMA_FAKE_GH", fake)
	return func() (string, error) { return self, nil }
}

// A question names linked projects: each is answered on its own, and nothing of a pull request is logged.
func TestPullsAreReadOverTheChannel(t *testing.T) {
	h := newHarness(t, "mimr_one")
	h.stopAfter = 1
	h.gh = linkedRepos(t, h.home, fakegh.State{Open: []fakegh.Open{{Number: 7, Title: "PRIVATE-TITLE", Author: "PRIVATE-AUTHOR", Asked: true}}}, "prj_1")
	var logs []string
	h.log = func(line string) { logs = append(logs, line) }
	conn := newFakeConn()
	h.next = func(n int) (Conn, int, error) {
		if n != 1 {
			return nil, 0, errors.New("down")
		}
		go func() {
			conn.reads <- readResult{text: `{"type":"links","links":[{"project":"prj_1","path":"~/code/prj_1"}]}`}
			conn.reads <- readResult{text: `{"type":"pulls-list","command":"` + commandUUID + `","projects":["prj_1","prj_other"]}`}
			h.waitFor(func() bool { return countPrefix(conn.wrote(), `{"type":"pulls",`) == 2 })
			conn.reads <- readResult{err: errors.New("network gone")}
		}()
		return conn, 0, nil
	}
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	head := `{"type":"pulls","command":"` + commandUUID + `","project":`
	wrote := conn.wrote()
	if countPrefix(wrote, head+`"prj_1","pulls":[{"number":7,"title":"PRIVATE-TITLE"`) != 1 || countPrefix(wrote, head+`"prj_other","failure":"not-linked"}`) != 1 {
		t.Errorf("wrote %q", wrote)
	}
	for _, message := range wrote {
		if strings.HasPrefix(message, `{"type":"thread-confirm"`) || strings.HasPrefix(message, `{"type":"pulls"`) && strings.Contains(message, "code/") {
			t.Errorf("wrote %q", message)
		}
	}
	if strings.Contains(strings.Join(logs, "\n"), "PRIVATE") {
		t.Errorf("logged %q", logs)
	}
}

func readAll(t *testing.T, opts Options, projects ...string) map[string]PullsListed {
	t.Helper()
	opts.Log = func(string, ...any) {}
	said := map[string]PullsListed{}
	var mutex sync.Mutex
	<-newPullReads().ask(context.Background(), opts, Command{ID: commandUUID, Projects: projects}, func(answer PullsListed) {
		mutex.Lock()
		defer mutex.Unlock()
		said[answer.Project] = answer
	})
	return said
}

func TestPullsFailuresAreCodes(t *testing.T) {
	home := t.TempDir()
	gh := linkedRepos(t, home, fakegh.State{IssuesMode: "no-access"}, "prj_1")
	if got := readAll(t, Options{Home: home, Gh: gh}, "prj_1")["prj_1"]; got.Failure != ship.NoAccess || got.Pulls != nil || got.More != nil {
		t.Errorf("%+v", got)
	}
	missing := func() (string, error) { return "", errors.New("none") }
	if got := readAll(t, Options{Home: home, Gh: missing}, "prj_1")["prj_1"]; got.Failure != ship.GhMissing {
		t.Errorf("%+v", got)
	}
	fakegh.Write(os.Getenv("MIMA_FAKE_GH"), fakegh.State{Mode: "rate-limited"})
	if got := readAll(t, Options{Home: home, Gh: gh}, "prj_1")["prj_1"]; got.Failure != "rate-limited" {
		t.Errorf("%+v", got)
	}
}

// Questions nobody waits for anymore take no time from the one that is waited for, which ends with every list.
func TestANewQuestionReplacesTheOneBefore(t *testing.T) {
	within := pullsWithin
	t.Cleanup(func() { pullsWithin = within })
	pullsWithin = 8 * time.Second
	home := t.TempDir()
	var projects []string
	for n := range 8 {
		projects = append(projects, fmt.Sprintf("prj_%d", n))
	}
	opts := Options{Home: home, Gh: linkedRepos(t, home, fakegh.State{Slow: 700}, projects...), Log: func(string, ...any) {}}
	reads := newPullReads()
	var mutex sync.Mutex
	said := map[int][]PullsListed{}
	ask := func(question int) <-chan struct{} {
		return reads.ask(context.Background(), opts, Command{ID: commandUUID, Projects: projects}, func(answer PullsListed) {
			mutex.Lock()
			defer mutex.Unlock()
			said[question] = append(said[question], answer)
		})
	}
	var all []<-chan struct{}
	for question := range 5 {
		all = append(all, ask(question))
		time.Sleep(50 * time.Millisecond)
	}
	for _, done := range all {
		<-done
	}
	for question, answers := range said {
		if question != 4 {
			t.Errorf("question %d was replaced, and said %+v", question, answers)
		}
	}
	if len(said[4]) != len(projects) {
		t.Errorf("%d answers", len(said[4]))
	}
	for _, answer := range said[4] {
		if answer.Failure != "" {
			t.Errorf("%s: %s", answer.Project, answer.Failure)
		}
	}
}

// The gh of a replaced question is stopped, not left to end by itself.
func TestAReplacedQuestionLeavesNoGh(t *testing.T) {
	home := t.TempDir()
	const slow = 4 * time.Second
	opts := Options{Home: home, Gh: linkedRepos(t, home, fakegh.State{Slow: int(slow.Milliseconds())}, "prj_1"), Log: func(string, ...any) {}}
	marks := func(what string) int {
		found, _ := filepath.Glob(filepath.Join(os.Getenv("MIMA_FAKE_GH"), what+"-*"))
		return len(found)
	}
	reads := newPullReads()
	first := reads.ask(context.Background(), opts, Command{ID: commandUUID, Projects: []string{"prj_1"}}, func(PullsListed) {})
	for deadline := time.Now().Add(20 * time.Second); marks("began") == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("gh was never started")
		}
	}
	began := time.Now()
	<-reads.ask(context.Background(), opts, Command{ID: commandUUID, Projects: []string{"prj_other"}}, func(PullsListed) {})
	<-first
	if took := time.Since(began); took > slow-time.Second {
		t.Errorf("stopped after %s", took)
	}
	time.Sleep(slow + 500*time.Millisecond - time.Since(began))
	if marks("done") > 0 {
		t.Error("gh went on after its question was replaced")
	}
}

// A project that takes too long says so, and 20 of them don't add up: the whole question ends in its own time.
func TestSlowPullsSayTooSlow(t *testing.T) {
	each, within := pullsEach, pullsWithin
	t.Cleanup(func() { pullsEach, pullsWithin = each, within })
	pullsEach, pullsWithin = 1500*time.Millisecond, 3*time.Second
	home := t.TempDir()
	var projects []string
	for n := range maxPullProjects {
		projects = append(projects, fmt.Sprintf("prj_%d", n))
	}
	gh := linkedRepos(t, home, fakegh.State{Slow: 60_000}, projects...)
	began := time.Now()
	said := readAll(t, Options{Home: home, Gh: gh}, projects...)
	// 20 projects, 4 at once, at 1.5 seconds each would take 7.5: a stopped program may take 2 more to let go.
	if took := time.Since(began); took > 7*time.Second {
		t.Errorf("took %s", took)
	}
	if len(said) != maxPullProjects {
		t.Errorf("%d answers", len(said))
	}
	for project, answer := range said {
		if answer.Failure != ship.TooSlow {
			t.Errorf("%s: %+v", project, answer)
		}
	}
}
