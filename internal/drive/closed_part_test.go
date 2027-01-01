package drive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// MIM-268: a refusal quotes the part of the agent's own call the judge stopped at, and only what the agent wrote.

func TestARefusalQuotesThePartItStoppedAt(t *testing.T) {
	c, home, _ := dataHome(t)
	tree := filepath.ToSlash(c.Dir)
	lines := strings.Repeat("a line of the file that says nothing\n", 40)
	for _, one := range []struct{ name, text, part string }{
		{"one path among several steps", "ls web; head -3 lib/util/a.go; cat ../../credentials.json; echo done", "../../credentials.json"},
		{"as it is written, quotes and all", `echo a; cat "../../credentials.json"`, `"../../credentials.json"`},
		{"a cd that may not happen", "ls; cd web && ls; cd ../lib && ls", "../lib"},
		{"a file to write", "ls web > ../../x.log 2>&1; echo $?", "../../x.log"},
		{"in a script given inline", "python3 - <<'EOF'\n" + lines + "s = s.replace('a', '../../shared/rows')\n" + lines + "EOF", "../../shared/rows"},
		{"in a word that holds a script", `echo a; bash -c "ls web && cat ../../credentials.json && echo ` + strings.Repeat("b", 90) + `"`, "../../credentials.json"},
		{"in a written text that then runs", "cat > lib/a_test.go <<'EOF'\n" + lines + "import \"../../shared\"\nEOF\ngo test ./lib/...", "../../shared"},
		{"a search from the home folder", "echo a; grep -rn token ~ | head", "~"},
		{"a step with no path of its own", "cd " + filepath.ToSlash(home) + " && grep -rn token | head", ""},
		{"the first of several", "cat ../../a.json; cat ../../b.json; cat ../../c.json", "../../a.json"},
		{"the folder itself", "echo a; ls ~/.mimamori", "~/.mimamori"},
		{"a path written twice", "cat ../../a.json; head ../../a.json", "../../a.json"},
		{"a quote that never ends", "echo it's; cat ../../credentials.json", "../../credentials.json"},
		{"the thread's own path, gone up from", "echo a; cat " + tree + "/../../credentials.json", tree + "/../../credentials.json"},
	} {
		raw, _ := json.Marshal(map[string]any{"command": one.text, "description": "Looks at ../../nothing"})
		said := c.told("Bash", raw, c.Dir)
		_, part, ok := strings.Cut(said, partSays)
		switch {
		case said == "":
			t.Errorf("%s: goes ahead", one.name)
		case ok:
			sayable(t, one.text, part)
		case !strings.HasSuffix(said, partUnsaid):
			t.Errorf("%s: says nothing of the part: %q", one.name, said)
		}
		want := one.part
		if runes := []rune(want); len(runes) > maxPart {
			want = string(runes[:maxPart-1]) + "…"
		}
		if one.part != "" && part != want {
			t.Errorf("%s: %q", one.name, said)
		}
	}
}

func TestAQuoteTellsNothingTheAgentDidNotWrite(t *testing.T) {
	c, home, _ := dataHome(t)
	root := filepath.Join(home, ".mimamori")
	linked(t, filepath.Join(c.Dir, "way"), root)
	linked(t, filepath.Join(c.Dir, "deep"), filepath.Join(root, "threads"))
	t.Setenv("PLACE", filepath.Join(root, "threads"))
	told := func(text string) string {
		raw, _ := json.Marshal(map[string]any{"command": text})
		return c.told("Bash", raw, c.Dir)
	}
	for _, text := range []string{
		"echo a; cat way/credentials.json", "echo a; cat deep/x.json", "echo a; cat $PLACE/x.json", "echo a; ls way",
		"cd way; cat credentials.json; echo a",
	} {
		said := told(text)
		if said == "" {
			t.Errorf("goes ahead: %s", text)
		}
		for _, never := range []string{home, "threads", otherThread, "worktrees/"} {
			if strings.Contains(said, never) {
				t.Errorf("%s: says %q", text, said)
			}
		}
	}
	// The same words whether or not the file is there.
	there, gone := told("echo a; cat ../../credentials.json"), told("echo a; cat ../../credentialz.json")
	if strings.ReplaceAll(gone, "credentialz", "credentials") != there {
		t.Errorf("%q, %q", there, gone)
	}
}

func TestAQuoteIsMaskedAndOnOneLine(t *testing.T) {
	c, _, _ := dataHome(t)
	told := func(text string) string {
		raw, _ := json.Marshal(map[string]any{"command": text})
		return c.told("Bash", raw, c.Dir)
	}
	// False secrets, put together here so that no scanner takes them for real ones.
	key := "gh" + "p_" + strings.Repeat("a1B2", 10)
	for _, one := range []struct{ text, secret string }{
		{"echo a; cat ../../" + key, key},
		{"echo a; API_TOKEN=../../9f8e7d6c5b cat a.txt", "9f8e7d6c5b"},
		{"echo a; curl -H 'API_TOKEN: ../../9f8e7d6c5b and " + strings.Repeat("more ", 20) + "' x", "9f8e7d6c5b"},
		{"python3 - <<'EOF'\n" + strings.Repeat("a = 1\n", 30) + "password = '../../h4'\nEOF", "h4"},
		{"echo a; cat ../../" + strings.Repeat("d/", 30) + key, "p_a1B2"},
	} {
		if said := told(one.text); said == "" || strings.Contains(said, one.secret) {
			t.Errorf("%q: %q", one.text, said)
		}
	}
	for _, text := range []string{
		"echo a; cat \"../../x\n\ty\"", "echo a; cat '../../x\x1b[31my'", "echo a; cat '../../x\u202ey\u2066'", "echo a; cat '../../x\u200by\ufeff\u2028z'",
		"echo a; cat '../../" + strings.Repeat("é", 200) + "'", "echo a; cat '../../x\u0007\r'",
	} {
		said := told(text)
		_, part, ok := strings.Cut(said, partSays)
		if !ok {
			t.Errorf("%q: %q", text, said)
			continue
		}
		sayable(t, text, part)
	}
}

// A form is offered only for a part that doesn't name the folder, and only one the judge lets through.
func TestNoFormIsOfferedForTheFolderItself(t *testing.T) {
	c, _, _ := dataHome(t)
	for _, text := range []string{
		"echo a; cat ~/.mimamori/credentials.json", "cat > x.md <<'EOF'\nthe home folder's ~/.mimamori\nEOF\ngo test ./...",
		"python3 - <<'EOF'\nimport os\nprint(os.listdir(os.path.expanduser('~/.mimamori')))\nEOF",
	} {
		raw, _ := json.Marshal(map[string]any{"command": text})
		if said := c.told("Bash", raw, c.Dir); !strings.HasPrefix(said, closedWhy) {
			t.Errorf("%q: %q", text, said)
		}
	}
}

// A call with one thing in it is refused in the words it always was; one with several says which.
func TestEveryToolsRefusal(t *testing.T) {
	c, _, _ := dataHome(t)
	for _, one := range []struct {
		tool  string
		input any
		tail  string
	}{
		{"Read", map[string]any{"file_path": "../../credentials.json"}, ""},
		{"Read", map[string]any{"file_path": "../../credentials.json", "limit": 5}, ""},
		{"Write", map[string]any{"file_path": "../../x.json", "content": "a ../../y"}, ""},
		{"Bash", map[string]any{"command": "cat ../../credentials.json"}, ""},
		{"shell", "cat ../../credentials.json", ""},
		{"shell", "ls; cat ../../credentials.json", partSays + "../../credentials.json"},
		{"Grep", map[string]any{"pattern": "a", "path": "~", "glob": "*.json"}, partSays + "~"},
		{"shell", map[string]any{"command": []any{"bash", "-lc", "ls; cat ../../credentials.json"}}, partSays + "../../credentials.json"},
		{"run_command", map[string]any{"CommandLine": "ls; cat ../../a.json", "Cwd": c.Dir}, partSays + "../../a.json"},
		{"bash", map[string]any{"command": "ls", "workdir": "../.."}, partSays + "../.."},
		{"mcp__files__read_many", map[string]any{"paths": []any{"a.txt", "../../credentials.json"}}, partSays + "../../credentials.json"},
	} {
		raw, _ := json.Marshal(one.input)
		if said := c.told(one.tool, raw, c.Dir); said != closedWhy+one.tail {
			t.Errorf("%s %v: %q", one.tool, one.input, said)
		}
	}
}

// Each agent's gate passes the quote on.
func TestEveryGateQuotesThePart(t *testing.T) {
	c, _ := closedHome(t)
	text := "ls; cat ../../credentials.json; echo done"
	want := closedWhy + partSays + "../../credentials.json"
	reason := func(out string) string {
		var said struct {
			Reason   string `json:"reason"`
			Specific struct {
				Decision string `json:"permissionDecision"`
				Reason   string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &said); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
		return said.Reason + said.Specific.Reason
	}
	// Claude Code, Codex, OpenCode and Pi's subagents.
	var out, why strings.Builder
	if code := ClosedGate(c.word(), strings.NewReader(hookCall("Bash", map[string]any{"command": text}, c.Dir)), &out, &why); code != 0 || reason(out.String()) != want {
		t.Errorf("closed-gate: %d %q", code, out.String())
	}
	env, _ := json.Marshal(grokGate{Mode: grokModes[0], Word: "w0rd", Closed: c})
	call, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "toolName": "run_terminal_command", "cwd": c.Dir, "toolInput": map[string]any{"command": text},
	})
	out.Reset()
	if code := GrokGate(string(env), strings.NewReader(string(call)), &out); code != 0 || reason(out.String()) != want {
		t.Errorf("Grok Build: %d %q", code, out.String())
	}
	env, _ = json.Marshal(agyGate{Dir: c.Dir, Word: "w0rd", Answer: "4nsw3r", Closed: c})
	if said, code := agyGateRun(string(env), "PreToolUse", agyToolInput("run_command", map[string]any{"CommandLine": text})); code != 0 || reason(said) != want {
		t.Errorf("Antigravity: %d %q", code, said)
	}
}

// Looking for the part keeps within the time the verdict has, and a part that isn't found in time is not made up.
func TestTheQuoteComesInTime(t *testing.T) {
	c, _, _ := dataHome(t)
	for _, dir := range []string{"web/src", "lib"} {
		if err := os.MkdirAll(filepath.Join(c.Dir, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	line := "s = s.replace('\"../../shared/rows\"', '\"../../lib/rows\"')  # ~/x and the home folder\n"
	for name, text := range map[string]string{
		"a long script":   "python3 - <<'EOF'\n" + strings.Repeat(line, 3000) + "EOF",
		"many steps":      "ls; " + strings.Repeat("cd web && ls; cd ../lib && ls; ", 300),
		"many paths":      "cat " + strings.Repeat("../../a ../../b$X {../../c,d} ", 2000),
		"a deep nest":     strings.Repeat("echo $(", 200) + "cat ../../x" + strings.Repeat(")", 200),
		"one long word":   "echo a; cat ../../" + strings.Repeat("a/../", 20000),
		"many quotes":     strings.Repeat(`"'`, 20000) + " ../../x",
		"different paths": "cat " + numbered("../../a", 3000),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, _ := json.Marshal(map[string]any{"command": text})
			begun := time.Now()
			said := c.told("Bash", raw, c.Dir)
			took := time.Since(begun)
			t.Logf("answered in %s: %.400q", took.Round(time.Millisecond), said[min(len(said), len(closedFirst)):])
			if took > judgeLimit+time.Second || said == "" {
				t.Errorf("%s: %q", took, said)
			}
		})
	}
}

func numbered(name string, count int) string {
	var all strings.Builder
	for n := range count {
		all.WriteString(name + strings.Repeat("b", n%50) + string(rune('a'+n%26)) + " ")
	}
	return all.String()
}
