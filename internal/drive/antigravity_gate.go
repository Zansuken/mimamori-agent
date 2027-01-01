package drive

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/install"
)

// The hook of a driven Antigravity turn (decision 0078, MIM-189). In "Accept edits" agy writes, unasked, files that
// decide what runs later. A `PreToolUse` hook that answers "force_ask" makes it ask the member. The hook is `mima
// agy-gate`, which answers from the turn's environment; its hooks.json is in a folder only the turn's `agy acp` is given.

// AntigravityGateEnv holds what one turn's gate answers from. Without it the gate says nothing.
const AntigravityGateEnv = "MIMA_AGY_GATE"

// agyCheck starts the prompt that only checks the gate runs: the gate stops it before a model is called.
const agyCheck = "mimamori-check "

type agyGate struct {
	Dir  string `json:"dir"`
	Word string `json:"word"`
	// Answer is what the gate ends the check with. The model is never told it, so it can't answer in the gate's place.
	Answer string `json:"answer"`
	// Closed is what no mode opens (decision 0121).
	Closed closure `json:"closed"`
	// Notes is the file of the member's notes, read here and never by agy: the turn's environment reaches every command the
	// agent runs, so it holds no note (decision 0132).
	Notes string `json:"notes,omitempty"`
}

// AntigravityCheck is the start of the check a turn's prompt carries, from its environment, or "" outside one.
func AntigravityCheck(env string) string {
	var gate agyGate
	if json.Unmarshal([]byte(env), &gate) != nil || gate.Word == "" {
		return ""
	}
	return agyCheck + gate.Word
}

// agyFileTools are agy's tools that write a file, by the names agy 1.6.4 gave them.
var agyFileTools = []string{"write_file", "edit_file"}

// agyPathArgs are the arguments a tool names a file in.
var agyPathArgs = []string{"Path", "TargetFile", "AbsolutePath", "FilePath", "OutputPath"}

// agyLeft are the tools nothing is read of. They read, or ask; or agy asks for them by itself, a command and a
// workflow's script; or their arguments are words to a subagent, whose own writes reach the gate.
var agyLeft = []string{"read_file", "search_web", "ask_question", "run_command", "run_workflow", "invoke_subagent"}

// agyWords are the arguments, in lower case, that hold words and no file's name.
var agyWords = []string{
	"brief", "content", "description", "input", "instruction", "message", "prompt", "query", "question", "replacement",
	"script", "summary", "systemprompt", "text", "title", "toolaction", "toolsummary",
}

// agyWriters are what the name of a tool that changes files is likely to hold.
var agyWriters = []string{
	"write", "edit", "create", "delete", "remove", "move", "rename", "replace", "patch", "save", "append", "copy",
}

// agyAddress starts a page's address. Any other word before `://` may be a folder's name.
var agyAddress = regexp.MustCompile(`^(?i:https?)://`)

const (
	agyAsks   = "Mimamori asks before this."
	agyNoRead = "Mimamori couldn't check this call, so it doesn't run."
)

// agyGuarded says whether a call of agy's may write into what decides how an agent runs. A tool not known here may name
// its files anywhere in its arguments, at any depth.
func agyGuarded(tool string, args map[string]any, dir string) bool {
	if slices.Contains(agyLeft, tool) {
		return false
	}
	file := slices.Contains(agyFileTools, tool)
	named := false
	for _, name := range agyPathArgs {
		if path, ok := args[name].(string); ok && path != "" {
			named = true
			if guarded(agyPath(path), dir) {
				return true
			}
		}
	}
	// A file tool that says no file can't be checked.
	if file && !named {
		return true
	}
	// target: an argument that names a file holds one.
	reaches, target := false, false
	var read func(v any, words, naming bool)
	read = func(v any, words, naming bool) {
		switch v := v.(type) {
		case string:
			if !words {
				target = target || naming && v != ""
				reaches = reaches || agyReaches(v, dir)
			}
		case []any:
			for _, item := range v {
				read(item, words, naming)
			}
		case map[string]any:
			for key, item := range v {
				name := strings.ToLower(key)
				// A list of files may be kept by their names.
				reaches = reaches || agyReaches(key, dir)
				// edit_file's Target is the text it replaces; another tool may name where it writes so.
				read(item, slices.Contains(agyWords, name) || file && name == "target", naming || agyNames(name))
			}
		}
	}
	read(args, false, false)
	writes := func(verb string) bool { return strings.Contains(strings.ToLower(tool), verb) }
	// What reads as a writer, with no file to be read, can't be checked either.
	return reaches || !file && !target && slices.ContainsFunc(agyWriters, writes)
}

// agyNames says whether an argument of this name, in lower case, names a file.
func agyNames(name string) bool {
	if name == "to" || name == "from" || name == "uri" {
		return true
	}
	held := func(part string) bool { return strings.Contains(name, part) }
	return slices.ContainsFunc([]string{"path", "file", "dir", "folder", "dest", "source", "target"}, held)
}

// agyReaches says whether a string, read as a file's name, reaches a protected place. Several lines and a page's address
// name no file.
func agyReaches(s, dir string) bool {
	if s == "" || len(s) > 4096 || strings.ContainsAny(s, "\n\r\x00") {
		return false
	}
	if rest, ok := strings.CutPrefix(s, "file://"); ok {
		s = rest
	} else if agyAddress.MatchString(s) {
		return false
	}
	path := agyPath(s)
	// By its name alone, a pattern included.
	if slices.ContainsFunc(strings.Split(filepath.ToSlash(path), "/"), owns) {
		return true
	}
	if !filepath.IsAbs(path) {
		// Not joined: that would drop a "..", which after a link does not lead where the text says.
		path = dir + string(filepath.Separator) + path
	}
	// A string no file can be named by goes nowhere.
	_, ok := goesTo(path)
	return ok && guarded(path, dir)
}

// AntigravityGate answers one hook call of agy, for the event of its command line. agy lets a call go ahead when a hook
// fails, so what can't be read is denied in words. It never allows: agy keeps asking what it asks by itself.
func AntigravityGate(env, event string, in io.Reader, out io.Writer) int {
	say := func(v any) int {
		if json.NewEncoder(out).Encode(v) != nil {
			return 1
		}
		return 0
	}
	nothing := map[string]any{}
	if env == "" {
		return say(nothing)
	}
	var gate agyGate
	var input struct {
		Prompt string `json:"lastUserInput"`
		// Invocation numbers the calls to the model since the prompt, from 0.
		Invocation *int `json:"invocationNum"`
		Call       struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"toolCall"`
	}
	read := json.Unmarshal([]byte(env), &gate) == nil && gate.Dir != "" && gate.Word != "" && gate.Closed.Home != "" &&
		json.NewDecoder(io.LimitReader(in, 16<<20)).Decode(&input) == nil
	switch event {
	case "PreInvocation":
		// Anywhere in it: in Plan mode agy puts `/plan ` before the prompt. The word is the turn's own.
		if read && strings.Contains(input.Prompt, agyCheck+gate.Word) {
			return say(map[string]any{
				"injectSteps":         []any{map[string]any{"errorMessage": map[string]string{"userMessage": gate.Answer}}},
				"terminationBehavior": "terminate",
			})
		}
		if read && gate.Notes != "" && input.Invocation != nil && *input.Invocation == 0 {
			if block, err := os.ReadFile(gate.Notes); err == nil {
				return say(map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]string{"systemMessage": string(block)}}}})
			}
		}
	case "PreToolUse":
		switch {
		case !read || input.Call.Name == "":
			return say(map[string]string{"decision": "deny", "reason": agyNoRead})
		}
		args, _ := json.Marshal(input.Call.Args)
		switch refused := gate.Closed.told(input.Call.Name, args, gate.Dir); {
		case refused != "":
			return say(map[string]string{"decision": "deny", "reason": refused})
		case agyGuarded(input.Call.Name, input.Call.Args, gate.Dir):
			return say(map[string]string{"decision": "force_ask", "reason": agyAsks})
		}
	}
	return say(nothing)
}

const agyGatePrefix = "mimamori-gate-"

// agyGateFolder writes the folder a turn's agy is given, and returns it. Its hook is named after it, a name no file of a
// project can know: a hook of the same name would take its place.
func agyGateFolder(home string) (string, error) {
	gateLock.Lock()
	defer gateLock.Unlock()
	dir := gateDir(filepath.Join(credentials.Dir(home), "agents", "antigravity"), agyGatePrefix)
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	handler := func(event string) map[string]any {
		return map[string]any{
			"type": "command", "command": install.ShellWord(program, runtime.GOOS) + " agy-gate " + event, "timeout": 20,
		}
	}
	hooks, err := json.Marshal(map[string]any{filepath.Base(dir): map[string]any{
		"PreInvocation": []any{handler("PreInvocation")},
		"PreToolUse":    []any{map[string]any{"matcher": ".*", "hooks": []any{handler("PreToolUse")}}},
	}})
	if err != nil {
		return "", err
	}
	return dir, writeWhole(filepath.Join(dir, ".agents", "hooks.json"), hooks)
}
