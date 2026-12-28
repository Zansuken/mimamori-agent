//go:build !windows

package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// MIM-218: under a home whose socket path is too long, the helpers' socket goes in a short folder of the user's own, and
// the judge keeps a driven agent out of it as it does out of the folder of the tokens (decision 0121).

// deepHome is a home whose helpers.sock path passes what a Unix socket takes.
func deepHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for len(filepath.Join(home, ".mimamori", "helpers.sock")) <= maxSocketPath+10 {
		home = filepath.Join(home, "a-folder-name-that-makes-the-path-long")
	}
	if err := os.MkdirAll(filepath.Join(home, ".mimamori"), 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

// runtimeAt makes a folder only the user can open, and says the system offers it.
func runtimeAt(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	was := runtimeDirs
	runtimeDirs = func() []string { return []string{base} }
	t.Cleanup(func() { runtimeDirs = was })
	return base
}

func TestTheSocketStaysInItsFolderWhenThePathFits(t *testing.T) {
	runtimeAt(t)
	home := t.TempDir()
	folder, path, ok := socketPlace(home)
	if !ok || folder != "" || path != filepath.Join(home, ".mimamori", "helpers.sock") {
		t.Errorf("place = %q %q %v", folder, path, ok)
	}
}

func TestAHomeOverTheSocketLimitOpensTheSocketAtAShortPlace(t *testing.T) {
	base := runtimeAt(t)
	s := newSetup(t)
	s.m.opts.Home = deepHome(t)
	s.m.mu.Lock()
	tools, err := s.m.openTools()
	s.m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.m.mu.Lock(); s.m.closeTools(); s.m.mu.Unlock() })
	if filepath.Dir(filepath.Dir(tools.path)) != base || len(tools.path) > maxSocketPath {
		t.Errorf("socket at %q, under %q", tools.path, base)
	}
	info, err := os.Stat(filepath.Dir(tools.path))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("its folder: %v %v", info, err)
	}
	// A call gets through it.
	reply, err := askSocket(tools.path, "no such key", HelperCall{})
	if err != nil || reply.Text == "" && !reply.Failed {
		t.Errorf("reply %+v, %v", reply, err)
	}
	if !s.m.HelpersCan() {
		t.Error("the machine says it can't")
	}
}

func TestAHomeOverTheLimitWithNoShortPlaceSaysHelpersCantStart(t *testing.T) {
	for name, offer := range map[string]func(t *testing.T){
		"none": func(t *testing.T) {
			was := runtimeDirs
			runtimeDirs = func() []string { return nil }
			t.Cleanup(func() { runtimeDirs = was })
		},
		"others can open it": func(t *testing.T) {
			base := runtimeAt(t)
			if err := os.Chmod(base, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"not a folder": func(t *testing.T) {
			base := runtimeAt(t)
			if err := os.RemoveAll(base); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(base, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"too long too": func(t *testing.T) {
			base := runtimeAt(t)
			long := filepath.Join(base, strings.Repeat("x", 100))
			if err := os.Mkdir(long, 0o700); err != nil {
				t.Fatal(err)
			}
			runtimeDirs = func() []string { return []string{long} }
		},
	} {
		t.Run(name, func(t *testing.T) {
			offer(t)
			s := newSetup(t)
			s.m.opts.Home = deepHome(t)
			if s.m.HelpersCan() {
				t.Error("the machine says it can")
			}
			s.m.mu.Lock()
			_, err := s.m.openTools()
			s.m.mu.Unlock()
			if err == nil {
				t.Error("a socket was opened")
			}
		})
	}
}

func TestAShortFolderLeftByAnotherUserIsNotUsed(t *testing.T) {
	base := runtimeAt(t)
	home := deepHome(t)
	folder, _, ok := socketPlace(home)
	if !ok {
		t.Fatal("no place")
	}
	if err := os.Mkdir(folder, 0o755); err != nil { // open to others: not ours to use
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if makeSocketFolder(folder) == nil {
		t.Errorf("a folder %s open to others was used", filepath.Base(base))
	}
}

// The judge: a driven agent is refused the socket's folder, and what is under it, as it is the folder of the tokens.
func TestADrivenAgentIsRefusedTheFolderOfTheSocket(t *testing.T) {
	runtimeAt(t)
	s := newSetup(t)
	s.m.opts.Home = deepHome(t)
	s.m.mu.Lock()
	tools, err := s.m.openTools()
	s.m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.m.mu.Lock(); s.m.closeTools(); s.m.mu.Unlock() })
	folder := filepath.Dir(tools.path)
	work := t.TempDir()
	c := closure{Home: s.m.opts.Home, Dir: work, Sock: folder}
	// Without the folder named, the judge doesn't know it: it is elsewhere.
	if (closure{Home: c.Home, Dir: work}).path(tools.path, work) {
		t.Fatal("the test proves nothing: the socket is closed without being named")
	}
	for _, name := range []string{tools.path, folder, filepath.Join(folder, "other"), filepath.Join(folder, "..", filepath.Base(folder), "h.sock"),
		filepath.Join(folder, "*")} {
		if !c.path(name, work) {
			t.Errorf("%s is open to the agent", name)
		}
	}
	// A search from above reads it.
	if !c.search(filepath.Dir(folder), work) {
		t.Error("a search from the folder above reads it")
	}
	// What is next to it stays open.
	if c.path(filepath.Join(filepath.Dir(folder), "something-else"), work) || c.path(filepath.Join(work, "file"), work) {
		t.Error("what is next to it is closed")
	}
	// A link into it is followed.
	link := filepath.Join(work, "link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	if !c.path(filepath.Join(link, "h.sock"), work) {
		t.Error("a link to it leads in")
	}
	// The gate every agent's hook asks says no to a read and to a command.
	for tool, input := range map[string]any{
		"Read": map[string]string{"file_path": tools.path},
		"Bash": map[string]string{"command": "cat " + tools.path},
	} {
		raw, _ := json.Marshal(input)
		if why := c.why(tool, raw, work); why == "" {
			t.Errorf("%s of the socket is let through", tool)
		}
	}
	// Claude Code's own rules, for where its hooks are stopped, name it too.
	if rule, _ := claudePath(filepath.ToSlash(folder)); !slices.Contains(c.claudeDenies(), "Read("+rule+"/**)") {
		t.Errorf("no rule of Claude Code's for it: %v", c.claudeDenies())
	}
	// The closure the gate is given says where it is.
	if got, ok := readClosure(c.word()); !ok || got.Sock != folder {
		t.Errorf("the gate's closure = %+v", got)
	}
	// And the one a turn is given.
	th := &thread{id: ownThread}
	if got := s.m.closure(th, work); got.Sock != folder {
		t.Errorf("a turn's closure names %q", got.Sock)
	}
}

// Codex's profiles and Claude Code's rules name the socket's folder (MIM-218).
func TestEachAgentsRulesCloseTheFolderOfTheSocket(t *testing.T) {
	runtimeAt(t)
	s := newSetup(t)
	s.m.opts.Home = deepHome(t)
	folder, _, ok := socketPlace(s.m.opts.Home)
	if !ok {
		t.Fatal("no place")
	}
	work := t.TempDir()
	c := closure{Home: s.m.opts.Home, Dir: work, Sock: folder}
	for _, write := range []bool{false, true} {
		files := c.codexDenies(write, codexMember{})["filesystem"].(map[string]any)
		if files[folder] != "deny" {
			t.Errorf("the profile that denies, write=%v, leaves it: %v", write, files)
		}
		for path := range c.codexGrants(write, codexMember{})["filesystem"].(map[string]any) {
			if path == folder || strings.HasPrefix(path, folder+string(filepath.Separator)) {
				t.Errorf("the profile that grants lists %s", path)
			}
		}
	}
	// A closure with no such folder adds nothing to the profile.
	if _, has := (closure{Home: c.Home, Dir: work}).codexDenies(false, codexMember{})["filesystem"].(map[string]any)[folder]; has {
		t.Error("a folder that is not the closure's is denied")
	}
}

func TestOnMacOSTheFolderIsNamedUnderBothSpellings(t *testing.T) {
	for _, tc := range []struct {
		folder string
		want   []string
	}{
		{"/var/folders/zz/abc/T/mima-1", []string{"/var/folders/zz/abc/T/mima-1", "/private/var/folders/zz/abc/T/mima-1"}},
		{"/private/var/folders/zz/abc/T/mima-1", []string{"/private/var/folders/zz/abc/T/mima-1", "/var/folders/zz/abc/T/mima-1"}},
		{"/Users/a/tmp/mima-1", []string{"/Users/a/tmp/mima-1"}},
	} {
		if got := socketNames(tc.folder, "darwin"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v", tc.folder, got)
		}
	}
	if got := socketNames("/var/run/user/1/mima-1", "linux"); len(got) != 1 {
		t.Errorf("Linux has one name: %v", got)
	}
}

func TestMacOSWithNoTMPDIRHasNoPlaceAndNeverTakesSlashTmp(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS reads TMPDIR for the socket")
	}
	t.Setenv("TMPDIR", "")
	if dirs := systemRuntimeDirs(); len(dirs) != 0 {
		t.Errorf("places %v", dirs)
	}
}
