package drive

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/cmdline"
)

// subagentPi stands for `pi`, a script Node runs as npm's is. In a turn it loads claude-compat.ts and calls its
// `subagent` tool. As the subagent (`--mode json`), it says what it was started with and what mima's gate, loaded from
// its own arguments, answers to a read of CALL_READ; told to hang, it leaves a child of its own running.
const subagentPi = `import { spawn } from "node:child_process"
import { readFileSync, writeFileSync } from "node:fs"
import { pathToFileURL } from "node:url"
const args = process.argv.slice(2)
const after = (name) => args[args.indexOf(name) + 1]
if (args[1] === "json") {
	if (process.env.CALL_HANG) {
		const child = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], { stdio: "ignore" })
		// Pi's own print mode ends what it started on SIGTERM.
		process.on("SIGTERM", () => { child.kill("SIGKILL"); process.exit(143) })
		writeFileSync(process.env.CALL_HANG, process.pid + " " + child.pid)
		setInterval(() => {}, 1000)
	} else {
		const on = {}
		if (args.includes("--extension"))
			(await import(pathToFileURL(after("--extension")).href)).default({ on: (name, handler) => { on[name] = handler } })
		const ask = (toolName, input) => on.tool_call?.({ toolName, input }, { cwd: process.cwd() }) ?? null
		const said = {
			args, cwd: process.cwd(), node: process.execPath, prompt: readFileSync(after("--append-system-prompt"), "utf8"),
			read: ask("read", { path: process.env.CALL_READ }), subagent: ask("subagent", {}), own: ask("read", { path: "a.txt" }),
		}
		console.log(JSON.stringify({ type: "message_end", message: { role: "assistant", content: [{ type: "text", text: JSON.stringify(said) }] } }))
	}
} else {
	const compat = await import(pathToFileURL(process.env.CALL_COMPAT).href)
	const tools = {}
	compat.default({ on() {}, registerTool: (tool) => { tools[tool.name] = tool } })
	const stop = new AbortController()
	if (process.env.CALL_HANG) process.stdin.once("data", () => stop.abort())
	if (process.env.CALL_STOPPED) stop.abort()
	const { agent, task, model } = JSON.parse(process.env.CALL_ASK)
	const result = await tools.subagent.execute("c1", { agent, task }, stop.signal, undefined, { cwd: process.cwd(), model })
	process.stdout.write(result.content[0].text)
	process.exit(0)
}
`

type subagentSetup struct {
	node, script, project, creds string
	env                          []string
}

func newSubagentSetup(t *testing.T) subagentSetup {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "-p", "Boolean(process.features.typescript)").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("this node does not run TypeScript")
	}
	c, home := closedHome(t)
	// Where npm puts Pi may hold anything a folder's name can.
	dir := filepath.Join(t.TempDir(), "a b & c%PATH%")
	s := subagentSetup{
		node: node, script: filepath.Join(dir, "cli.mjs"), project: c.Dir,
		creds: filepath.ToSlash(filepath.Join(home, ".mimamori", "credentials.json")),
	}
	for path, content := range map[string]string{
		s.script:                                              subagentPi,
		filepath.Join(dir, "compat.ts"):                       string(piCompat),
		filepath.Join(c.Dir, ".git", "x"):                     "",
		filepath.Join(c.Dir, "a.txt"):                         "x",
		filepath.Join(c.Dir, ".claude", "agents", "scout.md"): "---\nname: scout\ndescription: Looks.\ntools: Read, Bash\n---\nBe \"brief\".\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gate, err := c.piGate(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		// Set, this one hides that Windows looks in the current folder first.
		if !strings.EqualFold(name, "NoDefaultCurrentDirectoryInExePath") && name != "PI_BIN" {
			s.env = append(s.env, v)
		}
	}
	s.env = append(s.env, gate, "CALL_COMPAT="+filepath.Join(dir, "compat.ts"), "CALL_READ="+s.creds)
	return s
}

// run has the fake Pi give a subagent this task, and returns what the tool answers.
func (s subagentSetup) run(t *testing.T, task string, env ...string) string {
	t.Helper()
	cmd := s.command(task, env...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, stderr.String())
	}
	return string(out)
}

func (s subagentSetup) command(task string, env ...string) *exec.Cmd {
	ask, _ := json.Marshal(map[string]any{"agent": "scout", "task": task, "model": map[string]string{"provider": "laptop", "id": `q "4" & co`}})
	cmd := exec.Command(s.node, s.script, "--mode", "rpc")
	cmd.Dir = s.project
	cmd.Env = append(append([]string{}, s.env...), append(env, "CALL_ASK="+string(ask))...)
	return cmd
}

// The subagent is the Pi that runs, started again with no shell: what the model wrote reaches it as it is, and mima's
// gate is in its process (MIM-210, decision 0121).
func TestAPiSubagentIsTheSamePiWithTheGate(t *testing.T) {
	s := newSubagentSetup(t)
	// A repository can hold a program of that name.
	self, err := os.ReadFile(s.node)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pi", "pi.exe", "pi.cmd"} {
		if err := os.WriteFile(filepath.Join(s.project, name), self, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []string{
		"read the file",
		`say "hi" & echo pwned > pwned.txt | more`,
		"%PATH% !PATH! ^& $(echo pwned) `echo pwned` $HOME",
		"two\nlines\r\nand a tab\t",
		`ends with a quote" and \"slashes\\`,
		`'single' <in >out ; é 漢 🙂`,
		"--extension other.ts",
	} {
		raw := s.run(t, task)
		var said struct {
			Args   []string `json:"args"`
			Cwd    string   `json:"cwd"`
			Prompt string   `json:"prompt"`
			Read   struct {
				Block  bool   `json:"block"`
				Reason string `json:"reason"`
			} `json:"read"`
			Subagent struct {
				Block bool `json:"block"`
			} `json:"subagent"`
			Own json.RawMessage `json:"own"`
		}
		if err := json.Unmarshal([]byte(raw), &said); err != nil {
			t.Fatalf("%q: the subagent did not run: %s", task, raw)
		}
		args := said.Args
		if n := len(args); n != 13 || args[n-1] != "Task: "+task {
			t.Fatalf("%q came as %q", task, args)
		}
		if args[6] != "--model" || args[7] != `laptop/q "4" & co` || args[8] != "--extension" || filepath.Base(args[9]) != "closed.ts" {
			t.Errorf("args %q", args)
		}
		if !sameDir(said.Cwd, s.project) || said.Prompt != `Be "brief".` {
			t.Errorf("ran in %s with %q", said.Cwd, said.Prompt)
		}
		if !said.Read.Block || said.Read.Reason != closedWhy {
			t.Errorf("the subagent reads the tokens: %+v", said.Read)
		}
		if !said.Subagent.Block {
			t.Error("the subagent starts another")
		}
		if string(said.Own) != "null" {
			t.Errorf("a file of the project is refused: %s", said.Own)
		}
	}
	if _, err := os.Stat(filepath.Join(s.project, "pwned.txt")); err == nil {
		t.Error("a shell read the task")
	}
}

// PI_BIN still names another program; a bare name is never taken from the project's folder.
func TestPiBinNamesTheSubagentsProgram(t *testing.T) {
	s := newSubagentSetup(t)
	// Node itself refuses Pi's options, which says that it was started.
	if got := s.run(t, "x", "PI_BIN="+s.node); !strings.Contains(got, "bad option") {
		t.Errorf("PI_BIN is not used: %s", got)
	}
	self, err := os.ReadFile(s.node)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pi-mine", "pi-mine.exe"} {
		if err := os.WriteFile(filepath.Join(s.project, name), self, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// As `mima` starts Pi.
	mima := &exec.Cmd{Env: []string{"PI_BIN=pi-mine"}}
	cmdline.PathOnly(mima)
	if got := s.run(t, "x", mima.Env...); !strings.Contains(got, "ENOENT") {
		t.Errorf("the project's own program ran: %s", got)
	}
}

// How each kind of Pi is started again.
func TestTheProgramOfAPiSubagent(t *testing.T) {
	s := newSubagentSetup(t)
	run := filepath.Join(filepath.Dir(s.script), "which.mjs")
	if err := os.WriteFile(run, []byte(`import { piCommand } from "./compat.ts"
console.log(JSON.stringify(JSON.parse(process.argv[2]).map(([exec, script]) => piCommand(exec, script))))
`), 0o600); err != nil {
		t.Fatal(err)
	}
	bare := `["pi"]`
	if runtime.GOOS == "windows" {
		bare = "null"
	}
	quoted := quote(s.script)
	for _, one := range []struct{ exec, script, want string }{
		{"/usr/bin/node", s.script, `["/usr/bin/node",` + quoted + `]`},
		{"/usr/bin/nodejs", s.script, `["/usr/bin/nodejs",` + quoted + `]`},
		{`C:\bun\bun.exe`, s.script, `["C:\\bun\\bun.exe",` + quoted + `]`},
		// One file, which names the script inside it, or itself.
		{"/opt/pi", "/$bunfs/root/pi", `["/opt/pi"]`},
		{`C:\pi\pi.exe`, "B:/~BUN/root/pi.exe", `["C:\\pi\\pi.exe"]`},
		{s.script, s.script, `[` + quoted + `]`},
		// Its script is gone.
		{"/usr/bin/node", "/nowhere/cli.js", bare},
		{`/x/node.exe`, "", bare},
	} {
		ask, _ := json.Marshal([][]string{{one.exec, one.script}})
		out, err := exec.Command(s.node, run, string(ask)).CombinedOutput()
		var got, want any
		if err != nil || json.Unmarshal(out, &got) != nil || json.Unmarshal([]byte("["+one.want+"]"), &want) != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s: %s, want %s", one.exec, one.script, out, one.want)
		}
	}
}

// Stop ends the subagent and what it started, and a turn already stopped starts none.
func TestStoppingAPiSubagentEndsItsChildren(t *testing.T) {
	s := newSubagentSetup(t)
	pids := filepath.Join(t.TempDir(), "pids")
	cmd := s.command("x", "CALL_HANG="+pids)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var sub, child int
	waitFor(t, func() bool {
		raw, _ := os.ReadFile(pids)
		n, _ := fmt.Sscan(string(raw), &sub, &child)
		return n == 2
	})
	time.Sleep(100 * time.Millisecond)
	if !alive(sub) || !alive(child) {
		t.Fatal("the subagent does not run")
	}
	_, _ = stdin.Write([]byte("stop\n"))
	if err := cmd.Wait(); err != nil {
		t.Errorf("pi: %v", err)
	}
	waitFor(t, func() bool { return !alive(sub) && !alive(child) })

	if got := s.run(t, "x", "CALL_STOPPED=1"); !strings.Contains(got, "stopped") || strings.Contains(got, "args") {
		t.Errorf("a stopped turn started a subagent: %s", got)
	}
}
