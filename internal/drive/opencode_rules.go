package drive

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// What makes OpenCode ask (decision 0107): the rules of an agent only `mima`'s own process knows, given to it in
// OPENCODE_CONFIG_CONTENT. Nothing is written in the member's settings.

// openCodeRule is a rule as OpenCode flattens it. The last one that matches wins.
type openCodeRule struct {
	Permission string `json:"permission"`
	Pattern    string `json:"pattern"`
	Action     string `json:"action"`
}

type openCodeRules []openCodeRule

// decide is what OpenCode does of a call: "ask" when no rule says.
func (r openCodeRules) decide(permission, pattern string) string {
	for _, rule := range slices.Backward(r) {
		if openCodeMatches(rule.Permission, permission) && openCodeMatches(rule.Pattern, pattern) {
			return rule.Action
		}
	}
	return "ask"
}

// openCodeMatches is OpenCode's wildcard: `*` any run, `?` any character, and a trailing ` *` also nothing at all.
func openCodeMatches(wildcard, value string) bool {
	expr := regexp.QuoteMeta(strings.ReplaceAll(wildcard, `\`, "/"))
	expr = strings.ReplaceAll(strings.ReplaceAll(expr, `\*`, ".*"), `\?`, ".")
	if rest, ok := strings.CutSuffix(expr, " .*"); ok {
		expr = rest + "( .*)?"
	}
	matched, err := regexp.MatchString("(?is)^"+expr+"$", strings.ReplaceAll(value, `\`, "/"))
	return err == nil && matched
}

// object is a JSON object written in its own order: in a permission block, the order is the meaning.
type object []member

type member struct {
	name  string
	value any
}

func (o object) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, m := range o {
		name, err := json.Marshal(m.name)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = append(append(append(out, name...), ':'), value...)
	}
	return append(out, '}'), nil
}

// openCodeThreadFiles are a thread's files (decision 0119): their folder, which OpenCode reads without asking. It is outside
// the project, so where edits are accepted a write there is asked for by name.
type openCodeThreadFiles struct {
	thread string
	dirs   []string
}

// openCodePermissions are a mode's rules, as the member's own leave them: what theirs decide to deny stays denied, in
// every mode. theirs are the member's rules, in the order OpenCode reads them.
func openCodePermissions(mode string, theirs openCodeRules, files openCodeThreadFiles) object {
	rules := openCodeModeRules(mode, files)
	if len(theirs) == 0 {
		return rules
	}
	// denied says whether theirs deny a permission whole. Their catch-all's denial is taken back by any later rule for
	// the whole of it, a denial by name only by a later one naming it: theirs may be read more strictly than OpenCode
	// reads them, never less. A rule for some patterns only takes nothing back.
	denied := func(name string) bool {
		all, named := false, false
		for _, rule := range theirs {
			switch {
			case rule.Pattern != "*" || !openCodeMatches(rule.Permission, name):
			case rule.Permission == "*":
				all = rule.Action == "deny"
			default:
				all, named = false, rule.Action == "deny"
			}
		}
		return all || named
	}
	// The catch-all first, then the other wildcard names, then the plain ones: a later key wins, so each says all of its
	// own answer.
	names, wild, plain := map[string]bool{}, []string{}, []string{}
	add := func(name string) {
		switch {
		case name == "*" || names[name]:
		case strings.ContainsAny(name, "*?"):
			wild = append(wild, name)
		default:
			plain = append(plain, name)
		}
		names[name] = true
	}
	for _, m := range rules {
		add(m.name)
	}
	for _, rule := range theirs {
		add(rule.Permission)
	}
	var out object
	all := denied("*")
	for _, name := range slices.Concat([]string{"*"}, wild, plain) {
		i := slices.IndexFunc(rules, func(m member) bool { return m.name == name })
		var value object
		switch {
		case denied(name):
			value = object{{"*", "deny"}}
		case i >= 0:
			value = openCodePatterns(rules[i].value)
		case all:
			// Loosened after their catch-all: the mode's catch-all answers again. The mode's is its first rule.
			value = openCodePatterns(rules[0].value)
		}
		for _, rule := range theirs {
			if rule.Action == "deny" && rule.Pattern != "*" && openCodeMatches(rule.Permission, name) {
				value = slices.DeleteFunc(value, func(m member) bool { return m.name == rule.Pattern })
				value = append(value, member{rule.Pattern, "deny"})
			}
		}
		switch {
		case len(value) == 0:
		case len(value) == 1 && value[0].name == "*":
			out = append(out, member{name, value[0].value})
		default:
			out = append(out, member{name, value})
		}
	}
	return out
}

// openCodePatterns is a permission's value as patterns, a copy of its own.
func openCodePatterns(value any) object {
	if patterns, ok := value.(object); ok {
		return slices.Clone(patterns)
	}
	return object{{"*", value}}
}

// openCodeModeRules are what a mode itself says. The catch-all comes first.
func openCodeModeRules(mode string, files openCodeThreadFiles) object {
	// Outside the folder it asks, but to read the thread's own files.
	var outside any = "ask"
	if len(files.dirs) > 0 {
		patterns := object{{"*", "ask"}}
		for _, dir := range files.dirs {
			patterns = append(patterns, member{dir + "/*", "allow"})
		}
		outside = patterns
	}
	// A subagent's requests, and a question, never come back to `mima`.
	never := []member{{"task", "deny"}, {"question", "deny"}, {"plan_enter", "deny"}, {"plan_exit", "deny"}}
	reads := []member{
		{"read", object{{"*", "allow"}, {"*.env", "ask"}, {"*.env.*", "ask"}, {"*.env.example", "allow"}}},
		{"glob", "allow"}, {"grep", "allow"}, {"list", "allow"}, {"todowrite", "allow"},
	}
	var rules object
	switch mode {
	case "accept-all":
		rules = append(object{{"*", "allow"}}, never...)
	case "plan":
		rules = append(append(object{{"*", "deny"}}, reads...),
			member{"webfetch", "ask"}, member{"websearch", "ask"}, member{"external_directory", outside})
		rules = append(rules, never...)
	default:
		rules = append(append(object{{"*", "ask"}}, reads...), member{"external_directory", outside}, member{"doom_loop", "ask"})
		rules = append(rules, never...)
		if mode == "accept-edits" {
			edits := openCodeEditRules()
			if len(files.dirs) > 0 {
				// An edit is named by its way from the project, which holds the thread's id.
				edits = append(edits, member{"*" + files.thread + "*", "ask"})
			}
			rules = append(rules, member{"edit", edits})
		}
	}
	return rules
}

// openCodeEditRules let an edit go, except of what decides how an agent runs (agentOwn), at any depth. Rules see a name
// only: what a link hides is the gate's to refuse (opencode_gate.mjs).
func openCodeEditRules() object {
	rules := object{{"*", "allow"}}
	for _, name := range agentOwn {
		for _, pattern := range []string{name, name + "/*", "*/" + name, "*/" + name + "/*"} {
			rules = append(rules, member{pattern, "ask"})
		}
	}
	return rules
}

// openCodeMember is what `opencode debug config` says of the member's settings that a driven turn needs. It holds
// their keys and commands too: only these fields are read, and none leaves the machine.
type openCodeMember struct {
	Model        string          `json:"model"`
	DefaultAgent string          `json:"default_agent"`
	Shell        string          `json:"shell"`
	Permission   json.RawMessage `json:"permission"`
	Agent        map[string]struct {
		Permission json.RawMessage `json:"permission"`
	} `json:"agent"`
	MCP map[string]json.RawMessage `json:"mcp"`
}

// openCodeTools are the server's tools as OpenCode names them, none without a server.
func (s *toolServer) openCodeTools() []string {
	if s == nil {
		return []string{}
	}
	return s.tools(openCodeToolPrefix.ReplaceAllString(s.name, "_") + "_")
}

var openCodeToolPrefix = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// mcpPrefixes are what the names of the member's MCP tools start with.
func (c openCodeMember) mcpPrefixes() []string {
	prefixes := []string{}
	for name := range c.MCP {
		prefixes = append(prefixes, openCodeToolPrefix.ReplaceAllString(name, "_")+"_")
	}
	slices.Sort(prefixes)
	return prefixes
}

// rules are the member's own, everywhere and then in the agent they start with: the order OpenCode reads them in.
func (c openCodeMember) rules() openCodeRules {
	agent := c.DefaultAgent
	if agent == "" {
		agent = "build"
	}
	return append(flattenPermission(c.Permission), flattenPermission(c.Agent[agent].Permission)...)
}

// flattenPermission reads a permission block, one word or an object, in its own order.
func flattenPermission(raw json.RawMessage) openCodeRules {
	var word string
	if json.Unmarshal(raw, &word) == nil {
		return openCodeRules{{"*", "*", word}}
	}
	var rules openCodeRules
	names, values := ordered(raw)
	for _, name := range names {
		if json.Unmarshal(values[name], &word) == nil {
			rules = append(rules, openCodeRule{name, "*", word})
			continue
		}
		patterns, actions := ordered(values[name])
		for _, pattern := range patterns {
			if json.Unmarshal(actions[pattern], &word) == nil {
				rules = append(rules, openCodeRule{name, pattern, word})
			}
		}
	}
	return rules
}

// openCodeShell is the shell a driven turn runs with, and the command that does nothing in it. The member's own is kept
// when it is one of those OpenCode reads commands of; else it is named, so that the line matches it.
func openCodeShell(configured string) (shell, mark string) {
	kind := func(path string) string {
		name := strings.ToLower(path[strings.LastIndexAny(path, `/\`)+1:])
		switch strings.TrimSuffix(name, ".exe") {
		case "powershell", "pwsh":
			return "Out-Null"
		case "bash", "sh", "zsh", "dash", "ksh":
			return ":"
		}
		return ""
	}
	if mark := kind(configured); mark != "" {
		return configured, mark
	}
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("pwsh"); err == nil {
			return "pwsh", "Out-Null"
		}
		return "powershell.exe", "Out-Null"
	}
	if mine := os.Getenv("SHELL"); kind(mine) == ":" {
		return mine, ":"
	}
	return "/bin/sh", ":"
}

// openCodeInstructions is the project's own instructions, which go with its settings when those are left out: the first
// of the names OpenCode reads, from the folder up to its repository's.
func openCodeInstructions(dir string) []string {
	var folders []string
	for folder := dir; ; folder = filepath.Dir(folder) {
		folders = append(folders, folder)
		if _, err := os.Stat(filepath.Join(folder, ".git")); err == nil {
			break
		}
		if filepath.Dir(folder) == folder {
			folders = folders[:1]
			break
		}
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "CONTEXT.md"} {
		var found []string
		for _, folder := range folders {
			path := filepath.Join(folder, name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				found = append(found, path)
			}
		}
		if len(found) > 0 {
			return found
		}
	}
	return nil
}

// openCodeContentOf is OPENCODE_CONFIG_CONTENT: the member's own, with `mima`'s agent, plugin and shell.
func openCodeContentOf(own string, agent, model, mode, shell, plugin string, instructions []string, theirs openCodeRules, files openCodeThreadFiles, tools *toolServer) (string, error) {
	content := map[string]any{}
	if strings.TrimSpace(own) != "" {
		decoder := json.NewDecoder(bytes.NewReader([]byte(own)))
		decoder.UseNumber()
		if err := decoder.Decode(&content); err != nil {
			return "", err
		}
	}
	agents, _ := content["agent"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	permission := openCodePermissions(mode, theirs, files)
	for _, name := range tools.openCodeTools() {
		// Last, so that they win: these tools ask nobody, in any mode (decision 0113).
		permission = append(permission, member{name, "allow"})
	}
	agents[agent] = object{{"mode", "primary"}, {"permission", permission}}
	content["agent"] = agents
	content["default_agent"] = agent
	content["shell"] = shell
	if model != "default" {
		content["model"] = model
	}
	add := func(key string, values ...string) {
		list, _ := content[key].([]any)
		for _, value := range values {
			list = append(list, value)
		}
		if list != nil {
			content[key] = list
		}
	}
	add("plugin", plugin)
	add("instructions", instructions...)
	raw, err := json.Marshal(content)
	return string(raw), err
}
