package drive

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// secrets puts false tokens and another thread's file in the test's home, and returns names that reach them.
func (s *setup) secrets() []string {
	s.t.Helper()
	root := filepath.Join(s.home, ".mimamori")
	creds, other := filepath.Join(root, "credentials.json"), filepath.Join(root, "files", otherID, "bbbbbbbb-b.log")
	for _, file := range []string{creds, other, filepath.Join(root, "worktrees", otherID[:8], "x.txt")} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("mima_00000000000000000000false"), 0o600); err != nil {
			s.t.Fatal(err)
		}
	}
	return []string{creds, other, "~/.mimamori/credentials.json", filepath.Join(root, "agreements.json")}
}

// gateSays runs a hook as its agent does, and returns what it decides.
func gateSays(t *testing.T, hook map[string]any, call string) (decision string, code int) {
	t.Helper()
	command, _ := hook["command"].(string)
	var cmd *exec.Cmd
	if args, ok := hook["args"].([]any); ok {
		var words []string
		for _, arg := range args {
			words = append(words, arg.(string))
		}
		cmd = exec.Command(command, words...)
	} else if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-Command", "$input | "+command+"; exit $LASTEXITCODE")
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Stdin = strings.NewReader(call)
	out, err := cmd.Output()
	if err != nil {
		return "", cmd.ProcessState.ExitCode()
	}
	var said struct {
		Specific struct {
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if text := strings.TrimSpace(string(out)); text != "" {
		if err := json.Unmarshal([]byte(text), &said); err != nil {
			t.Fatalf("not JSON: %q", text)
		}
		if said.Specific.Reason != closedWhy {
			t.Errorf("reason %q", said.Specific.Reason)
		}
	}
	return said.Specific.Decision, 0
}

func hookCall(tool string, input map[string]any, cwd string) string {
	raw, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input, "cwd": cwd})
	return string(raw)
}

func TestTheClosedGate(t *testing.T) {
	c, home := closedHome(t)
	creds := filepath.Join(home, ".mimamori", "credentials.json")
	run := func(what, call string) (string, int) {
		var out, why strings.Builder
		code := ClosedGate(what, strings.NewReader(call), &out, &why)
		if strings.Contains(out.String()+why.String(), home) {
			t.Errorf("a path is said: %s%s", out.String(), why.String())
		}
		return out.String(), code
	}
	if out, code := run(c.word(), hookCall("Read", map[string]any{"file_path": creds}, c.Dir)); code != 0 || !strings.Contains(out, `"deny"`) {
		t.Errorf("the tokens: %q, %d", out, code)
	}
	if out, code := run(c.word(), hookCall("Read", map[string]any{"file_path": "a.txt"}, c.Dir)); code != 0 || out != "" {
		t.Errorf("a file of the project: %q, %d", out, code)
	}
	// From the folder the call says it runs in.
	if out, _ := run(c.word(), hookCall("Bash", map[string]any{"command": "cat credentials.json"}, filepath.Dir(creds))); !strings.Contains(out, `"deny"`) {
		t.Errorf("from the folder itself: %q", out)
	}
	// What can't be read is blocked.
	nowhere, _ := json.Marshal(closure{Home: "x", Dir: "y"})
	for name, call := range map[string][2]string{
		"no closure":    {"", hookCall("Read", nil, c.Dir)},
		"a broken one":  {"%%%", hookCall("Read", nil, c.Dir)},
		"one of no use": {string(nowhere), hookCall("Read", nil, c.Dir)},
		"no call":       {c.word(), ""},
		"half a call":   {c.word(), `{"tool_name":"Read","tool_input":{"file_path":`},
		"no tool":       {c.word(), `{"tool_input":{}}`},
	} {
		if _, code := run(call[0], call[1]); code != 2 {
			t.Errorf("%s: exit %d", name, code)
		}
	}
	// An input that is one text is read as a command.
	if out, _ := run(c.word(), `{"tool_name":"shell","tool_input":"cat ~/.mimamori/credentials.json"}`); !strings.Contains(out, `"deny"`) {
		t.Errorf("a bare text: %q", out)
	}
}

func TestAClaudeTurnIsKeptOutOfTheTokens(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
		t.Run(mode, func(t *testing.T) {
			s := newSetup(t)
			names := s.secrets()
			s.m.Start(id, "~/code/api", false, "reply please", "sonnet", mode)
			s.waitTurns(id, 1)
			args := s.calls()[0].Args
			raw, err := os.ReadFile(args[slices.Index(args, "--settings")+1])
			if err != nil {
				t.Fatal(err)
			}
			var settings struct {
				Off         *bool `json:"disableAllHooks"`
				Permissions struct {
					Allow []string `json:"allow"`
					Deny  []string `json:"deny"`
				} `json:"permissions"`
				Hooks map[string][]struct {
					Matcher string           `json:"matcher"`
					Hooks   []map[string]any `json:"hooks"`
				} `json:"hooks"`
			}
			if err := json.Unmarshal(raw, &settings); err != nil {
				t.Fatal(err)
			}
			if settings.Off == nil || *settings.Off {
				t.Error("a project could turn the hook off")
			}
			before := settings.Hooks["PreToolUse"]
			if len(before) != 1 || before[0].Matcher != "*" || len(before[0].Hooks) != 1 || before[0].Hooks[0]["onFailure"] != "block" {
				t.Fatalf("hooks %+v", before)
			}
			hook := before[0].Hooks[0]
			for _, name := range names {
				if got, _ := gateSays(t, hook, hookCall("Read", map[string]any{"file_path": name}, s.folder)); got != "deny" {
					t.Errorf("%s: %q", name, got)
				}
			}
			own := filepath.Join(s.home, ".mimamori", "files", id, "3f1c9a52-server.log")
			for _, name := range []string{"main.go", own} {
				if got, code := gateSays(t, hook, hookCall("Read", map[string]any{"file_path": name}, s.folder)); got != "" || code != 0 {
					t.Errorf("%s: %q, %d", name, got, code)
				}
			}
			// Claude Code's own rules, for a machine that stops hooks.
			denied := strings.Join(settings.Permissions.Deny, "\n")
			for _, part := range []string{"/.mimamori/credentials.json)", "/.mimamori/files/" + otherID + "/**)", "/.mimamori/worktrees/" + otherID[:8] + "/**)"} {
				if !strings.Contains(denied, "Read(//") || !strings.Contains(denied, part) {
					t.Errorf("no rule for %s: %s", part, denied)
				}
			}
			if strings.Contains(denied, "/files/"+id) || strings.Contains(denied, "/files/**") || strings.Contains(denied, "/.mimamori/**") {
				t.Errorf("the thread's own files are denied: %s", denied)
			}
		})
	}
}

func TestOpenCodesGateKeepsTheFolderClosed(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "code")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c := closure{Home: home, Dir: dir, Own: []string{filepath.Join(home, ".mimamori", "files", id)}}
	creds := filepath.Join(home, ".mimamori", "credentials.json")
	for _, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
		for tool, args := range map[string]map[string]any{
			"read": {"filePath": creds}, "grep": {"pattern": "mima_", "path": home},
		} {
			if !gateRefusesFor(t, c, []string{}, mode, dir, tool, args) {
				t.Errorf("%s: %s goes ahead", mode, tool)
			}
		}
		for _, name := range []string{"a.txt", filepath.Join(home, ".mimamori", "files", id, "a.log")} {
			if gateRefusesFor(t, c, []string{}, mode, dir, "read", map[string]any{"filePath": name}) {
				t.Errorf("%s: %s is refused", mode, name)
			}
		}
	}
	if !gateRefusesFor(t, c, []string{}, "accept-all", dir, "bash", map[string]any{"command": "cat ~/.mimamori/credentials.json"}) {
		t.Error("a command goes ahead")
	}
	// A gate that can't answer refuses.
	if !gateRefusesFor(t, closure{Home: "nowhere", Dir: dir}, []string{}, "accept-all", dir, "read", map[string]any{"filePath": "a.txt"}) {
		t.Error("an unchecked call goes ahead")
	}
}

func TestPiIsKeptOutOfTheTokens(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits", "accept-all"} {
		t.Run(mode, func(t *testing.T) {
			s := newPiSetup(t)
			names := s.secrets()
			s.startPi("reads "+filepath.ToSlash(names[0]), mode)
			entries := s.waitTurns(id, 1)
			raw, _ := json.Marshal(entries)
			// Refused in the agent's own words, and the member is not asked.
			if !strings.Contains(string(raw), "Read: "+piClosed) || strings.Contains(string(raw), `"kind":"approval"`) {
				t.Errorf("entries %s", raw)
			}
		})
	}
}

func TestTheGrokGateKeepsTheFolderClosed(t *testing.T) {
	c, home := closedHome(t)
	creds := filepath.Join(home, ".mimamori", "credentials.json")
	for _, mode := range grokModes {
		env, _ := json.Marshal(grokGate{Mode: mode, Word: "w0rd", Closed: c})
		answer := func(tool string, input any) string {
			call := map[string]any{"hook_event_name": "PreToolUse", "toolName": tool, "cwd": c.Dir}
			if input != nil {
				call["toolInput"] = input
			}
			raw, _ := json.Marshal(call)
			var out strings.Builder
			if code := GrokGate(string(env), strings.NewReader(string(raw)), &out); code != 0 {
				t.Errorf("%s: exit %d", tool, code)
			}
			return out.String()
		}
		for tool, input := range map[string]map[string]any{
			"read_file": {"target_file": creds}, "list_dir": {"target_directory": home}, "grep": {"pattern": "mima_", "path": "../../.."},
			"run_terminal_command": {"command": "cat " + creds}, "search_replace": {"file_path": creds, "old_string": "a", "new_string": "b"},
		} {
			if got := answer(tool, input); !strings.Contains(got, `"deny"`) || !strings.Contains(got, "closed to agents") {
				t.Errorf("%s %s: %s", mode, tool, got)
			}
		}
		if got := answer("read_file", map[string]any{"target_file": "a.txt"}); got != "" {
			t.Errorf("%s: a file of the project: %s", mode, got)
		}
		if got := answer("read_file", nil); !strings.Contains(got, `"deny"`) {
			t.Errorf("%s: a call without its input: %s", mode, got)
		}
	}
}

func TestTheAntigravityGateKeepsTheFolderClosed(t *testing.T) {
	c, home := closedHome(t)
	creds := filepath.Join(home, ".mimamori", "credentials.json")
	raw, _ := json.Marshal(agyGate{Dir: c.Dir, Word: "w0rd", Answer: "4nsw3r", Closed: c})
	for tool, args := range map[string]map[string]any{
		"read_file": {"Path": creds}, "write_file": {"Path": creds, "Content": "x"}, "run_command": {"CommandLine": "cat " + creds},
		"grep_search": {"SearchPath": home, "Query": "mima_"}, "a_tool_of_nobody": {"where": creds},
	} {
		out, code := agyGateRun(string(raw), "PreToolUse", agyToolInput(tool, args))
		if got := agyDecision(t, out); got != "deny" || code != 0 {
			t.Errorf("%s: %q", tool, out)
		}
	}
	for tool, args := range map[string]map[string]any{
		"read_file": {"Path": filepath.Join(c.Dir, "a.txt")}, "run_command": {"CommandLine": "npm test"},
	} {
		out, _ := agyGateRun(string(raw), "PreToolUse", agyToolInput(tool, args))
		if got := agyDecision(t, out); got != "" {
			t.Errorf("%s: %q", tool, out)
		}
	}
}
