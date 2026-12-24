package drive

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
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

const (
	agyAsks   = "Mimamori asks before this."
	agyNoRead = "Mimamori couldn't check this call, so it doesn't run."
)

// agyGuarded says whether a call of agy's may write into what decides how an agent runs. A command is not judged here:
// agy asks for it by itself.
func agyGuarded(tool string, args map[string]any, dir string) bool {
	if tool == "read_file" || tool == "run_command" {
		return false
	}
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
	return !named && slices.Contains(agyFileTools, tool)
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
		Call   struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"toolCall"`
	}
	read := json.Unmarshal([]byte(env), &gate) == nil && gate.Dir != "" && gate.Word != "" &&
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
	case "PreToolUse":
		switch {
		case !read || input.Call.Name == "":
			return say(map[string]string{"decision": "deny", "reason": agyNoRead})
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
