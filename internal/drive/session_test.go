package drive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/mask"
)

const terminalID = "9ba4b637-73b7-4215-a2af-da2447fe850c"

// terminal is a session as Claude Code's terminal leaves it: a transcript under the configuration folder, in the
// folder named after the one it was started in.
type terminal struct {
	t      *testing.T
	config string
	start  string
	lines  []string
}

func (s *setup) terminal(start string) *terminal {
	return &terminal{t: s.t, config: filepath.Join(s.home, ".claude"), start: start}
}

func (s *terminal) line(v map[string]any) *terminal {
	if _, ok := v["cwd"]; !ok {
		v["cwd"] = s.start
	}
	v["uuid"] = fmt.Sprintf("uuid-%d", len(s.lines))
	if _, ok := v["timestamp"]; !ok {
		v["timestamp"] = "2026-12-16T10:00:00.000Z"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		s.t.Fatal(err)
	}
	s.lines = append(s.lines, string(raw))
	return s
}

func with(v map[string]any, more []map[string]any) map[string]any {
	for _, m := range more {
		for k, value := range m {
			v[k] = value
		}
	}
	return v
}

func (s *terminal) user(content any, more ...map[string]any) *terminal {
	return s.line(with(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}, more))
}

func (s *terminal) agent(message string, block map[string]any, more ...map[string]any) *terminal {
	return s.line(with(map[string]any{"type": "assistant", "message": map[string]any{"id": message, "role": "assistant",
		"model": "claude-haiku-5-5", "content": []any{block}}}, more))
}

func words(text string) map[string]any { return map[string]any{"type": "text", "text": text} }

var toolCall = map[string]any{"type": "tool_use", "id": "toolu_9", "name": "Bash", "input": map[string]any{"command": "cat SECRET-FILE"}}

var toolResult = []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_9", "content": "SECRET-OUTPUT"}}

// path is where Claude Code keeps the transcript of a session started in s.start.
func (s *terminal) path(session string) string {
	name := []rune(s.start)
	for i, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			name[i] = '-'
		}
	}
	return filepath.Join(s.config, "projects", string(name), session+".jsonl")
}

func (s *terminal) save() string {
	path := s.path(terminalID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(s.lines, "\n")+"\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// talk is a short finished session.
func (s *terminal) talk() *terminal {
	return s.user("Fix the flaky login test").agent("msg_1", toolCall).user(toolResult).agent("msg_2", words("It was the clock."))
}

// found asks the manager about a session and waits for its answer.
func (s *setup) found(session string) Found {
	s.t.Helper()
	s.m.Find(command, session)
	var got []Found
	s.until("found", func() bool { got = append(got, s.m.Found()...); return len(got) > 0 })
	if len(got) != 1 || got[0].Command != command {
		s.t.Fatalf("answered %+v", got)
	}
	return got[0]
}

// noTranscripts forgets every transcript written so far.
func (s *setup) noTranscripts() {
	s.t.Helper()
	if err := os.RemoveAll(filepath.Join(s.home, ".claude")); err != nil {
		s.t.Fatal(err)
	}
}

// worktree adds a worktree of the linked repository outside it, on a branch of its own.
func (s *setup) worktree() string {
	s.t.Helper()
	tree := filepath.Join(s.home, "trees", "login")
	s.git(s.folder, "worktree", "add", "-q", "-b", "login", tree)
	return tree
}

// another is a repository that is not linked.
func (s *setup) another() string {
	s.t.Helper()
	other := filepath.Join(s.home, "code", "notes")
	s.put(filepath.Join(other, "todo.md"), "x\n")
	s.git(other, "init", "-q")
	return other
}

// Decision 0099: a session is continued only when its folder is a linked one, inside one, or a worktree of one, and the
// answer names the linked folder, never the session's.
func TestFindingASessionsFolder(t *testing.T) {
	s := newRepo(t)
	sub := filepath.Join(s.folder, "web")
	s.put(filepath.Join(sub, "index.ts"), "x\n")
	tree, other := s.worktree(), s.another()

	for name, test := range map[string]struct {
		start string
		want  Found
	}{
		"the linked folder":     {s.folder, Found{Command: command, Path: "~/code/api"}},
		"inside it":             {sub, Found{Command: command, Path: "~/code/api"}},
		"a worktree of it":      {tree, Found{Command: command, Path: "~/code/api"}},
		"a repository apart":    {other, Found{Command: command, Failure: sessionNotLinked}},
		"the folder above it":   {filepath.Dir(s.folder), Found{Command: command, Failure: sessionNotLinked}},
		"a folder that is gone": {filepath.Join(s.home, "gone"), Found{Command: command, Failure: sessionFolderGone}},
	} {
		s.terminal(test.start).talk().save()
		if got := s.found(terminalID); got != test.want {
			t.Errorf("%s: %+v, want %+v", name, got, test.want)
		}
		s.noTranscripts()
	}
}

func TestFindingNoSession(t *testing.T) {
	s := newRepo(t)
	if got := s.found(terminalID); got.Failure != sessionGone {
		t.Errorf("no transcript: %+v", got)
	}
	// A transcript is named after its id: nothing else is ever read from what the server sent.
	s.terminal(s.folder).talk().save()
	for _, session := range []string{"../../secrets", "*", ""} {
		if got := s.found(session); got.Failure != sessionGone {
			t.Errorf("%q: %+v", session, got)
		}
	}
	s.links = nil
	if got := s.found(terminalID); got.Failure != sessionNotLinked {
		t.Errorf("a link removed: %+v", got)
	}
}

// A folder linked inside a repository covers that folder and its copy in another worktree, nothing else.
func TestALinkedSubfolder(t *testing.T) {
	s := newRepo(t)
	s.put(filepath.Join(s.folder, "web", "index.ts"), "x\n")
	s.git(s.folder, "add", "-A")
	s.git(s.folder, "commit", "-q", "-m", "web")
	tree := s.worktree()
	s.links = []string{"~/code/api/web"}

	for start, want := range map[string]string{
		filepath.Join(s.folder, "web"): "",
		filepath.Join(tree, "web"):     "",
		s.folder:                       sessionNotLinked,
		tree:                           sessionNotLinked,
	} {
		s.terminal(start).talk().save()
		if got := s.found(terminalID); got.Failure != want {
			t.Errorf("%s: %+v", start, got)
		}
		s.noTranscripts()
	}
}

// continues starts the thread that continues the terminal's session, and waits for its first turn.
func (s *setup) continues(prompt string) []Entry {
	s.t.Helper()
	s.m.StartSession(id, "~/code/api", terminalID, prompt, "sonnet", "ask")
	return s.waitTurns(id, 1)
}

func masked(text string) string {
	var m mask.Masker
	return m.Text(text)
}

// Decision 0099: the first turn copies the session and the next ones resume the copy; only the last message and the
// last text reply leave the machine, and the transcript is not written to.
func TestASessionIsContinuedInACopy(t *testing.T) {
	s := newRepo(t)
	asked := "Fix the login test, token " + ghToken
	path := s.terminal(s.folder).
		user("An earlier question about SECRET-EARLIER").
		agent("msg_0", words("An earlier answer.")).
		user(asked).
		agent("msg_1", words("Looking.")).
		agent("msg_2", toolCall).
		user(toolResult).
		agent("msg_3", words("It was the clock."), map[string]any{"timestamp": "2026-12-16T10:05:00.000Z"}).
		agent("msg_4", toolCall).
		save()
	before, _ := os.ReadFile(path)

	entries := s.continues("resumed Now add the test")

	if got := kinds(entries); got != "prompt,text,continued,prompt,text,turn" {
		t.Fatalf("entries: %s", got)
	}
	if entries[0].At != "2026-12-16T10:00:00.000Z" || entries[0].Text != masked(asked) || entries[0].Text == asked ||
		entries[0].Model != "sonnet" || entries[0].Mode != "ask" {
		t.Errorf("the last message: %+v", entries[0])
	}
	if reply := entries[1]; reply.Text != "It was the clock." || reply.Model != "claude-haiku-5-5" || reply.At != "2026-12-16T10:05:00.000Z" {
		t.Errorf("the last reply: %+v", reply)
	}
	sent, _ := json.Marshal(entries)
	for _, kept := range []string{"SECRET-EARLIER", "An earlier answer", "Looking.", "SECRET-OUTPUT", "SECRET-FILE", ghToken} {
		if strings.Contains(string(sent), kept) {
			t.Errorf("%q left the machine", kept)
		}
	}
	first := s.calls()[0]
	if want := []string{"--resume", terminalID, "--fork-session", "--session-id", id}; !slices.Equal(first.Args[len(first.Args)-5:], want) {
		t.Errorf("first turn: %v", first.Args)
	}
	if !sameDir(first.Dir, s.folder) {
		t.Errorf("ran in %s", first.Dir)
	}
	if _, ok := floor.At(s.home, id); !ok {
		t.Error("the moment of the copy is not noted")
	}

	s.quiet(id)
	s.m.Send(id, "resumed And the docs", "sonnet", "ask")
	all := s.waitTurns(id, 2)
	if got := kinds(all[len(entries):]); got != "prompt,text,turn" {
		t.Errorf("second turn: %s", got)
	}
	second := s.calls()[1]
	if want := []string{"--resume", id}; !slices.Equal(second.Args[len(second.Args)-2:], want) ||
		slices.Contains(second.Args, "--fork-session") || slices.Contains(second.Args, "--session-id") {
		t.Errorf("second turn: %v", second.Args)
	}
	if !sameDir(second.Dir, s.folder) {
		t.Errorf("second turn ran in %s", second.Dir)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the terminal's transcript was written to")
	}
}

// The lines Claude Code writes for itself are no message of the member's, and a compaction hides nothing before it.
func TestTheLastExchangeOfACompactedSession(t *testing.T) {
	s := newRepo(t)
	aside := map[string]any{"isSidechain": true}
	s.terminal(s.folder).
		user("Rename the flag").
		agent("msg_1", words("Renamed it in two places.")).
		agent("msg_1", words("The docs say the new name.")).
		line(map[string]any{"type": "system", "subtype": "compact_boundary"}).
		user("This session is being continued from SECRET-SUMMARY", map[string]any{"isCompactSummary": true}).
		user("<command-name>/compact</command-name>").
		user("<local-command-stdout>Compacted</local-command-stdout>").
		user("Caveat: SECRET-META", map[string]any{"isMeta": true}).
		user("SECRET-SUBAGENT", aside).
		agent("msg_2", words("SECRET-SUBAGENT"), aside).
		user([]any{words("[Request interrupted by user]")}).
		agent("msg_3", map[string]any{"type": "thinking", "thinking": "SECRET-THOUGHT"}).
		line(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_4", "model": "<synthetic>",
			"content": []any{words("No response requested.")}}}).
		save()

	entries := s.continues("resumed Go on")

	if got := kinds(entries); got != "prompt,text,continued,prompt,text,turn" {
		t.Fatalf("entries: %s", got)
	}
	if entries[0].Text != "Rename the flag" || entries[1].Text != "Renamed it in two places.\n\nThe docs say the new name." {
		t.Errorf("%q then %q", entries[0].Text, entries[1].Text)
	}
}

// The folder is the one the session was started in; only another worktree of the repository moves it.
func TestWhereAContinuedSessionRuns(t *testing.T) {
	for _, test := range []struct{ name, last, want string }{
		{"after a cd", "sub", "folder"},
		{"moved into a worktree", "tree", "tree"},
		{"looking at another repository", "other", "folder"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newRepo(t)
			sub := filepath.Join(s.folder, "web")
			s.put(filepath.Join(sub, "index.ts"), "x\n")
			folders := map[string]string{"folder": s.folder, "sub": sub, "tree": s.worktree(), "other": s.another()}
			s.terminal(s.folder).talk().line(map[string]any{"type": "system", "cwd": folders[test.last]}).save()
			s.continues("resumed go")
			if got := s.calls()[0].Dir; !sameDir(got, folders[test.want]) {
				t.Errorf("ran in %s", got)
			}
		})
	}
}

// Its changes count from the moment it is continued: what the terminal had done is left out.
func TestChangesCountFromTheContinue(t *testing.T) {
	s := newRepo(t)
	s.put(filepath.Join(s.folder, "from-the-terminal.txt"), "before\n")
	s.put(filepath.Join(s.folder, ".gitignore"), "node_modules\ndist\n")
	s.terminal(s.folder).talk().save()

	s.continues("edit it")

	var files []string
	for _, file := range s.latest(id).Changes.Files {
		files = append(files, file.Path)
	}
	if !slices.Equal(files, []string{"edited.txt"}) {
		t.Errorf("changed: %v", files)
	}
}

// Gone between the question and the start: the turn says so and no process runs.
func TestASessionGoneAtTheStart(t *testing.T) {
	s := newRepo(t)

	entries := s.continues("resumed go")

	if got := kinds(entries); got != "prompt,turn" {
		t.Fatalf("entries: %s", got)
	}
	last := entries[len(entries)-1]
	if last.Status != StatusFailed || last.Error == nil || *last.Error != noSession {
		t.Errorf("turn: %+v", last)
	}
	if len(s.calls()) != 0 {
		t.Errorf("ran %v", s.calls())
	}
}

// A link removed between the question and the start refuses it too.
func TestALinkRemovedBeforeTheStart(t *testing.T) {
	s := newRepo(t)
	s.terminal(s.folder).talk().save()
	s.links = nil

	entries := s.continues("resumed go")

	if last := entries[len(entries)-1]; last.Error == nil || *last.Error != notLinked || len(s.calls()) != 0 {
		t.Errorf("turn: %+v", last)
	}
}

// envValue is an invented value with no shape of a secret, under a name that says none: only the .env rule knows it.
const envValue = "violet-harbor-lantern"

// readEnv is the agent reading a .env file in the terminal.
func (s *terminal) readEnv(call, value string) *terminal {
	read := map[string]any{"type": "tool_use", "id": call, "name": "Read", "input": map[string]any{"file_path": filepath.Join(s.start, ".env")}}
	result := []any{map[string]any{"type": "tool_result", "tool_use_id": call, "content": "     1\tDB_HOST=" + value}}
	return s.agent("msg_"+call, read).user(result)
}

// nowhere fails when a value shows in what was sent, or in what waits on disk to be.
func (s *setup) nowhere(entries []Entry, values ...string) {
	s.t.Helper()
	sent, _ := json.Marshal(entries)
	journals, _ := filepath.Glob(filepath.Join(s.home, ".mimamori", "threads", "*"))
	for _, file := range journals {
		raw, _ := os.ReadFile(file)
		sent = append(sent, raw...)
	}
	for _, value := range values {
		if strings.Contains(string(sent), value) {
			s.t.Errorf("%q left the machine", value)
		}
	}
}

// What the terminal session read or was told is masked as in a thread driven from the start.
func TestAContinuedSessionMasksWhatItRead(t *testing.T) {
	s := newRepo(t)
	const typed, sub = "quiet-orchid-meadow", "amber-willow-compass"
	session := s.terminal(s.folder).
		user("Use SMTP_PASSWORD="+typed).
		readEnv("toolu_env", envValue).
		user("Why is "+envValue+" refused?").
		agent("msg_last", words("It is "+envValue+", with "+typed+" and "+sub+"."))
	path := session.save()
	// A subagent's reads are in a transcript of its own, beside the session's.
	aside := s.terminal(s.folder).readEnv("toolu_sub", sub)
	s.put(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "agent-a1.jsonl"), strings.Join(aside.lines, "\n")+"\n")

	entries := s.continues("quotes go on")

	if got := kinds(entries); got != "prompt,text,continued,prompt,text,turn" {
		t.Fatalf("entries: %s", got)
	}
	if got := entries[0].Text; got != "Why is [masked] refused?" {
		t.Errorf("the last message: %q", got)
	}
	if got := entries[1].Text; got != "It is [masked], with [masked] and [masked]." {
		t.Errorf("the last reply: %q", got)
	}
	if got := entries[4].Text; got != "It is [masked]." {
		t.Errorf("the first driven reply: %q", got)
	}
	s.nowhere(entries, envValue, typed, sub, "DB_HOST")
}

// A copy made again after a restart learns from the session again: nothing of it is remembered on disk.
func TestACopyMadeAfterARestartStillMasks(t *testing.T) {
	s := newRepo(t)
	s.terminal(s.folder).readEnv("toolu_env", envValue).talk().save()
	s.continues("lost go")
	s.quiet(id)

	s.m.Close()
	s.open()
	s.m.Send(id, "quotes again", "sonnet", "ask")
	all := s.waitTurns(id, 2)

	if reply := all[len(all)-2]; reply.Text != "It is [masked]." {
		t.Errorf("the reply: %q", reply.Text)
	}
	s.nowhere(all, envValue)
}

// A copy Claude Code did not make is made again with the next message.
func TestACopyThatFailedIsMadeAgain(t *testing.T) {
	s := newRepo(t)
	s.terminal(s.folder).talk().save()

	s.continues("lost go")
	s.quiet(id)
	s.m.Send(id, "resumed again", "sonnet", "ask")
	all := s.waitTurns(id, 2)

	if second := s.calls()[1]; !slices.Contains(second.Args, "--fork-session") {
		t.Errorf("second turn: %v", second.Args)
	}
	// The terminal's last exchange is told once.
	if got := strings.Count(kinds(all), "continued"); got != 1 {
		t.Errorf("entries: %s", kinds(all))
	}
}

// A daemon killed between the copy and its first line finds the copy on disk and resumes it.
func TestACopyAlreadyMadeIsResumed(t *testing.T) {
	s := newRepo(t)
	session := s.terminal(s.folder).talk()
	session.save()
	s.put(session.path(id), "{}\n")

	s.continues("resumed go")

	if got := s.calls()[0].Args; slices.Contains(got, "--fork-session") || !slices.Equal(got[len(got)-2:], []string{"--resume", id}) {
		t.Errorf("args: %v", got)
	}
}

// A later message runs in the same folder after a restart, and mima never removes a folder it did not make.
func TestAContinuedThreadKeepsItsFolder(t *testing.T) {
	s := newRepo(t)
	tree := s.worktree()
	s.terminal(tree).talk().save()
	s.continues("resumed go")
	s.quiet(id)

	s.m.Close()
	s.open()
	s.m.Send(id, "resumed again", "sonnet", "ask")
	s.waitTurns(id, 2)
	if got := s.calls()[1].Dir; !sameDir(got, tree) {
		t.Errorf("ran in %s", got)
	}

	s.quiet(id)
	s.m.Rest(id, true)
	s.quiet(id)
	if !exists(tree) {
		t.Error("the member's worktree was removed")
	}
}

// The member's own configuration folder is where Claude Code keeps its transcripts.
func TestASessionUnderTheConfiguredFolder(t *testing.T) {
	s := newRepo(t)
	session := s.terminal(s.folder).talk()
	session.config = t.TempDir()
	session.save()
	if got := s.found(terminalID); got.Failure != sessionGone {
		t.Errorf("under ~/.claude: %+v", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", session.config)
	if got := s.found(terminalID); got.Path != "~/code/api" {
		t.Errorf("under CLAUDE_CONFIG_DIR: %+v", got)
	}
}

// A symlink to a linked folder is that folder, and one out of it is not inside it.
func TestASessionBehindASymlink(t *testing.T) {
	s := newRepo(t)
	link := filepath.Join(s.home, "shortcut")
	if err := os.Symlink(s.folder, link); err != nil {
		t.Skip("no symlinks here")
	}
	s.terminal(link).talk().save()
	if got := s.found(terminalID); got.Path != "~/code/api" {
		t.Errorf("through the link: %+v", got)
	}
	s.noTranscripts()
	out := filepath.Join(s.folder, "out")
	if err := os.Symlink(s.another(), out); err != nil {
		t.Fatal(err)
	}
	s.terminal(out).talk().save()
	if got := s.found(terminalID); got.Failure != sessionNotLinked {
		t.Errorf("out through a link: %+v", got)
	}
}
