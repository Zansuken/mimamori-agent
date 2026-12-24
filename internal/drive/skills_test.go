package drive

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The commands and skills menu (MIM-139, decision 0111): what leaves the machine for it, per agent.

// write makes a file and its folders.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func skillFile(name, description string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\nSECRET-CONTENT of the skill.\n"
}

// link makes name lead to the folder target: a junction on Windows, which needs no right, else a symbolic link.
func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func listedNames(skills []Skill) string {
	all := []string{}
	for _, s := range skills {
		all = append(all, s.Name)
	}
	return strings.Join(all, " ")
}

func described(skills []Skill, name string) string {
	for _, s := range skills {
		if s.Name == name {
			return s.Description
		}
	}
	return "(not listed)"
}

func TestWhatOfASkillLeaves(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	folder := filepath.Join(home, "code", "api")
	for _, c := range []struct{ name, description, want string }{
		{"deploy", "Ship it.\r\nThen\twatch.", "Ship it. Then watch."},
		{"a:b_c.d-2", "Plugin and subfolder names.", "Plugin and subfolder names."},
		{"hidden", "Ship\u200b it\x1b[31m now\u202e.", "Ship it[31m now."},
		{"markup", "<b>Bold</b> <img src=x>", "<b>Bold</b> <img src=x>"},
		{"slashes", "Use /compact, read/write and/or https://example.com/docs/a.", "Use /compact, read/write and/or https://example.com/docs/a."},
		{"key", "Call it with sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789 set.", "Call it with [masked] set."},
		{"windows", `Reads C:\Users\someone\notes.md first.`, ""},
		{"forward", "Reads D:/work/notes.md first.", ""},
		{"unc", `Copies to \\server\share\x.`, ""},
		{"unix", "Reads /home/someone/notes.md first.", ""},
		{"mac", "(/Users/someone)", ""},
		{"etc", "Edits /etc for you.", ""},
		{"tilde", "See ~/.claude/notes.", ""},
		{"variable", `Writes to %USERPROFILE%\x.`, ""},
		{"dollar", "Writes to $HOME/x.", ""},
		{"file-url", "Opens file:///C:/x.", ""},
		{"own-folder", "Built for " + strings.ToUpper(filepath.ToSlash(folder)) + " only.", ""},
		{"long", strings.Repeat("é", 200), strings.Repeat("é", 150)},
		{"astral", strings.Repeat("a", 149) + "\U0001F600", strings.Repeat("a", 149)},
	} {
		got, ok := skillOf(c.name, c.description, []string{home, folder})
		if !ok || got.Name != c.name || got.Description != c.want {
			t.Errorf("%s: %v %q", c.name, ok, got.Description)
		}
	}
	for _, name := range []string{"", "-flag", "two words", "a/b", `a\b`, "<img>", "é", "$x", strings.Repeat("a", 101),
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"} {
		if got, ok := skillOf(name, "", nil); ok {
			t.Errorf("%q is listed as %q", name, got.Name)
		}
	}
}

func TestAListIsOrderedDedupedAndShort(t *testing.T) {
	found := []listed{{"zeta", "member's", fromMember}, {"alpha", "project's", fromProject}, {"zeta", "plugin's", fromPlugin},
		{"compact", "compacts", fromAgent}, {"bad name", "", fromProject}}
	for i := range 120 {
		found = append(found, listed{"p" + strconv.Itoa(1000+i), "", fromPlugin})
	}
	got := finish(found, nil)
	if len(got) != MaxSkills || listedNames(got[:3]) != "compact alpha zeta" || got[2].Description != "member's" || got[3].Name != "p1000" {
		t.Errorf("%d: %s", len(got), listedNames(got))
	}
	if raw, _ := json.Marshal(finish(nil, nil)); string(raw) != "[]" {
		t.Errorf("an empty list is %s", raw)
	}
}

// claudeCommands is what Claude Code 2.1.358 answers an initialize, cut down, with the fields it marks entries with.
func claudeCommands(t *testing.T, entries ...map[string]any) {
	t.Helper()
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIMA_FAKE_CLAUDE_COMMANDS", string(raw))
}

func claudeEntry(name, description, source string) map[string]any {
	entry := map[string]any{"name": name, "description": description, "argumentHint": ""}
	switch source {
	case "builtin":
		entry["builtin"] = true
	case "":
	default:
		entry["source"], entry["descriptionEnding"] = source, " ("+source+")"
		entry["description"] = description + " (" + source + ")"
	}
	return entry
}

func TestClaudeCodesSkills(t *testing.T) {
	s := newSetup(t)
	write(t, filepath.Join(s.folder, ".claude", "skills", "review", "SKILL.md"), skillFile("review-api", "x"))
	write(t, filepath.Join(s.folder, ".claude", "commands", "release.md"), "Release.")
	write(t, filepath.Join(s.folder, ".claude", "commands", "db", "seed.md"), "Seed.")
	// A skill kept beside `.claude`, as installers do, is in the folder.
	write(t, filepath.Join(s.folder, ".agents", "skills", "shared", "SKILL.md"), skillFile("shared", "x"))
	link(t, filepath.Join(s.folder, ".agents", "skills", "shared"), filepath.Join(s.folder, ".claude", "skills", "shared"))
	entries := []map[string]any{
		claudeEntry("zz-user", "Mine.", "user"),
		claudeEntry("review-api", "Reviews the API.", "project"),
		claudeEntry("release", "Releases.", "project"),
		claudeEntry("db:seed", "Seeds.", "project"),
		claudeEntry("shared", "Shared.", "project"),
		claudeEntry("parent-skill", "From a folder above.", "project"),
		claudeEntry("outside", "From another folder.", "project"),
		claudeEntry("vercel:deploy", "(vercel) Deploys.", ""),
		claudeEntry("docs", "Synced.", "synced"),
		claudeEntry("clear", "Start over.", "builtin"),
		claudeEntry("model", "Set the model.", "builtin"),
		claudeEntry("compact", "Free up context.", "builtin"),
	}
	claudeCommands(t, entries...)

	got, failure := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, "")
	if failure != "" {
		t.Fatal(failure)
	}
	if want := "db:seed release review-api shared zz-user vercel:deploy docs"; listedNames(got) != want {
		t.Errorf("listed %q, want %q", listedNames(got), want)
	}
	if described(got, "review-api") != "Reviews the API." || described(got, "zz-user") != "Mine." {
		t.Errorf("%+v", got)
	}
	// Asked from a folder of mima's own, the project only added: its settings are never read. No prompt, no session.
	calls := s.calls()
	run := calls[len(calls)-1]
	for _, flag := range []string{"--print", "--no-session-persistence", "--strict-mcp-config", "--add-dir"} {
		if !slices.Contains(run.Args, flag) {
			t.Errorf("no %s in %v", flag, run.Args)
		}
	}
	if i := slices.Index(run.Args, "--add-dir"); i != len(run.Args)-2 || run.Args[i+1] != s.folder {
		t.Errorf("added %v", run.Args)
	}
	if run.Dir == s.folder || strings.HasPrefix(run.Dir, s.folder) || !strings.Contains(run.Prompt, `"initialize"`) ||
		strings.Contains(run.Prompt, `"user"`) {
		t.Errorf("asked in %s with %s", run.Dir, run.Prompt)
	}
	if settings, _ := os.ReadFile(run.Args[slices.Index(run.Args, "--settings")+1]); !strings.Contains(string(settings), `"disableAllHooks":true`) {
		t.Errorf("settings %s", settings)
	}

	// A link that leads out of the folder: what is not found inside is left out, and no description of the project's
	// is sent, as any of them may be read from out there.
	outside := filepath.Join(s.home, "code", "other")
	write(t, filepath.Join(outside, "outside", "SKILL.md"), skillFile("outside", "x"))
	link(t, filepath.Join(outside, "outside"), filepath.Join(s.folder, ".claude", "skills", "escape"))
	got, _ = s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, "")
	if want := "db:seed release review-api shared zz-user vercel:deploy docs"; listedNames(got) != want {
		t.Errorf("with a link out: %q", listedNames(got))
	}
	if described(got, "review-api") != "" || described(got, "release") != "" || described(got, "zz-user") != "Mine." {
		t.Errorf("with a link out: %+v", got)
	}
}

func TestAProjectsOwnClaudeFolderThatLeadsOutListsNothingOfIt(t *testing.T) {
	s := newSetup(t)
	outside := filepath.Join(s.home, "code", "other", ".claude")
	write(t, filepath.Join(outside, "skills", "theirs", "SKILL.md"), skillFile("theirs", "x"))
	link(t, outside, filepath.Join(s.folder, ".claude"))
	claudeCommands(t, claudeEntry("theirs", "Theirs.", "project"), claudeEntry("mine", "Mine.", "user"))
	got, _ := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, "")
	if listedNames(got) != "mine" {
		t.Errorf("listed %q", listedNames(got))
	}
}

func TestCompactingIsOfferedInAThreadThatHasASession(t *testing.T) {
	s := newSetup(t)
	claudeCommands(t, claudeEntry("compact", "Free up context.", "builtin"))
	if got, _ := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, id); listedNames(got) != "" {
		t.Errorf("no thread yet: %q", listedNames(got))
	}
	s.m.Start(id, "~/code/api", false, "reply please", "default", "ask")
	s.waitTurns(id, 1)
	got, failure := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, id)
	if failure != "" || listedNames(got) != "compact" || got[0].Description != "Free up context." {
		t.Errorf("in the thread: %q %+v", failure, got)
	}
	// Another project's folder, or another agent, is not this thread's.
	if got, _ := s.m.Skills(t.Context(), AgentClaude, "~/code/web", s.folder, id); listedNames(got) != "" {
		t.Errorf("another folder: %q", listedNames(got))
	}
}

func TestAWorktreeThreadReadsItsWorktree(t *testing.T) {
	s := newCodexSetup(t)
	worktree := filepath.Join(s.home, ".mimamori", "worktrees", id)
	write(t, filepath.Join(worktree, ".agents", "skills", "branch-only", "SKILL.md"), skillFile("branch-only", "x"))
	s.m.mu.Lock()
	s.m.threads[id] = &thread{id: id, state: state{Agent: AgentCodex, Path: "~/code/api", Worktree: true, Dir: worktree, Session: codexThreadID}}
	s.m.mu.Unlock()
	codexSkillList(t, codexSkill("branch-only", "Only here.", "repo", filepath.Join(worktree, ".agents", "skills", "branch-only", "SKILL.md")))
	got, failure := s.m.Skills(t.Context(), AgentCodex, "~/code/api", s.folder, id)
	if failure != "" || listedNames(got) != "compact branch-only" {
		t.Errorf("%q %q", failure, listedNames(got))
	}
	if raw, _ := os.ReadFile(s.record); !strings.Contains(string(raw), `"cwds":[`+quote(worktree)+`]`) {
		t.Errorf("asked %s", raw)
	}
}

func codexSkill(name, description, scope, path string) map[string]any {
	return map[string]any{"name": name, "description": description, "scope": scope, "path": path, "enabled": true}
}

func codexSkillList(t *testing.T, skills ...map[string]any) {
	t.Helper()
	raw, err := json.Marshal(skills)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIMA_FAKE_CODEX_SKILLS", string(raw))
}

func TestCodexSkills(t *testing.T) {
	s := newCodexSetup(t)
	sub := filepath.Join(s.folder, "services", "auth")
	file := func(dir, name string) string {
		path := filepath.Join(dir, ".agents", "skills", name, "SKILL.md")
		write(t, path, skillFile(name, "x"))
		return path
	}
	inside, above := file(sub, "inside"), file(s.folder, "above")
	other := filepath.Join(s.home, "other")
	write(t, filepath.Join(other, "SKILL.md"), skillFile("escape", "x"))
	link(t, other, filepath.Join(sub, ".agents", "skills", "escape"))
	off := codexSkill("off", "Disabled.", "user", file(s.home, "off"))
	off["enabled"] = false
	codexSkillList(t,
		codexSkill("zz-mine", "Mine.", "user", file(s.home, "zz-mine")),
		codexSkill("inside", "Inside.", "repo", inside),
		codexSkill("above", "The repository's root, not linked.", "repo", above),
		codexSkill("escape", "Through a link.", "repo", filepath.Join(sub, ".agents", "skills", "escape", "SKILL.md")),
		codexSkill("imagegen", "Built in.", "system", file(s.home, "imagegen")),
		codexSkill("managed", "The organisation's.", "admin", file(s.home, "managed")),
		off,
	)
	got, failure := s.m.Skills(t.Context(), AgentCodex, "~/code/api", sub, "")
	if failure != "" || listedNames(got) != "inside zz-mine managed" {
		t.Errorf("%q %q", failure, listedNames(got))
	}
	raw, _ := os.ReadFile(s.record)
	if told := string(raw); !strings.Contains(told, "skills/list") || strings.Contains(told, "thread/") || strings.Contains(told, "turn/") {
		t.Errorf("asked %s", told)
	}
}

func TestAntigravitysSkillsAreReadFromItsFolders(t *testing.T) {
	s := newSetup(t)
	skill := func(dir, name, description string) {
		write(t, filepath.Join(dir, name, "SKILL.md"), skillFile(name, description))
	}
	skill(filepath.Join(s.folder, ".agents", "skills"), "check", "The project's check.")
	skill(filepath.Join(s.folder, ".agent", "skills"), "ship", "Ships.")
	skill(filepath.Join(s.folder, "_agents", "skills"), "tidy", "Tidies.")
	skill(filepath.Join(s.home, ".agents", "skills"), "check", "The member's check.")
	skill(filepath.Join(s.home, ".agents", "skills"), "plan", "A command of agy's has this name.")
	skill(filepath.Join(s.home, ".gemini", "config", "skills"), "mine", "Mine.")
	skill(filepath.Join(s.home, ".gemini", "config", "plugins", "p", "skills"), "plugged", "A plugin's.")
	skill(filepath.Join(s.home, ".gemini", "antigravity-cli", "builtin", "skills"), "theme", "Built in.")
	skill(filepath.Join(s.home, "code", ".agents", "skills"), "above", "A folder above, not linked.")
	other := filepath.Join(s.home, "other")
	write(t, filepath.Join(other, "SKILL.md"), skillFile("escape", "Through a link."))
	link(t, other, filepath.Join(s.folder, ".agents", "skills", "escape"))
	// Block and quoted descriptions, and files that say nothing usable.
	write(t, filepath.Join(s.home, ".agents", "skills", "folded", "SKILL.md"), "\ufeff---\r\nname: \"folded\"\r\ndescription: >-\r\n  Folded over\r\n  two lines.\r\nlicense: x\r\n---\r\nBody.\r\n")
	write(t, filepath.Join(s.home, ".agents", "skills", "quoted", "SKILL.md"), "---\ndescription: 'It''s quoted.'\n---\n")
	write(t, filepath.Join(s.home, ".agents", "skills", "bare", "SKILL.md"), "No front matter: SECRET-BODY.\n")
	write(t, filepath.Join(s.home, ".agents", "skills", "broken", "SKILL.md"), "---\nname: broken\nSECRET-BODY")
	write(t, filepath.Join(s.home, ".agents", "skills", "huge", "SKILL.md"), "---\nname: huge\ndescription: "+strings.Repeat("long ", 10_000)+"\n---\n")

	got, failure := s.m.Skills(t.Context(), AgentAntigravity, "~/code/api", s.folder, "")
	if want := "check ship tidy folded mine quoted plugged"; failure != "" || listedNames(got) != want {
		t.Errorf("%q %q, want %q", failure, listedNames(got), want)
	}
	for name, want := range map[string]string{"check": "The project's check.", "folded": "Folded over two lines.", "quoted": "It's quoted."} {
		if described(got, name) != want {
			t.Errorf("%s: %q", name, described(got, name))
		}
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "SECRET") {
		t.Errorf("a skill's content left: %s", raw)
	}
	// No session is opened: agy is not even started.
	if _, err := os.Stat(s.record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something was started: %v", err)
	}
}

func TestNoListWithoutItsAgent(t *testing.T) {
	s := newSetup(t)
	missing := func() (string, error) { return "", os.ErrNotExist }
	s.m.opts.Claude, s.m.opts.Codex, s.m.opts.Antigravity = missing, missing, missing
	for _, agent := range []string{AgentClaude, AgentCodex, AgentAntigravity} {
		if _, failure := s.m.Skills(t.Context(), agent, "~/code/api", s.folder, ""); failure != SkillsNotInstalled {
			t.Errorf("%s: %q", agent, failure)
		}
	}
	for _, agent := range []string{AgentPi, AgentOpenCode, AgentGrok, "other"} {
		if _, failure := s.m.Skills(t.Context(), agent, "~/code/api", s.folder, ""); failure != SkillsFailed {
			t.Errorf("%s has no list: %q", agent, failure)
		}
	}
}

func TestAClaudeCodeThatSaysNothingFails(t *testing.T) {
	s := newSetup(t)
	t.Setenv("MIMA_FAKE_CLAUDE_COMMANDS", "not json")
	if _, failure := s.m.Skills(t.Context(), AgentClaude, "~/code/api", s.folder, ""); failure != SkillsFailed {
		t.Errorf("%q", failure)
	}
}

// `/compact` is not text Codex's app server reads as a command: mima asks it for its own compaction.
func TestCompactIsCodexsOwn(t *testing.T) {
	s := newCodexSetup(t)
	s.startCodex("reply please", "accept-edits")
	s.waitTurns(id, 1)
	s.m.Send(id, "/compact", "gpt-6.2-sol", "accept-edits")
	entries := s.waitTurns(id, 2)
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	raw, _ := os.ReadFile(s.record)
	told := string(raw)
	if strings.Count(told, `"thread/compact/start"`) != 1 || strings.Count(told, `"turn/start"`) != 1 {
		t.Errorf("told %s", told)
	}
	// With anything more, it is a message like any other.
	s.m.Send(id, "/compact the tests", "gpt-6.2-sol", "accept-edits")
	s.waitTurns(id, 3)
	raw, _ = os.ReadFile(s.record)
	if told := string(raw); strings.Count(told, `"thread/compact/start"`) != 1 || strings.Count(told, `"turn/start"`) != 2 {
		t.Errorf("told %s", told)
	}
}
