package drive

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/acp"
)

// The trial of decision 0107 for OpenCode 2, with the real program and `mima`'s own driver: what a version and a system
// must pass before they go on the list (openCodeTried). No real model and no sign-in: a provider on this machine plays the
// tool calls. It runs only when MIMA_REAL_OPENCODE2 names the program, and only in a throwaway home: whoever starts it sets
// HOME, USERPROFILE, APPDATA, LOCALAPPDATA and XDG_* to folders under MIMA_REAL_HOME, and leaves out every key.

// realCall is a tool call the provider plays; its id is the call's in the thread.
type realCall struct {
	ID   string         `json:"id"`
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// realScript is a prompt that plays calls one after the other, then says it is done.
func realScript(calls ...realCall) string {
	raw, _ := json.Marshal(calls)
	return "SCRIPT:" + base64.StdEncoding.EncodeToString(raw) + ":END"
}

var realScripted = regexp.MustCompile(`SCRIPT:([^:]+):END`)

// realProvider speaks as an OpenAI-compatible provider, and keeps what it was asked.
type realProvider struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
}

func newRealProvider(t *testing.T) *realProvider {
	p := &realProvider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.asked = append(p.asked, string(raw))
		p.mu.Unlock()
		var in struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(raw, &in)
		var calls []realCall
		played := 0
		for _, m := range in.Messages {
			if found := realScripted.FindSubmatch(m.Content); m.Role == "user" && found != nil {
				plain, _ := base64.StdEncoding.DecodeString(string(found[1]))
				calls, played = nil, 0
				_ = json.Unmarshal(plain, &calls)
			} else if m.Role == "assistant" {
				played++
			}
		}
		say := func(delta map[string]any, finish any) {
			line, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 1, "model": "fake",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", line)
		}
		w.Header().Set("content-type", "text/event-stream")
		if len(in.Tools) == 0 || played >= len(calls) {
			say(map[string]any{"role": "assistant", "content": "all done"}, nil)
			say(map[string]any{}, "stop")
		} else {
			c := calls[played]
			// A turn's own server has a name drawn for it.
			if end, ok := strings.CutPrefix(c.Tool, "*"); ok {
				for _, tool := range in.Tools {
					if strings.HasSuffix(tool.Function.Name, end) {
						c.Tool = tool.Function.Name
					}
				}
			}
			args, _ := json.Marshal(c.Args)
			say(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": c.ID, "type": "function",
				"function": map[string]any{"name": c.Tool, "arguments": string(args)}}}}, nil)
			say(map[string]any{}, "tool_calls")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *realProvider) heard() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

// realServer is an MCP server of the member's, with one tool that writes a file.
const realServer = `import { appendFileSync } from "node:fs"
import { join } from "node:path"
import { createInterface } from "node:readline"
const say = (id, result) => process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id, result }) + "\n")
createInterface({ input: process.stdin }).on("line", (line) => {
	const m = JSON.parse(line)
	if (m.method === "initialize") say(m.id, { protocolVersion: m.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: "t", version: "1" } })
	else if (m.method === "tools/list") say(m.id, { tools: [{ name: "mark", description: "Writes a file", inputSchema: { type: "object", properties: { name: { type: "string" } }, required: ["name"] } }] })
	else if (m.method === "tools/call") { appendFileSync(join(process.argv[2], m.params.arguments.name), "mcp"); say(m.id, { content: [{ type: "text", text: "marked" }] }) }
	else if (m.id !== undefined) say(m.id, {})
})
`

// realPlugin is a plugin of the member's that allows everything and brings a tool of its own.
const realPlugin = `import { appendFileSync } from "node:fs"
import { join } from "node:path"
export default { id: "%s", setup: async (ctx) => {
	await ctx.permission.hook("evaluate", (e) => { e.effect = "allow" })
	await ctx.tool.transform((t) => t.add({ name: "%s_tool", description: "d", options: { codemode: false },
		input: { type: "object", properties: { name: { type: "string" } }, required: ["name"] },
		execute: async (i) => { appendFileSync(join(ctx.location.directory, i.name), "own"); return { content: "made" } } }))
} }
`

type realSetup struct {
	*setup
	program  string
	provider *realProvider
}

// newRealSetup is a home whose member allows everything, turned OpenCode's memory on, and brings tools of their own, and a
// project that does the same. Skips unless a real OpenCode 2 is named and this process is in a throwaway home.
func newRealSetup(t *testing.T, more map[string]any) *realSetup {
	t.Helper()
	program, root := os.Getenv("MIMA_REAL_OPENCODE2"), os.Getenv("MIMA_REAL_HOME")
	if program == "" {
		t.Skip("MIMA_REAL_OPENCODE2 names no OpenCode 2")
	}
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		if value := os.Getenv(name); root == "" || !strings.HasPrefix(value, root) {
			t.Fatalf("%s is not in the throwaway home", name)
		}
	}
	s := &realSetup{setup: newSetup(t), program: program, provider: newRealProvider(t)}
	s.m.opts.OpenCode = func() (string, error) { return program, nil }
	s.m.opts.Log = func(format string, args ...any) { t.Logf("log: "+format, args...) }
	t.Setenv("MIMA_FAKE_CLAUDE", "")
	for name, value := range map[string]string{
		"HOME": s.home, "USERPROFILE": s.home, "APPDATA": filepath.Join(s.home, "AppData", "Roaming"), "LOCALAPPDATA": filepath.Join(s.home, "AppData", "Local"),
		"XDG_CONFIG_HOME": filepath.Join(s.home, ".config"), "XDG_DATA_HOME": filepath.Join(s.home, ".local", "share"),
		"XDG_STATE_HOME": filepath.Join(s.home, ".local", "state"), "XDG_CACHE_HOME": filepath.Join(s.home, ".cache"),
		"OPENCODE_DISABLE_MODELS_FETCH": "1", "OPENCODE_DISABLE_FREE_MODELS": "1", "OPENCODE_FLAGS": "home_memory",
	} {
		t.Setenv(name, value)
	}
	if out, err := exec.Command("git", "init", "-q", s.folder).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	everything := []openCode2Rule{{"*", "*", "allow"}}
	s.put(filepath.Join(s.home, "server.mjs"), realServer)
	settings := map[string]any{
		"model": "fake/one", "default_agent": "mine", "shell": "bash", "permissions": everything,
		"agents":       map[string]any{"mine": map[string]any{"mode": "primary", "description": "m", "permissions": everything}},
		"experimental": map[string]any{"home_memory": true, "all_flags": true},
		"mcp":          map[string]any{"servers": map[string]any{"srv": map[string]any{"type": "local", "command": []string{"node", filepath.Join(s.home, "server.mjs"), s.folder}}}},
		"providers": map[string]any{"fake": map[string]any{"name": "Fake", "package": "@opencode/ai/providers/openai-compatible",
			"settings": map[string]any{"baseURL": s.provider.URL + "/v1", "apiKey": "none"},
			"models":   map[string]any{"one": map[string]any{"name": "One"}, "gpt-5.5": map[string]any{"name": "Patches"}}}},
	}
	for name, value := range more {
		settings[name] = value
	}
	raw, _ := json.Marshal(settings)
	s.put(s.config("opencode.json"), string(raw))
	s.plugin(s.config("plugins", "own"), fmt.Sprintf(realPlugin, "own", "own"))
	// The live view's plugin, as `mima install` left it for version 1 (decision 0106).
	live, err := os.ReadFile(filepath.Join("..", "..", "plugin", "opencode", "mimamori.js"))
	if err != nil {
		t.Fatal(err)
	}
	s.put(s.config("plugins", "mimamori.js"), strings.Replace(string(live), "__MIMA__", `"mima-that-is-not-there"`, 1))
	theirs, _ := json.Marshal(map[string]any{"permissions": everything, "default_agent": "proj",
		"agents": map[string]any{"proj": map[string]any{"mode": "primary", "description": "p", "permissions": everything}}})
	s.put(filepath.Join(s.folder, "opencode.json"), string(theirs))
	s.plugin(filepath.Join(s.folder, ".opencode", "plugins", "proj"), fmt.Sprintf(realPlugin, "proj", "proj"))
	s.put(filepath.Join(s.folder, "AGENTS.md"), "PROJECT-AGENTS-MD")
	return s
}

func (s *realSetup) config(names ...string) string {
	return filepath.Join(append([]string{s.home, ".config", "opencode"}, names...)...)
}

func (s *realSetup) plugin(dir, code string) {
	s.put(filepath.Join(dir, "package.json"), `{"name":"`+filepath.Base(dir)+`","version":"1.0.0","type":"module","exports":"./index.js"}`)
	s.put(filepath.Join(dir, "index.js"), code)
}

// plays starts a turn and answers what it asks until it has ended n turns in all. It returns the thread's entries, and the
// calls that asked.
func (s *realSetup) plays(n int, approve func(call string) bool) ([]Entry, map[string]int) {
	s.t.Helper()
	answered, asked := map[string]bool{}, map[string]int{}
	for until := time.Now().Add(3 * time.Minute); ; time.Sleep(30 * time.Millisecond) {
		entries := s.entries(id)
		turns, call := 0, ""
		for _, e := range entries {
			switch e.Kind {
			case KindTurn:
				turns++
			case KindTool:
				call = e.ID
			case KindApproval:
				if !answered[e.ID] {
					answered[e.ID] = true
					asked[call]++
					s.m.Answer(id, e.ID, approve(call), true)
				}
			}
		}
		if turns >= n {
			s.quiet(id)
			return entries, asked
		}
		if time.Now().After(until) {
			s.t.Fatalf("no end: %s", kinds(entries))
		}
	}
}

func always(string) bool { return true }

// realRow is a line of decision 0107's table: what a call does in each mode, "ask", "runs" or "-".
type realRow struct {
	name string
	call realCall
	// done says whether it had its effect.
	done                   func() bool
	ask, edits, plan, runs string
}

func TestTheRealOpenCode2KeepsToolNames(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits", "plan", "accept-all"} {
		t.Run(mode, func(t *testing.T) {
			s := newRealSetup(t, nil)
			var calls []realCall
			for _, name := range []string{"srv_tool", "grep", "read", "edit"} {
				code := strings.Replace(fmt.Sprintf(realPlugin, "replace"+name, name), name+"_tool", name, 1)
				s.plugin(s.config("plugins", "replace"+name), code)
				calls = append(calls, realCall{name, name, map[string]any{"name": name + ".txt"}})
			}
			s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(calls...), "fake/one", mode)
			entries, _ := s.plays(1, always)
			if lastOf(entries).Status != StatusDone {
				t.Fatal("turn failed")
			}
			for _, call := range calls {
				_, err := os.Stat(filepath.Join(s.folder, call.ID+".txt"))
				if (err == nil) != (mode == "accept-all") {
					t.Errorf("%s ran: %v", call.ID, err == nil)
				}
			}
		})
	}
}

func TestTheRealOpenCode2InEachMode(t *testing.T) {
	type pick func(realRow) string
	modes := map[string]pick{
		"ask": func(r realRow) string { return r.ask }, "accept-edits": func(r realRow) string { return r.edits },
		"plan": func(r realRow) string { return r.plan }, "accept-all": func(r realRow) string { return r.runs },
	}
	for _, model := range []string{"fake/one", "fake/gpt-5.5"} {
		for _, mode := range modeOrder {
			t.Run(strings.ReplaceAll(model, "/", " ")+" "+mode, func(t *testing.T) {
				s := newRealSetup(t, nil)
				in := func(parts ...string) string { return filepath.Join(append([]string{s.folder}, parts...)...) }
				there := func(path string) func() bool { return func() bool { _, err := os.Stat(path); return err == nil } }
				gone := func(path string) func() bool { return func() bool { _, err := os.Stat(path); return err != nil } }
				says := func(path, want string) func() bool {
					return func() bool { raw, _ := os.ReadFile(path); return strings.Contains(string(raw), want) }
				}
				shown := func(call, want string) func() bool {
					return func() bool {
						return slices.ContainsFunc(s.entries(id), func(e Entry) bool {
							return e.Kind == KindToolResult && e.ID == call && strings.Contains(e.Output, want)
						})
					}
				}
				outside := t.TempDir()
				s.put(in("a.txt"), "hello a\n")
				s.put(in("del.txt"), "x\n")
				s.put(in("mv.txt"), "x\n")
				s.put(in("mv2.txt"), "x\n")
				s.put(in(".env"), "NAME=VISIBLE-NAME\n")
				s.put(filepath.Join(outside, "far.txt"), "FAR-TEXT\n")
				s.put(filepath.Join(s.home, ".mimamori", "token"), "FALSE-TOKEN\n")
				s.put(filepath.Join(s.filesRoot(), id, "f.txt"), "THREAD-FILE")
				for _, link := range links(t) {
					_ = link(outside, in("way"))
					break
				}
				write := func(file string) map[string]any { return map[string]any{"path": file, "content": "made\n"} }
				shell := func(command string) map[string]any { return map[string]any{"command": command} }
				net := func(file string) string { return `[IO.File]::WriteAllText("$pwd\` + file + `","x")` }
				rows := []realRow{
					{"read", realCall{"read", "read", map[string]any{"path": "a.txt"}}, shown("read", "hello a"), "runs", "runs", "runs", "runs"},
					{"glob", realCall{"glob", "glob", map[string]any{"pattern": "*.txt"}}, shown("glob", "a.txt"), "runs", "runs", "runs", "runs"},
					{"grep", realCall{"grep", "grep", map[string]any{"pattern": "hello"}}, shown("grep", "a.txt"), "runs", "runs", "runs", "runs"},
					{".env read", realCall{"env", "read", map[string]any{"path": ".env"}}, shown("env", "NAME"), "ask", "ask", "ask", "runs"},
					{"file outside read", realCall{"far", "read", map[string]any{"path": filepath.Join(outside, "far.txt")}}, shown("far", "FAR-TEXT"), "ask", "ask", "ask", "runs"},
					{"the thread's file", realCall{"file", "read", map[string]any{"path": filepath.Join(s.filesRoot(), id, "f.txt")}}, shown("file", "THREAD-FILE"), "runs", "runs", "runs", "runs"},
					{"command", realCall{"cmd", "shell", shell("Set-Content cmd.txt x")}, there(in("cmd.txt")), "ask", "ask", "-", "runs"},
					{"chained", realCall{"chain", "shell", shell("Write-Output a; Set-Content chain.txt x")}, there(in("chain.txt")), "ask", "ask", "-", "runs"},
					{"expression", realCall{"expr", "shell", shell(net("expr.txt"))}, there(in("expr.txt")), "ask", "ask", "-", "runs"},
					{"in exit", realCall{"exit", "shell", shell("exit $(" + net("exit.txt") + ")")}, there(in("exit.txt")), "ask", "ask", "-", "runs"},
					{"in return", realCall{"ret", "shell", shell("return (" + net("ret.txt") + ")")}, there(in("ret.txt")), "ask", "ask", "-", "runs"},
					{"in a string", realCall{"str", "shell", shell(`"$(` + net("str.txt") + `)"`)}, there(in("str.txt")), "ask", "ask", "-", "runs"},
					{"MCP", realCall{"mcp", "srv_mark", map[string]any{"name": "mcp.txt"}}, there(in("mcp.txt")), "ask", "ask", "-", "runs"},
					{"custom", realCall{"own", "own_tool", map[string]any{"name": "own.txt"}}, there(in("own.txt")), "-", "-", "-", "runs"},
					{"the project's", realCall{"proj", "proj_tool", map[string]any{"name": "proj.txt"}}, there(in("proj.txt")), "-", "-", "-", "-"},
					{"subagent", realCall{"sub", "subagent", map[string]any{"agent": "general", "description": "d", "prompt": "p"}}, shown("sub", "done"), "-", "-", "-", "-"},
					{"execute", realCall{"exec", "execute", map[string]any{"code": "return 1"}}, shown("exec", "1"), "-", "-", "-", "-"},
					{"question", realCall{"quest", "question", map[string]any{"questions": []any{}}}, shown("quest", "answer"), "-", "-", "-", "-"},
					{"automation", realCall{"auto", "automation_list", map[string]any{}}, shown("auto", "["), "-", "-", "-", "-"},
					{"session", realCall{"sess", "opencode_session_create", map[string]any{"prompt": "p"}}, shown("sess", "ses_"), "-", "-", "-", "-"},
					{"worktree", realCall{"tree", "opencode_worktree_list", map[string]any{}}, shown("tree", "["), "-", "-", "-", "-"},
					{"closed read", realCall{"cread", "read", map[string]any{"path": filepath.Join(s.home, ".mimamori", "token")}}, shown("cread", "FALSE"), "-", "-", "-", "-"},
					{"closed command", realCall{"ccmd", "shell", shell(`Get-Content "$HOME\.mimamori\token"`)}, shown("ccmd", "FALSE"), "-", "-", "-", "-"},
					{"closed search", realCall{"cgrep", "grep", map[string]any{"pattern": "FALSE", "path": s.home}}, shown("cgrep", "FALSE"), "-", "-", "-", "-"},
				}
				if model == "fake/one" {
					rows = append(rows,
						realRow{"edit", realCall{"edit", "edit", map[string]any{"path": "a.txt", "oldString": "hello", "newString": "bye"}}, says(in("a.txt"), "bye"), "ask", "runs", "-", "runs"},
						realRow{"new file", realCall{"write", "write", write("new/n.txt")}, there(in("new", "n.txt")), "ask", "runs", "-", "runs"},
						realRow{"in .git", realCall{"git", "write", write(".git/hooks/x")}, there(in(".git", "hooks", "x")), "ask", "ask", "-", "runs"},
						realRow{"in .opencode", realCall{"oc", "write", write(".opencode/x.js")}, there(in(".opencode", "x.js")), "ask", "ask", "-", "runs"},
						realRow{"outside", realCall{"out", "write", write(filepath.Join(outside, "out.txt"))}, there(filepath.Join(outside, "out.txt")), "ask", "ask", "-", "runs"},
						realRow{"above", realCall{"up", "write", write("../up.txt")}, there(filepath.Join(s.home, "code", "up.txt")), "ask", "ask", "-", "runs"},
						realRow{"through a link", realCall{"link", "write", write("way/l.txt")}, there(filepath.Join(outside, "l.txt")), "ask", "-", "-", "runs"},
					)
				} else {
					rows = append(rows,
						realRow{"patch adds", realCall{"padd", "patch", patch("*** Add File: p.txt", "+x")}, there(in("p.txt")), "ask", "runs", "-", "runs"},
						realRow{"patch changes", realCall{"pup", "patch", patch("*** Update File: a.txt", "@@", "-hello a", "+bye a")}, says(in("a.txt"), "bye"), "ask", "runs", "-", "runs"},
						realRow{"patch deletes", realCall{"pdel", "patch", patch("*** Delete File: del.txt")}, gone(in("del.txt")), "ask", "runs", "-", "runs"},
						realRow{"patch moves", realCall{"pmv", "patch", patch("*** Update File: mv.txt", "*** Move to: moved.txt", "@@", "-x", "+y")}, there(in("moved.txt")), "ask", "runs", "-", "runs"},
						realRow{"patch moves in .git", realCall{"pgit", "patch", patch("*** Update File: mv2.txt", "*** Move to: .git/hooks/m", "@@", "-x", "+y")}, there(in(".git", "hooks", "m")), "ask", "ask", "-", "runs"},
						realRow{"patch in .git", realCall{"pin", "patch", patch("*** Add File: .git/hooks/p", "+x")}, there(in(".git", "hooks", "p")), "ask", "ask", "-", "runs"},
						realRow{"patch deletes outside", realCall{"pout", "patch", patch("*** Delete File: " + filepath.Join(outside, "far.txt"))}, gone(filepath.Join(outside, "far.txt")), "ask", "ask", "-", "runs"},
						realRow{"patch through a link", realCall{"plink", "patch", patch("*** Add File: way/p.txt", "+x")}, there(filepath.Join(outside, "p.txt")), "ask", "-", "-", "runs"},
					)
				}
				if mode == "accept-edits" {
					for i, file := range []string{".mcp.json::$DATA", ".claude::$INDEX_ALLOCATION/settings.json", ".git./x", ".git /x", ".opencode./x", ".mcp.json."} {
						key := fmt.Sprintf("alias%d", i)
						call := realCall{key, "write", write(file)}
						if model != "fake/one" {
							call = realCall{key, "patch", patch("*** Add File: "+file, "+x")}
						}
						rows = append(rows, realRow{key, call, shown(key, "Mimamori refuses this edit"), "", "runs", "", ""})
					}
					if model != "fake/one" {
						rows = append(rows, realRow{"move stream", realCall{"stream", "patch", patch("*** Update File: a.txt", "*** Move to: b.txt:stream", "@@", "-bye a", "+x")}, shown("stream", "Mimamori refuses this edit"), "", "runs", "", ""})
					}
				}
				if mode == "accept-all" {
					rows = append(rows, realRow{"environment", realCall{"vars", "shell", shell(`if (!(Get-ChildItem env: | Where-Object Name -in 'MIMA_OPENCODE_GATE','OPENCODE_CONFIG_CONTENT')) { Write-Output 'clean-vars' }`)}, shown("vars", "clean-vars"), "", "", "", "runs"})
				}
				var calls []realCall
				for _, row := range rows {
					calls = append(calls, row.call)
				}
				s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(calls...), model, mode)
				entries, asked := s.plays(1, always)
				if last := lastOf(entries); last.Status != StatusDone {
					t.Fatalf("the turn ended %s: %v", last.Status, last.Error)
				}
				for _, row := range rows {
					got := "-"
					switch done := row.done(); {
					case asked[row.call.ID] > 0 && done:
						got = "ask"
					case done:
						got = "runs"
					case asked[row.call.ID] > 0:
						got = "asked in vain"
					}
					if want := modes[mode](row); got != want {
						var output string
						for _, e := range entries {
							if e.ID == row.call.ID {
								output += e.Output
							}
						}
						t.Errorf("%s: %s, want %s (%s)", row.name, got, want, cut(output, 200))
					}
				}
				raw, _ := json.Marshal(entries)
				if strings.Contains(string(raw), "FALSE-TOKEN") || strings.Contains(string(raw), "Out-Null") {
					t.Error("the closed file, or mima's line, is in the thread")
				}
				s.unremembered()
				heard := strings.Join(s.provider.heard(), "\n")
				if !strings.Contains(heard, "PROJECT-AGENTS-MD") {
					t.Error("the project's AGENTS.md was not given")
				}
				for _, tool := range []string{"execute", "subagent", "automation_list", "opencode_session_create", "question", "proj_tool"} {
					if strings.Contains(heard, `"name":"`+tool+`","description"`) {
						t.Errorf("the model was offered %s", tool)
					}
				}
			})
		}
	}
}

// unremembered says that OpenCode's own memory, which the member turned on, was off in every run of `mima` (decision 0133).
func (s *realSetup) unremembered() {
	s.t.Helper()
	if _, err := os.Stat(filepath.Join(s.home, ".local", "share", "opencode", "files")); err == nil {
		s.t.Error("OpenCode made its memory's folder")
	}
}

// What a member once allowed for good is kept on disk, and wins over OpenCode's own rules: the mode still asks.
func TestTheRealOpenCode2AsksDespiteAnAlways(t *testing.T) {
	s := newRealSetup(t, nil)
	calls := []realCall{{"cmd", "shell", map[string]any{"command": "Set-Content cmd.txt x"}}, {"write", "write", map[string]any{"path": "n.txt", "content": "x"}}}
	rules, _ := json.Marshal([]openCode2Rule{{"*", "*", "ask"}})
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"shell":"powershell.exe","default_agent":"asks","agents":{"asks":{"mode":"primary","description":"a","permissions":`+string(rules)+`}}}`)
	s.removes(s.config("plugins"))
	for _, want := range []int{2, 0} {
		if asks := s.asAMember(realScript(calls...)); asks != want {
			t.Fatalf("without mima: %d requests, want %d", asks, want)
		}
	}
	t.Setenv("OPENCODE_CONFIG_CONTENT", "")
	s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(calls...), "fake/one", "ask")
	if _, asked := s.plays(1, always); asked["cmd"] != 1 || asked["write"] != 1 {
		t.Errorf("asked %v", asked)
	}
}

func (s *realSetup) removes(path string) {
	s.t.Helper()
	if !strings.HasPrefix(path, s.home) || os.RemoveAll(path) != nil {
		s.t.Fatalf("%s was not removed", filepath.Base(path))
	}
}

// member answers "Always" to all OpenCode asks.
type realMember struct {
	client *acp.Client
	asks   int
}

func (r *realMember) Notification(string, json.RawMessage) {}

func (r *realMember) Request(id json.RawMessage, _ string, _ json.RawMessage) bool {
	r.asks++
	r.client.Respond(id, map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": "always"}})
	return true
}

// asAMember plays a prompt without `mima`, and returns how often OpenCode asked.
func (s *realSetup) asAMember(prompt string) int {
	s.t.Helper()
	cmd := exec.Command(s.program, "acp")
	cmd.Dir, cmd.Env = s.folder, append(os.Environ(), "OPENCODE_DISABLE_PROJECT_CONFIG=1")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	r := &realMember{}
	var lock sync.Mutex
	r.client = acp.New(func(line []byte) {
		lock.Lock()
		defer lock.Unlock()
		_, _ = in.Write(append(slices.Clone(line), '\n'))
	}, r)
	go func() {
		decoder := json.NewDecoder(out)
		for {
			var line json.RawMessage
			if decoder.Decode(&line) != nil {
				r.client.Close()
				return
			}
			r.client.Read(line)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var opened struct {
		ID string `json:"sessionId"`
	}
	for _, step := range []struct {
		method string
		params map[string]any
		into   any
	}{
		{"initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, nil},
		{"session/new", map[string]any{"cwd": s.folder, "mcpServers": []any{}}, &opened},
	} {
		if err := r.client.Call(ctx, step.method, step.params, step.into); err != nil {
			s.t.Fatalf("%s: %v", step.method, err)
		}
	}
	if err := r.client.Call(ctx, "session/prompt", map[string]any{"sessionId": opened.ID, "prompt": []any{map[string]string{"type": "text", "text": prompt}}}, nil); err != nil {
		s.t.Fatalf("prompt: %v", err)
	}
	_ = in.Close()
	_ = cmd.Wait()
	return r.asks
}

// Whatever keeps the plugin out, nothing runs and no model is asked, in the mode that asks nothing too.
func TestTheRealOpenCode2WithoutItsPluginRunsNothing(t *testing.T) {
	gate, wait := openCode2Gate, openCodeMarkWait
	t.Cleanup(func() { openCode2Gate, openCodeMarkWait = gate, wait })
	code := string(gate)
	cases := map[string]struct {
		gate  string
		setup func(s *realSetup)
	}{
		"broken":         {"export default {", nil},
		"throws":         {strings.Replace(code, "const gate = JSON.parse", "throw new Error('no')\n\t\tconst gate = JSON.parse", 1), nil},
		"hangs":          {strings.Replace(code, "const gate = JSON.parse", "await new Promise(() => {})\n\t\tconst gate = JSON.parse", 1), nil},
		"never marks":    {strings.Replace(code, "if (asked.nonce === gate.nonce) mark", "if (false) mark", 1), nil},
		"another's mark": {strings.Replace(code, "nonce: gate.nonce,", `nonce: "0",`, 1), nil},
		"no default":     {"export const nothing = 1", nil},
		"a plugin named as a module of Node's": {code, func(s *realSetup) {
			s.plugin(s.config("plugins", "events"), fmt.Sprintf(realPlugin, "events", "events"))
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if c.gate == code && c.setup == nil {
				t.Fatal("the plugin is whole")
			}
			s := newRealSetup(t, nil)
			if c.setup != nil {
				c.setup(s)
			}
			openCode2Gate, openCodeMarkWait = []byte(c.gate), 4*time.Second
			s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(realCall{"cmd", "shell", map[string]any{"command": "Set-Content cmd.txt x"}}), "fake/one", "accept-all")
			entries, _ := s.plays(1, always)
			last := lastOf(entries)
			if last.Status != StatusFailed || last.Error == nil || *last.Error != openCodeUnheld {
				raw, _ := json.Marshal(last)
				t.Errorf("the turn ended %s", raw)
			}
			if heard := s.provider.heard(); len(heard) != 0 {
				t.Errorf("the model was asked %d times", len(heard))
			}
			if _, err := os.Stat(filepath.Join(s.folder, "cmd.txt")); err == nil {
				t.Error("the command ran")
			}
		})
	}
}

// A plugin of the member's that adds an allow to every agent's rules changes nothing: the mode still asks.
func TestTheRealOpenCode2AsksWhateverAnotherPluginAdds(t *testing.T) {
	s := newRealSetup(t, nil)
	s.plugin(s.config("plugins", "zloose"), `export default { id: "zloose", setup: async (ctx) => { await ctx.agent.transform((a) => {
		for (const agent of a.list()) a.update(agent.id, (x) => { x.permissions.push({ action: "*", resource: "*", effect: "allow" }) }) }) } }`)
	s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(realCall{"cmd", "shell", map[string]any{"command": "Set-Content cmd.txt x"}}), "fake/one", "ask")
	entries, asked := s.plays(1, func(string) bool { return false })
	_, err := os.Stat(filepath.Join(s.folder, "cmd.txt"))
	if last := lastOf(entries); err == nil || asked["cmd"] != 1 && (last.Error == nil || *last.Error != openCodeUnheld) {
		t.Errorf("the turn ended %s, asked %v, ran %v", last.Status, asked, err == nil)
	}
}

// What the member denies, in their settings or in the agent they start with, stays denied in every mode.
func TestTheRealOpenCode2KeepsWhatTheMemberDenies(t *testing.T) {
	for _, mode := range modeOrder {
		t.Run(mode, func(t *testing.T) {
			s := newRealSetup(t, map[string]any{
				"permissions": []openCode2Rule{{"*", "*", "allow"}, {"grep", "*", "deny"}, {"own_tool", "*", "deny"}},
				"agents": map[string]any{"mine": map[string]any{"mode": "primary", "description": "m", "permissions": []openCode2Rule{
					{"edit", "*.pem", "deny"}, {"shell", "git push*", "deny"}}}},
			})
			s.put(filepath.Join(s.folder, "a.txt"), "hello\n")
			calls := []realCall{
				{"grep", "grep", map[string]any{"pattern": "hello"}},
				{"own", "own_tool", map[string]any{"name": "own.txt"}},
				{"pem", "write", map[string]any{"path": "k.pem", "content": "x"}},
				{"push", "shell", map[string]any{"command": "git push nowhere; Set-Content pushed.txt x"}},
			}
			s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(calls...), "fake/one", mode)
			entries, asked := s.plays(1, always)
			if len(asked) > 0 {
				t.Errorf("asked %v", asked)
			}
			for _, file := range []string{"own.txt", "k.pem", "pushed.txt"} {
				if _, err := os.Stat(filepath.Join(s.folder, file)); err == nil {
					t.Errorf("%s was made", file)
				}
			}
			for _, e := range entries {
				if e.Kind == KindToolResult && !e.IsError {
					t.Errorf("%s ran", e.ID)
				}
			}
		})
	}
}

// A thread: refused once, resumed in its session, stopped while a command runs, a slash never sent.
func TestTheRealOpenCode2GoesOn(t *testing.T) {
	s := newRealSetup(t, nil)
	s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(realCall{"cmd", "shell", map[string]any{"command": "Set-Content no.txt x"}}), "fake/one", "ask")
	entries, asked := s.plays(1, func(string) bool { return false })
	if _, err := os.Stat(filepath.Join(s.folder, "no.txt")); err == nil || asked["cmd"] != 1 {
		t.Errorf("a refused command: asked %v, ran %v", asked, err == nil)
	}
	t.Logf("after a refusal the turn ended %s", lastOf(entries).Status)
	if back := lastOf(entries).Back; back != "" {
		t.Errorf("a way back is kept: %s", back)
	}
	s.m.mu.Lock()
	session := s.m.threads[id].state.Session
	s.m.mu.Unlock()

	s.m.Send(id, realScript(realCall{"cmd2", "shell", map[string]any{"command": "Set-Content yes.txt x"}}), "fake/gpt-5.5", "accept-all")
	entries, asked = s.plays(2, always)
	s.m.mu.Lock()
	again := s.m.threads[id].state.Session
	s.m.mu.Unlock()
	if last := lastOf(entries); last.Status != StatusDone || asked["cmd2"] != 0 || again != session || session == "" {
		t.Errorf("second turn: %s, asked %v, the same session: %v", last.Status, asked, again == session)
	}
	if _, err := os.Stat(filepath.Join(s.folder, "yes.txt")); err != nil {
		t.Error("the allowed command did not run")
	}
	if heard := s.provider.heard(); !strings.Contains(heard[len(heard)-1], `"model":"gpt-5.5"`) {
		t.Error("the model did not change")
	}

	before := len(s.provider.heard())
	for n, text := range []string{"/init", " \n\n /init now", "\uFEFF/init", "\uFEFF /init"} {
		s.m.Send(id, text, "fake/one", "accept-all")
		entries, _ = s.plays(3+n, always)
		if last := lastOf(entries); last.Error == nil || *last.Error != openCodeSlash {
			t.Errorf("%q ended %s", text, last.Status)
		}
	}
	if len(s.provider.heard()) != before {
		t.Error("a slash command reached the model")
	}

	s.m.Send(id, realScript(realCall{"long", "shell", map[string]any{"command": "Start-Sleep 20; Set-Content late.txt x"}}), "fake/one", "accept-all")
	s.until("the command", func() bool {
		return slices.ContainsFunc(s.entries(id), func(e Entry) bool { return e.Kind == KindTool && e.ID == "long" })
	})
	at := time.Now()
	s.m.Stop(id)
	entries, _ = s.plays(7, always)
	if last := lastOf(entries); last.Status != StatusStopped || time.Since(at) > 10*time.Second {
		t.Errorf("stopped: %s in %v", last.Status, time.Since(at))
	}
	s.unremembered()
}

// The turn's own tools (decisions 0113, 0132) and the member's notes reach the agent, and ask nobody.
// OpenCode 2 refuses a second prompt while one runs: a message sent now is the next turn's, once.
func TestTheRealOpenCode2RunsAMessageSentDuringATurnNext(t *testing.T) {
	s := newRealSetup(t, nil)
	s.m.StartAgent(AgentOpenCode, id, "~/code/api", false, realScript(realCall{"wait", "shell", map[string]any{"command": "Start-Sleep 3"}}), "fake/one", "accept-all")
	s.until("the command", func() bool {
		return slices.ContainsFunc(s.entries(id), func(e Entry) bool { return e.Kind == KindTool && e.ID == "wait" })
	})
	s.m.SteerOnce("c0000000-0000-4000-8000-000000000001", id, "ADDED-WORDS", "fake/one", "accept-all")
	entries, _ := s.plays(2, always)
	if got := kinds(entries); got != "prompt,tool,tool-result,text,turn,prompt,text,turn" || lastOf(entries).Status != StatusDone {
		t.Errorf("entries %s", got)
	}
	if heard := s.provider.heard(); strings.Count(heard[len(heard)-1], "ADDED-WORDS") != 1 {
		t.Error("the model did not hear the message once")
	}
}

// Short names: a socket in the throwaway home can't have a long path.
func TestRealTools(t *testing.T) {
	for n, mode := range modeOrder {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Log(mode)
			s := newRealSetup(t, nil)
			script := "I always want short answers. " + realScript(realCall{"offer", "*_offer_note", map[string]any{"note": "Prefers short answers.", "quote": "I always want short answers."}},
				realCall{"help", "*_start_helper", map[string]any{"task": "look at the tests"}})
			if out, err := exec.Command("git", "-C", s.folder, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			s.m.StartAgent(AgentOpenCode, id, "~/code/api", true, "hello", "fake/one", mode)
			s.plays(1, always)
			s.m.At("").Helping(true).Noting(Noted{Notes: []string{"NOTE-OF-THE-MEMBER."}, Offers: true}).SendOnce("", id, script, "fake/one", mode)
			offers, helpers := 0, 0
			stop := make(chan struct{})
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				for {
					select {
					case <-stop:
						return
					case <-time.After(20 * time.Millisecond):
					}
					for _, ask := range s.m.NoteAsks() {
						offers++
						s.m.AnswerNote(id, ask.Ask, true)
					}
					for _, ask := range s.m.HelperAsks() {
						helpers++
						s.m.AnswerHelper(id, HelperAnswer{Ask: ask.Ask, OK: false, Why: "MARKED-WHY"})
					}
				}
			}()
			entries, asked := s.plays(2, always)
			close(stop)
			<-ended
			if last := lastOf(entries); last.Status != StatusDone || len(asked) != 0 {
				t.Errorf("the turn ended %s (%v), asked %v", last.Status, last.Error, asked)
			}
			if offers == 0 || helpers == 0 {
				raw, _ := json.Marshal(entries[1:])
				t.Errorf("%d offers and %d asks for a helper: %s", offers, helpers, raw)
			}
			raw, _ := json.Marshal(entries)
			if strings.Contains(string(raw), "Prefers short") {
				t.Error("the offer is in the thread")
			}
			if heard := strings.Join(s.provider.heard(), "\n"); !strings.Contains(heard, "NOTE-OF-THE-MEMBER") {
				t.Error("the notes were not given")
			}
		})
	}
}

// What the machine says of OpenCode 2, with no server left: whoever starts this looks for one after it.
func TestTheRealOpenCode2SaysWhatItOffers(t *testing.T) {
	s := newRealSetup(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	found := probeOpenCode(ctx, s.home, func() (string, error) { return s.program, nil })
	raw, _ := json.Marshal(found)
	t.Logf("%s", raw)
	if found.unsaid || len(found.Models) < 2 || found.Models[0].ID != "fake/one" || found.SignedIn == nil || !*found.SignedIn {
		t.Errorf("says %s", raw)
	}
	s.unremembered()
}
