package drive

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// OpenCode 2 (MIM-264, decision 0107 as amended): another program than version 1, driven only where it was tried. Its
// rules, its plugin (opencode2_gate.mjs) and its checks are its own. OpenCode goes on without a plugin that doesn't load,
// so nothing is prompted before the plugin's mark, which says what it reads in the process that will take the prompt.

//go:embed opencode2_gate.mjs
var openCode2Gate []byte

//go:embed opencode2_origin.mjs
var openCode2Origin []byte

// SHA-256 of the raw execute functions seen in @opencode/cli-windows-x64 2.7.0.
// A new build needs its own trial before we trust its tools.
var openCode2Sources = map[string][]string{
	"edit":      {"95f81a41329e5dee5c57a9cca772439ba62f9695b8607516dc4518ca057bc1bf"},
	"glob":      {"a84551d261a95fcb6c854f9951a2981859384967f1f072a1ba33be8d542c8351"},
	"grep":      {"61b83f9a61c73dd2fab9077618923bf3c24fe52fdb6dd0a869d8d533aab4e5e8"},
	"mcp":       {"0e849cf37fde3c8c9c41aac494a8aa40c2e4093a43c227ab1ea07e75ca8a5142"},
	"patch":     {"2d1610a2031b3d9ddec37eadce84403721291d8a7123ada5f1c15f3ca1414aa5"},
	"read":      {"05b8898cb542d532404690f6521b6a1aaa6569efbd51647cca8a753c933d93c1"},
	"shell":     {"1ba055955ee91fdc9b3566a408675f96ef964d57fe48046d0ce5b53f06a66c9e"},
	"skill":     {"a254a2b10d7ada7e787455bfe8a42baa50db373ca06bbdd7f8de83f8b46aa430"},
	"websearch": {"22914d78c6082f05e99d81934ffc0364a99d2c3f027fd0f30a5caca5f64be9f2"},
	"write":     {"1f0cff194c2b4815619b7517e97627a4d52a3d2dea02da05ada4dadde576a501"},
}

const openCodeBadSettings = "mima couldn't read OPENCODE_CONFIG_CONTENT. Use JSON without comments. Nothing ran."

const openCode2Package = `{"name":"mimamori-gate","version":"1.0.0","type":"module","exports":"./index.js"}
`

const (
	// A turn's entry is read by those a thread is shared with: no version in it (decision 0079).
	openCodeNotDriven = "mima can't drive this version of OpenCode here yet, so nothing ran. Pick another agent."
	openCodeUnheld    = "mima couldn't hold OpenCode to the permission mode, so nothing ran. One of your own OpenCode plugins may be in the way."
)

// openCodeFirstOther is the first major version that is another program, with a plugin, rules and checks of its own.
const openCodeFirstOther = 2

// openCodeTried are the versions 2 and above tried, each with its system: only they are driven. The page's list is
// apps/app/src/shared/thread-agents.ts, held to this one by testdata/contract/opencode-versions.json. Adding one is a line
// here and there, and its trial.
var openCodeTried = []struct {
	version string
	goos    string
}{
	{"2.7.0", "windows"},
}

// openCodeOS is this machine's system; a test may say another.
var openCodeOS = runtime.GOOS

// openCodeOther says whether a version is another program than version 1. One nobody could read is not called so.
func openCodeOther(said *string) bool {
	if said == nil {
		return false
	}
	major, _, _ := strings.Cut(*said, ".")
	n, err := strconv.Atoi(major)
	return err == nil && n >= openCodeFirstOther
}

// openCodeDriven says whether `mima` drives this version on this system.
func openCodeDriven(said *string, goos string) bool {
	if !openCodeOther(said) {
		return true
	}
	for _, tried := range openCodeTried {
		if tried.goos == goos && tried.version == *said {
			return true
		}
	}
	return false
}

// openCode2Rule is a rule as version 2 writes it. The last one that matches wins.
type openCode2Rule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

// openCode2Never are the tools of no mode: nobody could be asked, or they reach past the turn. Denied in the rules, the
// model isn't told of them; the plugin refuses them by name besides.
var openCode2Never = []string{
	"execute", "subagent", "question", "browser", "browser_*", "generate_image", "generate_video", "opencode_*", "automation_*", "machine*", "artifact*",
}

// openCode2Rules are what a mode says, the turn's own tools last.
func openCode2Rules(mode string, files openCodeThreadFiles, tools []string) []openCode2Rule {
	rule := func(action, effect string, resources ...string) []openCode2Rule {
		if len(resources) == 0 {
			resources = []string{"*"}
		}
		var out []openCode2Rule
		for _, resource := range resources {
			out = append(out, openCode2Rule{action, resource, effect})
		}
		return out
	}
	// Outside the folder it asks, but to read the thread's own files.
	outside := rule("external_directory", "ask")
	for _, dir := range files.dirs {
		outside = append(outside, rule("external_directory", "allow", filepath.ToSlash(dir)+"/*")...)
	}
	reads := slices.Concat(rule("read", "allow"), rule("read", "ask", "*.env", "*.env.*"), rule("read", "allow", "*.env.example"),
		rule("glob", "allow"), rule("grep", "allow"), rule("websearch", "ask"), outside)
	var rules []openCode2Rule
	switch mode {
	case "accept-all":
		rules = rule("*", "allow")
	case "plan":
		rules = append(rule("*", "deny"), reads...)
	default:
		rules = append(rule("*", "ask"), reads...)
		if mode != "accept-edits" {
			break
		}
		rules = append(rules, rule("edit", "allow")...)
		for _, name := range agentOwn {
			rules = append(rules, rule("edit", "ask", name, name+"/*", "*/"+name, "*/"+name+"/*")...)
		}
		if len(files.dirs) > 0 {
			rules = append(rules, rule("edit", "ask", "*"+files.thread+"*")...)
		}
	}
	for _, name := range openCode2Never {
		rules = append(rules, rule(name, "deny")...)
	}
	for _, name := range tools {
		rules = append(rules, rule(name, "allow")...)
	}
	return rules
}

// openCode2Off are the experiments of OpenCode 2 a driven turn runs without: its own memory (decision 0133), and those
// that reach other machines, wake a session by themselves, run more code or read settings of their own.
var openCode2Off = []string{
	"home_memory", "machines", "console_watches", "side_threads", "full_codemode", "codemode_repl", "codemode_agents", "project_overlay",
}

// openCode2Env is openCodeEnv without the variable that turns experiments on over any setting.
func openCode2Env(more ...string) []string {
	return slices.DeleteFunc(openCodeEnv(more...), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.EqualFold(name, "OPENCODE_FLAGS")
	})
}

// openCode2Says runs a command that answers and ends, with a server of its own: without `--standalone` some start one
// that stays. That server reads the member's settings whole, so it is told to leave OpenCode's memory off too.
func openCode2Says(ctx context.Context, path, dir string, args ...string) ([]byte, error) {
	content, err := openCode2Settings(os.Getenv("OPENCODE_CONFIG_CONTENT"))
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	return openCodeSays(ctx, path, dir, openCode2Env("OPENCODE_CONFIG_CONTENT="+string(raw)), append(args, "--standalone")...)
}

// openCode2Settings are the member's own OPENCODE_CONFIG_CONTENT, without the experiments a run of `mima` leaves out.
func openCode2Settings(own string) (map[string]any, error) {
	content := map[string]any{}
	if strings.TrimSpace(own) != "" {
		decoder := json.NewDecoder(strings.NewReader(own))
		decoder.UseNumber()
		if err := decoder.Decode(&content); err != nil || content == nil || !json.Valid([]byte(own)) {
			// Its words may hold the member's keys.
			return nil, errors.New("OPENCODE_CONFIG_CONTENT is not JSON")
		}
	}
	experiments := openCode2Under(content, "experimental")
	experiments["all_flags"] = false
	for _, name := range openCode2Off {
		experiments[name] = false
	}
	return content, nil
}

// openCode2Under is the object under a key, made if there is none.
func openCode2Under(content map[string]any, key string) map[string]any {
	values, _ := content[key].(map[string]any)
	if values == nil {
		values = map[string]any{}
	}
	content[key] = values
	return values
}

// openCode2Member is what `debug config` says of the member's settings that a driven turn needs. It holds their commands
// too: only these fields are read, and none leaves the machine.
type openCode2Member struct {
	model, agent string
	servers      []string
	// rules are those of the agent they start with, as their settings files say them.
	rules []openCode2Rule
}

func readOpenCode2Member(raw []byte) (openCode2Member, error) {
	type document struct {
		Info struct {
			Model  json.RawMessage `json:"model"`
			Agent  string          `json:"default_agent"`
			Agents map[string]struct {
				Permissions []openCode2Rule `json:"permissions"`
			} `json:"agents"`
			MCP struct {
				Servers map[string]json.RawMessage `json:"servers"`
			} `json:"mcp"`
		} `json:"info"`
	}
	var documents []document
	member := openCode2Member{agent: "build"}
	if err := json.Unmarshal(raw, &documents); err != nil {
		return member, errors.New("not JSON")
	}
	for _, d := range documents {
		var named string
		var apart struct {
			Provider string `json:"providerID"`
			Model    string `json:"model"`
		}
		switch {
		case json.Unmarshal(d.Info.Model, &named) == nil && named != "":
			member.model = named
		case json.Unmarshal(d.Info.Model, &apart) == nil && apart.Model != "":
			member.model = apart.Provider + "/" + apart.Model
		}
		if d.Info.Agent != "" {
			member.agent = d.Info.Agent
		}
		for name := range d.Info.MCP.Servers {
			if prefix := openCodeToolPrefix.ReplaceAllString(name, "_") + "_"; !slices.Contains(member.servers, prefix) {
				member.servers = append(member.servers, prefix)
			}
		}
	}
	for _, d := range documents {
		member.rules = append(member.rules, d.Info.Agents[member.agent].Permissions...)
	}
	slices.Sort(member.servers)
	return member, nil
}

// openCode2Credentials is how many sign-ins and keys `auth list` lists, nil when it does not say. Its answer names them:
// only their number is kept.
func openCode2Credentials(ctx context.Context, path, dir string) *int {
	out, err := openCode2Says(ctx, path, dir, "auth", "list", "--format", "json")
	var listed []struct {
		Connections []struct{} `json:"connections"`
	}
	if err != nil || json.Unmarshal(out, &listed) != nil {
		return nil
	}
	total := 0
	for _, integration := range listed {
		total += len(integration.Connections)
	}
	return &total
}

// prepare2 is prepare for version 2: the plugin written, the member's settings read, what the process is given. Nothing
// is proven yet: marked does that, in the process itself.
func (d openCode) prepare2(ctx context.Context, t *thread, path, dir string, msg message) (openCodeRun, string) {
	m := d.m
	run := openCodeRun{two: true, shell: "shell"}
	// Its copies take the whole conversation: this turn keeps no place to go back to (decision 0116).
	m.mu.Lock()
	if i := len(t.points.List) - 1; i >= 0 && t.points.List[i].Open {
		t.points.List[i].Place = place{}
	}
	m.mu.Unlock()
	own := filepath.Join(credentials.Dir(m.opts.Home), "agents", "opencode2")
	var raw [28]byte
	_, _ = rand.Read(raw[:])
	run.agent = "mima-" + hex.EncodeToString(raw[:12])
	run.nonce = hex.EncodeToString(raw[12:])
	run.asked = filepath.Join(own, "asked-"+run.agent)
	run.loaded = filepath.Join(own, "marked-"+run.agent)
	failed := func(what string, err error) (openCodeRun, string) {
		m.opts.Log("thread %s: %s: %v", t.id, what, pathless.Bare(err))
		if ctx.Err() != nil {
			return run, openCodeSilent
		}
		return run, openCodeUnheld
	}
	if _, err := openCode2Settings(os.Getenv("OPENCODE_CONFIG_CONTENT")); err != nil {
		return run, openCodeBadSettings
	}
	plugin := filepath.Join(own, "gate")
	for id, code := range map[string][]byte{"gate": openCode2Gate, "origin": openCode2Origin} {
		folder := filepath.Join(own, id)
		for name, content := range map[string][]byte{"package.json": []byte(strings.Replace(openCode2Package, "mimamori-gate", "mimamori-"+id, 1)), "index.js": code} {
			// Another thread's OpenCode may be reading it: written only when it isn't this one, and whole at once.
			if had, err := os.ReadFile(filepath.Join(folder, name)); err == nil && bytes.Equal(had, content) {
				continue
			}
			if err := writeAtomic(folder, filepath.Join(folder, name), content); err != nil {
				return failed("the OpenCode plugin was not written", err)
			}
		}
	}
	out, err := openCode2Says(ctx, path, dir, "debug", "config")
	if err != nil {
		return failed("opencode debug config", err)
	}
	member, err := readOpenCode2Member(out)
	if err != nil {
		return failed("opencode debug config", err)
	}
	instructions := openCodeInstructions(dir)
	if msg.mode == "plan" {
		note := filepath.Join(own, "plan.md")
		if err := writeAtomic(own, note, []byte(openCodePlan)); err != nil {
			return failed("the Plan mode note was not written", err)
		}
		instructions = append(instructions, note)
	}
	if msg.notes != nil && msg.notes.file != "" {
		instructions = append(instructions, msg.notes.file)
	}
	tools := msg.tools.openCodeTools()
	run.rules = openCode2Rules(msg.mode, openCodeThreadFiles{thread: t.id, dirs: m.readableDirs(t.id)}, tools)
	// Windows PowerShell is the one shell tried, whatever the member's own is.
	shell := "powershell.exe"
	run.mark = "Out-Null"
	if openCodeOS != "windows" {
		shell, run.mark = openCodeShell("")
	}
	content, err := openCode2Content(os.Getenv("OPENCODE_CONFIG_CONTENT"), run.agent, msg.model, shell, plugin, instructions, run.rules)
	if err != nil {
		return failed("the settings", err)
	}
	program, err := os.Executable()
	if err != nil {
		return failed("the gate", err)
	}
	gate, err := json.Marshal(map[string]any{
		"nonce": run.nonce, "agent": run.agent, "mode": msg.mode, "line": run.mark, "asked": run.asked, "mark": run.loaded,
		"rules": run.rules, "starts": member.agent, "theirs": orNone(member.rules), "mcp": orNone(member.servers), "helpers": tools, "own": agentOwn, "sources": openCode2Sources,
		"closed": []string{program, "closed-gate", m.closure(t, dir).moving(AgentOpenCode).word()},
	})
	if err != nil {
		return failed("the gate", err)
	}
	run.env = openCode2Env("OPENCODE_CONFIG_CONTENT="+content, "MIMA_OPENCODE_GATE="+string(gate), ThreadEnv+"="+t.id)
	return run, ""
}

// orNone is a list as JSON writes an empty one.
func orNone[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// openCode2Content is OPENCODE_CONFIG_CONTENT: the member's own, with `mima`'s agent, plugin and shell, and without
// OpenCode's own memory.
func openCode2Content(own, agent, model, shell, plugin string, instructions []string, rules []openCode2Rule) (string, error) {
	content, err := openCode2Settings(own)
	if err != nil {
		return "", err
	}
	openCode2Under(content, "agents")[agent] = map[string]any{"mode": "primary", "description": "Mimamori", "permissions": rules}
	content["default_agent"], content["shell"] = agent, shell
	if model != "default" {
		content["model"] = model
	}
	plugins, _ := content["plugins"].([]any)
	content["plugins"] = append(plugins, filepath.Join(filepath.Dir(plugin), "origin"), plugin)
	if len(instructions) > 0 {
		told, _ := content["instructions"].([]any)
		for _, file := range instructions {
			told = append(told, file)
		}
		content["instructions"] = told
	}
	raw, err := json.Marshal(content)
	return string(raw), err
}

// openCodeMarkWait bounds the wait for the plugin's mark: it takes some tens of milliseconds.
var openCodeMarkWait = 10 * time.Second

// marked asks the plugin for its mark and compares it with what `mima` gave: the session, the agent and the model set in
// it, and the rules, as the process that will take the prompt reads them. It says why the turn can't be held, or "".
func (p *openCodeTurn) marked(session, model string) string {
	ask, _ := json.Marshal(map[string]string{"nonce": p.run.nonce, "session": session})
	if err := writeAtomic(filepath.Dir(p.run.asked), p.run.asked, ask); err != nil {
		return "the plugin was not asked"
	}
	var mark struct {
		Nonce   string          `json:"nonce"`
		Session string          `json:"session"`
		Agent   string          `json:"agent"`
		Model   string          `json:"model"`
		Rules   []openCode2Rule `json:"rules"`
	}
	for until := time.Now().Add(openCodeMarkWait); ; time.Sleep(20 * time.Millisecond) {
		if raw, err := os.ReadFile(p.run.loaded); err == nil {
			if json.Unmarshal(raw, &mark) != nil {
				return "its mark does not read"
			}
			break
		}
		p.m.mu.Lock()
		stopping := p.t.stopping || p.m.closing
		p.m.mu.Unlock()
		if stopping || time.Now().After(until) {
			return "the plugin left no mark"
		}
	}
	switch {
	case mark.Nonce != p.run.nonce:
		return "the mark is another turn's"
	case mark.Session != session:
		return "the mark is another session's"
	case mark.Agent != p.run.agent:
		return "the session has another agent"
	case model != "default" && mark.Model != model:
		return "the session has another model"
	case !openCode2Holds(mark.Rules, p.run.rules):
		return "its rules are not the mode's"
	}
	return ""
}

// openCode2Holds says whether an agent's rules are those given: whole, in their order, and followed by denials at most
// (OpenCode adds some of its own).
func openCode2Holds(shown, given []openCode2Rule) bool {
	if len(given) == 0 {
		return false
	}
	for at := len(shown) - len(given); at >= 0; at-- {
		if slices.Equal(shown[at:at+len(given)], given) {
			return !slices.ContainsFunc(shown[at+len(given):], func(r openCode2Rule) bool { return r.Effect != "deny" })
		}
	}
	return false
}

// unheld logs why a turn of version 2 can't be held, and is the sentence that ends it.
func (p *openCodeTurn) unheld(why string) error {
	p.m.opts.Log("thread %s: OpenCode can't be held: %s", p.t.id, why)
	return shownError(openCodeUnheld)
}

// openCode2Output is a call's result: version 2 writes it as the call's content, or as an error.
func openCode2Output(u openCodeUpdate) string {
	var blocks []struct {
		Type    string `json:"type"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(u.Content, &blocks)
	var texts []string
	for _, block := range blocks {
		if block.Type == "content" && block.Content.Text != "" {
			texts = append(texts, block.Content.Text)
		}
	}
	if len(texts) == 0 {
		return u.Output.Error
	}
	return strings.Join(texts, "\n")
}

// openCode2Request is an edit an approval is about, as its member reads it: the file, what goes and what comes.
// False: it is no edit.
func openCode2Request(input map[string]any, masker *mask.Masker) (string, bool) {
	text := func(name string) string { s, _ := input[name].(string); return s }
	signed := func(sign, text string) string {
		if text == "" {
			return ""
		}
		return sign + strings.ReplaceAll(strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n", "\n"+sign) + "\n"
	}
	out := ""
	_, edits := input["newString"]
	_, writes := input["content"]
	switch {
	case text("patchText") != "":
		out = text("patchText")
	case text("path") == "":
		return "", false
	case edits:
		out = signed("-", text("oldString")) + signed("+", text("newString"))
		if all, _ := input["replaceAll"].(bool); all {
			out = "Every place it is found:\n" + out
		}
	case writes:
		out = signed("+", text("content"))
	default:
		return "", false
	}
	if touchesEnv(input) {
		out = maskPatch(out, masker)
	}
	if text("path") != "" {
		out = text("path") + "\n\n" + out
	}
	return strings.TrimRight(out, "\n"), true
}

// openCode2Listed reads `models`: one id to a line. Neither a name nor a level is said.
func openCode2Listed(out []byte) []openCodeModel {
	var models []openCodeModel
	for line := range strings.Lines(ansiCodes.ReplaceAllString(string(out), "")) {
		if id := strings.TrimSpace(line); strings.Contains(id, "/") && !strings.ContainsAny(id, ` {}"`) {
			models = append(models, openCodeModel{id: id})
		}
	}
	return models
}

// probeOpenCode2 is the rest of probeOpenCode for a version 2 that is driven, with no server left behind.
func probeOpenCode2(ctx context.Context, path, dir string) (listed []openCodeModel, mine string, credentialed *int, said bool) {
	// One after the other: on a machine's first start, two at once left one without an answer (seen).
	if out, err := openCode2Says(ctx, path, dir, "models"); err == nil {
		listed, said = openCode2Listed(out), true
	}
	if out, err := openCode2Says(ctx, path, dir, "debug", "config"); err == nil {
		member, _ := readOpenCode2Member(out)
		mine = member.model
	}
	credentialed = openCode2Credentials(ctx, path, dir)
	return listed, mine, credentialed, said
}
