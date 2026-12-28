package drive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// asks are the requests Codex got for a method, in order.
func (s *setup) asks(method string) []codexAsked {
	var all []codexAsked
	for _, line := range s.told() {
		if line.Method == method {
			var v codexAsked
			_ = json.Unmarshal(line.Params, &v)
			all = append(all, v)
		}
	}
	return all
}

func profileOf(t *testing.T, v codexAsked) (files map[string]any, network any) {
	t.Helper()
	profile, _ := v.Config["permissions."+v.Profile].(map[string]any)
	files, _ = profile["filesystem"].(map[string]any)
	if v.Profile == "" || files == nil {
		t.Fatalf("no profile: %+v", v)
	}
	return files, profile["network"]
}

func TestACodexThreadIsKeptOutOfTheTokens(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits"} {
		t.Run(mode, func(t *testing.T) {
			s := newCodexSetup(t)
			s.secrets()
			if err := os.WriteFile(filepath.Join(s.home, ".gitconfig"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			s.startCodex("hello", mode)
			s.waitTurns(id, 1)
			got := s.asks("thread/start")
			if len(got) != 1 || got[0].Policy != "on-request" || got[0].Reviewer != "user" || got[0].Sandbox != "" {
				t.Fatalf("asked %+v", got)
			}
			files, network := profileOf(t, got[0])
			root := credentials.Dir(s.home)
			c := closure{Home: s.home, Dir: s.folder, Own: []string{s.m.treeOf(id), s.m.filesDir(id)}}
			for path, access := range files {
				if strings.HasPrefix(path, ":") || strings.HasPrefix(filepath.Base(path), "codex-images-") {
					continue
				}
				// Nothing is closed by name, and nothing given holds the folder or is in it.
				if access == "deny" || c.search(path, s.folder) {
					t.Errorf("%s: %v", path, access)
				}
			}
			real, _ := lands(s.home)
			for _, path := range []string{filepath.Join(real, ".gitconfig"), filepath.Join(real, "code"), s.m.filesDir(id), ":minimal"} {
				if files[path] != "read" {
					t.Errorf("%s: %v", path, files[path])
				}
			}
			if files[root] != nil || files[":root"] != nil || network != nil {
				t.Errorf("more is given: %v %v", files[root], files[":root"])
			}
			writes := files[":workspace_roots"] != nil
			if writes != (mode == "accept-edits") || (files[s.folder] == "read") == writes {
				t.Errorf("%s: the project is %v, %v", mode, files[":workspace_roots"], files[s.folder])
			}
			if windows && got[0].Config["windows.sandbox"] != "mxc" {
				t.Errorf("sandbox %v", got[0].Config["windows.sandbox"])
			}
			// The project's trust is given for the thread, and the turn's own hook is the only one trusted.
			projects, _ := json.Marshal(got[0].Config["projects"])
			if !strings.Contains(string(projects), "untrusted") {
				t.Errorf("projects %s", projects)
			}
			if state, _ := json.Marshal(got[0].Config["hooks.state"]); string(state) != `{"\u003csession\u003e:pre_tool_use:0:0":{"trusted_hash":"sha256:ours"}}` {
				t.Errorf("hooks %s", state)
			}
		})
	}
}

// The thread's own worktree and the images of a message stay open, the rest of the folder closed.
func TestCodexsOwnFolders(t *testing.T) {
	c, home := closedHome(t)
	files := c.codexGrants(true, codexMember{})["filesystem"].(map[string]any)
	if files[c.Own[1]] != "read" || files[c.Dir] != nil || files[":workspace_roots"] == nil {
		t.Errorf("files %v", files)
	}
	files = c.codexDenies(true, codexMember{})["filesystem"].(map[string]any)
	if files[filepath.Join(home, ".mimamori")] != "deny" || files[c.Dir] != "write" || files[c.Own[1]] != "read" || files[":root"] != "read" {
		t.Errorf("denies %v", files)
	}
	files = c.codexDenies(false, codexMember{})["filesystem"].(map[string]any)
	if files[c.Dir] != "read" || files[":workspace_roots"] != nil {
		t.Errorf("denies %v", files)
	}
}

// What leads back into the folder is not given, and what the member lets their sandbox do is kept.
func TestWhatCodexIsGiven(t *testing.T) {
	c, home := closedHome(t)
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, filepath.Join(home, "outside"))
	}
	linked(t, filepath.Join(home, "back"), filepath.Join(home, ".mimamori"))
	linked(t, filepath.Join(home, "up"), filepath.Dir(home))
	linked(t, filepath.Join(home, "aside"), filepath.Join(home, "outside"))
	var member codexMember
	raw, _ := json.Marshal(map[string]any{"sandbox_workspace_write": map[string]any{
		"writable_roots": []string{filepath.Join(home, "outside"), filepath.Join(home, ".mimamori"), home}, "network_access": true, "exclude_slash_tmp": true,
	}})
	if err := json.Unmarshal(raw, &member); err != nil {
		t.Fatal(err)
	}
	profile := c.codexGrants(true, member)
	files := profile["filesystem"].(map[string]any)
	for _, name := range []string{"back", "up", ".mimamori", ""} {
		if got := files[filepath.Join(home, name)]; got != nil {
			t.Errorf("%q is given: %v", name, got)
		}
	}
	if files[filepath.Join(home, "outside")] != "write" || files[":slash_tmp"] != nil || files[":tmpdir"] != "write" || profile["network"] == nil {
		t.Errorf("the member's own settings are lost: %v", files)
	}
	// In "Ask each time" nothing is written, whatever they set.
	profile = c.codexGrants(false, member)
	for path, access := range profile["filesystem"].(map[string]any) {
		if access != "read" {
			t.Errorf("%s: %v", path, access)
		}
	}
	if profile["network"] != nil {
		t.Error("the network is on")
	}
}

// A project that holds the folder, as a home folder kept in Git does, is given piece by piece.
func TestCodexInAProjectThatHoldsTheFolder(t *testing.T) {
	c, home := closedHome(t)
	for _, name := range []string{".git", ".codex", "notes"} {
		if err := os.MkdirAll(filepath.Join(home, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The folder of temporary files holds this home: it is not given either.
	c.Dir, c.Own = home, c.Own[1:]
	for name, profile := range map[string]map[string]any{
		"grants": c.codexGrants(true, codexMember{}), "read": c.codexGrants(false, codexMember{}), "denies": c.codexDenies(true, codexMember{}),
	} {
		files := profile["filesystem"].(map[string]any)
		if files[home] != nil || files[":workspace_roots"] != nil || files[":tmpdir"] != nil {
			t.Errorf("%s: the folder comes with the project: %v", name, files)
		}
		for path, access := range files {
			if !strings.HasPrefix(path, ":") && access != "deny" && c.search(path, home) {
				t.Errorf("%s: %s is given: %v", name, path, access)
			}
		}
		write := "write"
		if name == "read" {
			write = "read"
		}
		if files[filepath.Join(home, "code")] != write || files[filepath.Join(home, "notes")] != write || files[filepath.Join(home, ".git")] == "write" {
			t.Errorf("%s: the project's own folders: %v", name, files)
		}
	}
}

// Whatever a grant is named by, one that holds the folder is left out: a home under `/tmp`, or a temporary folder above it.
func TestNoGrantHoldsTheFolder(t *testing.T) {
	c, home := closedHome(t)
	c.Dir = filepath.Join(home, "code")
	outside, up := filepath.Join(home, "outside"), filepath.Dir(home)
	was := slashTemp
	t.Cleanup(func() { slashTemp = was })
	temps := []string{"TMPDIR", "TMP", "TEMP"}
	profiles := func() map[string]map[string]any {
		all := map[string]map[string]any{}
		for name, profile := range map[string]map[string]any{
			"grants": c.codexGrants(true, codexMember{}), "read": c.codexGrants(false, codexMember{}),
			"denies": c.codexDenies(true, codexMember{}), "denies, read": c.codexDenies(false, codexMember{}),
		} {
			all[name] = profile["filesystem"].(map[string]any)
		}
		return all
	}
	set := func(folder string) {
		for _, name := range temps {
			t.Setenv(name, folder)
		}
	}
	set(outside)
	slashTemp = outside
	for name, files := range profiles() {
		if writes := !strings.HasSuffix(name, "read"); (files[":slash_tmp"] == "write") != writes || (files[":tmpdir"] == "write") != writes {
			t.Errorf("%s: a temporary folder apart: %v, %v", name, files[":slash_tmp"], files[":tmpdir"])
		}
	}
	// linked is another name of the folder above.
	link := filepath.Join(outside, "way")
	linked(t, link, up)
	for _, held := range []string{up, home, filepath.Join(home, ".mimamori"), filepath.Join(home, ".mimamori", "threads"), link} {
		slashTemp = held
		for name, files := range profiles() {
			if files[":slash_tmp"] != nil {
				t.Errorf("%s: `/tmp` as %s is given", name, held)
			}
		}
		slashTemp = outside
		// The system reads one of them, and Codex may read another.
		for _, one := range temps {
			t.Setenv(one, held)
			for name, files := range profiles() {
				if files[":tmpdir"] != nil {
					t.Errorf("%s: %s as %s is given", name, one, held)
				}
			}
			t.Setenv(one, outside)
		}
	}
	// What is the thread's own by its name only is not given either.
	fake := filepath.Join(home, ".mimamori", "files", "ffffffff")
	linked(t, fake, filepath.Join(home, ".mimamori", "threads"))
	c.Own = append(c.Own, fake)
	for name, files := range profiles() {
		if files[fake] != nil {
			t.Errorf("%s: a link in the place of the thread's own is given", name)
		}
		for path, access := range files {
			if !strings.HasPrefix(path, ":") && access != "deny" && c.whole(path) != elsewhere {
				t.Errorf("%s: %s is given: %v", name, path, access)
			}
		}
	}
}

// Codex says what it took: a turn never runs on anything else, on a new thread or one that goes on.
func TestACodexThatTookOtherPermissionsRunsNothing(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits", "accept-all"} {
		for _, broken := range []string{"reviewer", "policy", "sandbox", "profile", "silent", "old"} {
			if mode == "accept-all" && (broken == "policy" || broken == "sandbox" || broken == "profile") {
				// What it is asked for there already.
				continue
			}
			t.Run(mode+" "+broken, func(t *testing.T) {
				s := newCodexSetup(t)
				t.Setenv("MIMA_FAKE_CODEX_BROKEN", broken)
				s.startCodex("hello", mode)
				if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || last.Error == nil || *last.Error != codexLoose {
					t.Errorf("turn %+v", last)
				}
				if strings.Contains(methods(s.told()), "turn/start") {
					t.Error("the turn ran")
				}
			})
		}
	}
	s := newCodexSetup(t)
	s.startCodex("hello", "accept-edits")
	s.waitTurns(id, 1)
	t.Setenv("MIMA_FAKE_CODEX_BROKEN", "reviewer")
	s.m.Send(id, "again", "default", "accept-edits")
	if last := lastOf(s.waitTurns(id, 2)); last.Error == nil || *last.Error != codexLoose {
		t.Errorf("a resumed thread: %+v", last)
	}
	if got := s.asks("thread/resume"); len(got) != 1 || got[0].Reviewer != "user" || got[0].Profile == s.asks("thread/start")[0].Profile {
		t.Errorf("resumed %+v", got)
	}
}

func TestCodexWithoutTheSandboxForIt(t *testing.T) {
	second := func(t *testing.T, config, mode string) codexAsked {
		t.Helper()
		s := newCodexSetup(t)
		t.Setenv("MIMA_FAKE_CODEX_BROKEN", "no-mxc")
		t.Setenv("MIMA_FAKE_CODEX_CONFIG", config)
		s.startCodex("ask-file", mode)
		if mode == "ask" || !windows {
			s.m.Answer(id, s.waitEntry(KindApproval, 1).ID, true, false)
		}
		entries := s.waitTurns(id, 1)
		if texts(entries) != `5 {"decision":"accept"}` {
			t.Errorf("entries %+v", entries)
		}
		got := s.asks("thread/start")
		if len(got) != 2 {
			t.Fatalf("asked %+v", got)
		}
		return got[1]
	}
	if windows {
		// Whether an older one is on can't be told from what Codex says: a feature flag turns one on too.
		for _, config := range []string{"", `{"windows":null,"features":{"experimental_windows_sandbox":true}}`} {
			if got := second(t, config, "ask"); got.Policy != "untrusted" || got.Sandbox != "read-only" || got.Reviewer != "user" || got.Profile != "" {
				t.Errorf("%s: %+v", config, got)
			}
		}
		// It then goes down to reading only: the edits of the project are let go by mima.
		t.Setenv("MIMA_FAKE_CODEX_LOWERS", "1")
		if got := second(t, "", "accept-edits"); got.Policy != "untrusted" || got.Sandbox != "workspace-write" {
			t.Errorf("none set, edits accepted: %+v", got)
		}
		t.Setenv("MIMA_FAKE_CODEX_LOWERS", "")
		// An older one: Codex is told to ask, and an edit of the project still goes ahead where edits are accepted.
		old := `{"windows":{"sandbox":"unelevated"}}`
		if got := second(t, old, "accept-edits"); got.Policy != "untrusted" || got.Sandbox != "workspace-write" || got.Reviewer != "user" {
			t.Errorf("an older one: %+v", got)
		}
		if got := second(t, old, "ask"); got.Policy != "untrusted" || got.Sandbox != "read-only" {
			t.Errorf("an older one: %+v", got)
		}
	}
	s := newCodexSetup(t)
	t.Setenv("MIMA_FAKE_CODEX_BROKEN", "no-sandbox")
	s.startCodex("hello", "ask")
	if last := lastOf(s.waitTurns(id, 1)); last.Error == nil || *last.Error != codexOpen {
		t.Errorf("no sandbox at all: %+v", last)
	}
}

// Codex goes through each thing a profile lists, twice before a turn runs: a crowded home may take it past any wait. The
// turn then ends, and says so without telling what is there (MIM-212).
func TestACodexThatTakesTooLongToOpenIsNotWaitedForWithoutEnd(t *testing.T) {
	was := codexOpening
	t.Cleanup(func() { codexOpening = was })
	for _, c := range []struct {
		name, mode, stuck string
		entries           int
		want              string
	}{
		{"a crowded home, as the thread opens", "ask", "thread/start", codexCrowd + 1, codexCrowded},
		{"a crowded home, as the turn starts", "accept-edits", "turn/start", codexCrowd + 1, codexCrowded},
		{"an ordinary home", "ask", "thread/start", 0, codexSilent},
		{"nothing listed", "accept-all", "turn/start", codexCrowd + 1, codexSilent},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newCodexSetup(t)
			for i := range c.entries {
				if err := os.WriteFile(filepath.Join(s.home, fmt.Sprintf("entry-%d", i)), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			codexOpening = 3 * time.Second
			t.Setenv("MIMA_FAKE_CODEX_STUCK", c.stuck)
			s.startCodex("hello", c.mode)
			if last := lastOf(s.waitTurns(id, 1)); last.Status != StatusFailed || last.Error == nil || *last.Error != c.want {
				t.Errorf("turn %+v", last)
			}
			if len(s.asks(c.stuck)) != 1 {
				t.Errorf("asked %s", methods(s.told()))
			}
		})
	}
	if len(codexCrowded) > MaxTurnError || strings.ContainsAny(codexCrowded, `0123456789/\~`) {
		t.Errorf("the sentence tells too much: %s", codexCrowded)
	}
}

// A change that also moves the file is judged by where it lands too, and nothing goes ahead for a whole folder.
func TestAnEditIsJudgedByWhereItMovesTheFile(t *testing.T) {
	var item codexItem
	if err := json.Unmarshal([]byte(`{"type":"fileChange","changes":[{"path":"a.txt","kind":{"type":"update","move_path":"../.env"},"diff":"SECRET"}]}`), &item); err != nil {
		t.Fatal(err)
	}
	files, diff := codexDiff(item)
	if !slices.Equal(files, []string{"a.txt", "../.env"}) || strings.Contains(diff, "SECRET") {
		t.Errorf("files %q, diff %q", files, diff)
	}
	if inProject(files, t.TempDir()) {
		t.Error("a file moved out of the project counts as the project's")
	}
}

// With no sandbox, only the hook is left: without it nothing runs.
func TestCodexWithoutItsHook(t *testing.T) {
	s := newCodexSetup(t)
	t.Setenv("MIMA_FAKE_CODEX_BROKEN", "no-hook")
	s.startCodex("hello", "accept-all")
	if last := lastOf(s.waitTurns(id, 1)); last.Error == nil || *last.Error != codexNoTry {
		t.Errorf("accept-all: %+v", last)
	}
	s.m.Send(id, "hello", "default", "ask")
	if last := lastOf(s.waitTurns(id, 2)); last.Status != StatusDone {
		t.Errorf("the sandbox holds by itself: %+v", last)
	}
}

func TestTheMembersTrustOfAProjectIsKept(t *testing.T) {
	s := newCodexSetup(t)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]any{strings.ToLower(s.folder): map[string]string{"trust_level": "trusted"}}})
	if !folded {
		raw, _ = json.Marshal(map[string]any{"projects": map[string]any{s.folder: map[string]string{"trust_level": "trusted"}}})
	}
	t.Setenv("MIMA_FAKE_CODEX_CONFIG", string(raw))
	s.startCodex("hello", "ask")
	s.waitTurns(id, 1)
	if got := s.asks("thread/start")[0].Config["projects"]; got != nil {
		t.Errorf("projects %v", got)
	}
}

// Codex asks about a command or a change that names the folder: it is declined, and the member sees no request.
func TestCodexIsRefusedTheFolderWithoutAsking(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("ask-closed", "ask")
	entries := s.waitTurns(id, 1)
	if got := texts(entries); got != `4 {"decision":"decline"} 5 {"decision":"decline"}` || strings.Contains(kinds(entries), KindApproval) {
		t.Errorf("codex heard %s, %s", got, kinds(entries))
	}
}

// Codex asks no hook about what is typed into a command that already runs: where only the hook stands, none can be.
func TestNothingIsTypedIntoARunningCommand(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("hello", "accept-all")
	s.waitTurns(id, 1)
	got := s.asks("thread/start")
	if len(got) != 1 || got[0].Sandbox != "danger-full-access" || got[0].Config["features.unified_exec_tty"] != false {
		t.Errorf("asked %+v", got)
	}
}
