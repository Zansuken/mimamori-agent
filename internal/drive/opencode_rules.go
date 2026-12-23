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

// openCodePermissions are a mode's rules, then the member's own denials, which hold in every mode.
func openCodePermissions(mode string, denials openCodeRules) object {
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
			member{"webfetch", "ask"}, member{"websearch", "ask"}, member{"external_directory", "ask"})
		rules = append(rules, never...)
	default:
		rules = append(append(object{{"*", "ask"}}, reads...), member{"external_directory", "ask"}, member{"doom_loop", "ask"})
		rules = append(rules, never...)
		if mode == "accept-edits" {
			rules = append(rules, member{"edit", "allow"})
		}
	}
	for _, d := range denials {
		rules = rules.deny(d.Permission, d.Pattern)
	}
	return rules
}

// deny adds a denial after what the object says of that permission, or where it is first said.
func (o object) deny(permission, pattern string) object {
	i := slices.IndexFunc(o, func(m member) bool { return m.name == permission })
	if pattern == "*" {
		if i < 0 {
			return append(o, member{permission, "deny"})
		}
		o[i].value = "deny"
		return o
	}
	if i < 0 {
		return append(o, member{permission, object{{pattern, "deny"}}})
	}
	patterns, ok := o[i].value.(object)
	if !ok {
		patterns = object{{"*", o[i].value}}
	}
	patterns = slices.DeleteFunc(patterns, func(m member) bool { return m.name == pattern })
	o[i].value = append(patterns, member{pattern, "deny"})
	return o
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

// denials are the member's, everywhere and in the agent they start with.
func (c openCodeMember) denials() openCodeRules {
	agent := c.DefaultAgent
	if agent == "" {
		agent = "build"
	}
	var denials openCodeRules
	for _, raw := range []json.RawMessage{c.Permission, c.Agent[agent].Permission} {
		for _, rule := range flattenPermission(raw) {
			if rule.Action == "deny" {
				denials = append(denials, rule)
			}
		}
	}
	return denials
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
func openCodeContentOf(own string, agent, model, mode, shell, plugin string, instructions []string, denials openCodeRules) (string, error) {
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
	agents[agent] = object{{"mode", "primary"}, {"permission", openCodePermissions(mode, denials)}}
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
