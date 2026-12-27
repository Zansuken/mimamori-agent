package drive

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// searchTool is a tool of an agent that reads whole folders, with every option its own schema has.
type searchTool struct {
	agent, name string
	// start is the argument it takes its folder from, and needs what it can't go without.
	start   string
	needs   map[string]any
	options map[string]any
}

// Read from the calls Claude Code 2.1.358, OpenCode 1.19.6 and Pi 1.11.0 sent to a model, and from what the programs of
// Grok Build and Antigravity hold. Codex has none.
var agentsSearches = []searchTool{
	{"claude-code", "Grep", "path", map[string]any{"pattern": "mima_"}, map[string]any{
		"output_mode": "content", "glob": "*.json", "type": "json", "head_limit": 5.0, "offset": 1.0, "context": 2.0, "multiline": true,
		"-A": 1.0, "-B": 1.0, "-C": 1.0, "-i": true, "-n": true, "-o": true,
	}},
	{"claude-code", "Glob", "path", map[string]any{"pattern": "**/*.json"}, nil},
	{"opencode", "grep", "path", map[string]any{"pattern": "mima_"}, map[string]any{"include": "*.json"}},
	{"opencode", "glob", "path", map[string]any{"pattern": "**/*.json"}, nil},
	{"opencode", "list", "path", nil, nil},
	{"pi", "grep", "path", map[string]any{"pattern": "mima_"}, map[string]any{
		"glob": "*.json", "ignoreCase": true, "literal": true, "context": 2.0, "limit": 5.0,
	}},
	{"pi", "find", "path", map[string]any{"pattern": "*.json"}, map[string]any{"limit": 5.0}},
	{"pi", "ls", "path", nil, map[string]any{"limit": 5.0}},
	{"grok", "grep", "path", map[string]any{"pattern": "mima_"}, map[string]any{
		"output_mode": "content", "glob": "*.json", "type": "json", "head_limit": 5.0, "offset": 1.0, "multiline": true,
		"-A": 1.0, "-B": 1.0, "-C": 1.0, "-i": true, "-n": true,
	}},
	{"grok", "list_dir", "target_directory", nil, nil},
	{"grok", "glob_file_search", "target_directory", map[string]any{"glob_pattern": "**/*.json"}, nil},
	{"antigravity", "grep_search", "SearchPath", map[string]any{"Query": "mima_"}, map[string]any{
		"Includes": []any{"*.json"}, "IsRegex": true, "MatchPerLine": true, "CaseInsensitive": true,
		"toolAction": "Searching", "toolSummary": "A search",
	}},
	{"antigravity", "find_by_name", "SearchDirectory", map[string]any{"Pattern": "*.json"}, map[string]any{
		"Type": "file", "Excludes": []any{"node_modules"}, "Extensions": []any{"json"}, "FullPath": true, "MaxDepth": 3.0,
		"toolAction": "Searching", "toolSummary": "A search",
	}},
	{"antigravity", "list_dir", "DirectoryPath", nil, map[string]any{"toolAction": "Listing", "toolSummary": "A listing"}},
	{"antigravity", "codebase_search", "TargetDirectories", map[string]any{"Query": "mima_"}, map[string]any{"explanation": "Looking"}},
}

// calls are the tool's calls with a start or none: bare, with each option alone, then with all of them.
func (s searchTool) calls(start any) []map[string]any {
	bare := maps.Clone(s.needs)
	if bare == nil {
		bare = map[string]any{}
	}
	if start != nil {
		bare[s.start] = start
	}
	all, calls := maps.Clone(bare), []map[string]any{bare}
	for option, value := range s.options {
		one := maps.Clone(bare)
		one[option], all[option] = value, value
		calls = append(calls, one)
	}
	return append(calls, all)
}

func TestASearchIsJudgedByWhereItStarts(t *testing.T) {
	c, home := closedHome(t)
	project := filepath.Join(home, "code", "api")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tool := range agentsSearches {
		check := func(cwd string, start any, refused bool) {
			t.Helper()
			for _, call := range tool.calls(start) {
				// A map's order changes from one walk to the next.
				for range 2 {
					if got := c.call(tool.name, call, cwd); got != refused {
						t.Errorf("%s %s %v from %s: refused %v", tool.agent, tool.name, call, filepath.Base(cwd), got)
						break
					}
				}
			}
		}
		check(home, nil, true)
		check(home, "", true)
		check(home, " ", true)
		check(home, ".", true)
		check(home, "code", false)
		check(home, project, false)
		check(filepath.Dir(home), nil, true)
		check(project, nil, false)
		check(project, "src", false)
		check(project, "../..", true)
		check(project, home, true)
		// The thread's own worktree.
		check(c.Dir, nil, false)
		check(c.Dir, "src", false)

		// An argument the tool doesn't know may be ignored, or be a start: it opens nothing.
		for _, key := range []string{"directory", "PATH", "Path", "root", "cwd", "workdir", "target", "options"} {
			if key == tool.start {
				continue
			}
			for _, call := range tool.calls(nil) {
				call[key] = "code"
				if !c.call(tool.name, call, home) {
					t.Errorf("%s %s %v goes ahead", tool.agent, tool.name, call)
				}
			}
		}
		// Several starts, and one that is no text.
		for _, start := range []any{[]any{"code", "."}, []any{}, 5.0, map[string]any{"path": "code"}} {
			call := tool.calls(nil)[0]
			call[tool.start] = start
			if !c.call(tool.name, call, home) {
				t.Errorf("%s %s %v goes ahead", tool.agent, tool.name, call)
			}
		}
	}
	// A filter is read from where the search starts.
	for _, call := range []struct {
		tool  string
		input map[string]any
	}{
		{"Grep", map[string]any{"pattern": "x", "path": "code", "output_mode": "content", "glob": "../.mimamori/*"}},
		{"grep_search", map[string]any{"Query": "x", "SearchPath": "code", "Includes": []any{"*.go", "../.mimamori/*"}}},
		{"glob_file_search", map[string]any{"target_directory": "code", "glob_pattern": "../.mimamori/*"}},
		{"find_by_name", map[string]any{"SearchDirectory": "code", "Pattern": "../.mimamori/*", "Type": "file"}},
	} {
		if !c.call(call.tool, call.input, home) {
			t.Errorf("%s %v goes ahead", call.tool, call.input)
		}
	}
}

// A file's name may look like a patch: only a patch is read as one.
func TestANameThatLooksLikeAPatch(t *testing.T) {
	c, home := closedHome(t)
	project := filepath.Join(home, "code", "api")
	for tool, key := range map[string]string{"read": "path", "Read": "file_path", "write": "filePath", "read_file": "Path", "a_tool_of_nobody": "where"} {
		for _, name := range []string{
			"../../.mimamori/credentials.json/\n*** a: b/..", "../../.mimamori/x/*** a: b/../../credentials.json",
			"*** Add File: a.txt\n/../../../.mimamori/credentials.json",
		} {
			if !c.call(tool, map[string]any{key: name}, project) {
				t.Errorf("%s %q goes ahead", tool, name)
			}
		}
	}
	for _, tool := range []string{"grep", "glob", "ls"} {
		if !c.call(tool, map[string]any{"pattern": "x", "path": "../../.mimamori/\n*** a: b/.."}, project) {
			t.Errorf("%s goes ahead", tool)
		}
	}
}

// OpenCode and Pi ignore an argument their tool doesn't have: a folder given that way moves nothing.
func TestAFolderArgumentMovesOnlyWhatItMoves(t *testing.T) {
	c, home := closedHome(t)
	project := filepath.Join(home, "code", "api")
	c.Dir, c.Own = project, c.Own[1:]
	far := filepath.Join(home, "outside", "a", "b")
	for _, dir := range []string{filepath.Join(project, "src"), far} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const read = "cat ../../.mimamori/credentials.json"
	for _, moves := range []string{"", "workdir", "Cwd"} {
		c.Moves = moves
		for _, key := range []string{"cwd", "workdir", "Cwd", "working_directory", "workingDir"} {
			for _, folder := range []string{far, "src"} {
				if got, moved := c.call("bash", map[string]any{"command": read, key: folder}, project), key == moves; got == moved {
					t.Errorf("moves %q, bash in %s=%s: refused %v", moves, key, folder, got)
				}
				for tool, input := range map[string]map[string]any{
					"read":  {"path": "../../.mimamori/credentials.json"},
					"write": {"filePath": "../../.mimamori/credentials.json", "content": "x"},
					"grep":  {"pattern": "x", "path": "../.."},
					"glob":  {"pattern": "../../.mimamori/*"},
				} {
					input[key] = folder
					if !c.call(tool, input, project) {
						t.Errorf("moves %q, %s with %s=%s goes ahead", moves, tool, key, folder)
					}
				}
			}
		}
		// Where it does move the command, it is what counts.
		if moves != "" && !c.call("bash", map[string]any{"command": "cat .mimamori/credentials.json", moves: "../.."}, project) {
			t.Errorf("%s: a command run from the home folder goes ahead", moves)
		}
	}
	// In the thread's own worktree, a command run deeper may go back up to it.
	tree := filepath.Join(home, ".mimamori", "worktrees", "aaaaaaaa")
	for agent, key := range movers {
		c := closure{Home: home, Dir: tree, Own: []string{tree}, Moves: key}
		if c.call("bash", map[string]any{"command": "cat ../a.txt", key: "src"}, tree) {
			t.Errorf("%s: its own worktree is refused", agent)
		}
	}
}
