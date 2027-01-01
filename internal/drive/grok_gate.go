package drive

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
)

// The hook of a driven Grok Build turn (decision 0108). Grok asks a member only for what its own mode says, and a
// member's Grok may be on Auto or always-approve: its `PreToolUse` hook that answers "ask" holds under both. The hook
// is `mima grok-gate`, which answers from the turn's environment.

// GrokGateEnv holds what one turn's gate answers from. Without it the gate says nothing.
const GrokGateEnv = "MIMA_GROK_GATE"

// grokCheck starts the prompt that only checks the gate runs: the gate stops it before a model is called.
const grokCheck = "mimamori-check "

type grokGate struct {
	Mode string `json:"mode"`
	Word string `json:"word"`
	// Closed is what no mode opens (decision 0121).
	Closed closure `json:"closed"`
}

// grokFree are the tools that only read or list, which Grok's own rules hold: by the names its hooks and its ACP
// updates were seen to give them.
var grokFree = []string{
	"read_file", "list_dir", "grep", "GetDynamicTools", "search_tool", "todo_write",
	"get_command_or_subagent_output", "kill_command_or_subagent",
}

// grokRefused are the tools no mode offers: questions, which `mima` can't relay, and what would change the mode or
// work outside the turn.
var grokRefused = []string{
	"ask_user_question", "AskQuestion", "enter_plan_mode", "exit_plan_mode", "SwitchMode", "CreatePlan", "workflow",
	"scheduler_create", "scheduler_delete", "scheduler_list", "automation_update",
}

const (
	grokNoHere  = "Mimamori doesn't offer this tool in a thread. Go on without it."
	grokNoPlan  = "Mimamori: this thread is in Plan mode. Nothing runs or changes: answer with what you would do."
	grokNoFetch = "Mimamori can't ask the member about a web fetch, so it doesn't run. Search the web instead, or go on without it."
)

// GrokGate answers one hook call of Grok Build. It returns the exit code: 2 blocks the call, for what it can't read.
func GrokGate(env string, in io.Reader, out io.Writer) int {
	if env == "" {
		return 0
	}
	var gate grokGate
	var call struct {
		Event  string `json:"hook_event_name"`
		Prompt string `json:"prompt"`
		Tool   string `json:"toolName"`
		// Input and Dir are what the tool is called with, and from where.
		Input json.RawMessage `json:"toolInput"`
		Dir   string          `json:"cwd"`
	}
	if json.Unmarshal([]byte(env), &gate) != nil || !oneOf(gate.Mode, grokModes) || gate.Closed.Home == "" ||
		json.NewDecoder(io.LimitReader(in, 16<<20)).Decode(&call) != nil {
		return 2
	}
	say := func(v any) int {
		if json.NewEncoder(out).Encode(v) != nil {
			return 2
		}
		return 0
	}
	decide := func(decision, reason string) int {
		return say(map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName": "PreToolUse", "permissionDecision": decision, "permissionDecisionReason": reason,
		}})
	}
	refused := ""
	if call.Event == "PreToolUse" && len(call.Input) > 0 {
		refused = gate.Closed.told(call.Tool, call.Input, call.Dir)
	}
	switch call.Event {
	case "UserPromptSubmit":
		if gate.Word != "" && strings.HasPrefix(call.Prompt, grokCheck+gate.Word) {
			return say(map[string]string{"decision": "block", "reason": "mimamori:" + gate.Word})
		}
		return 0
	case "PreToolUse":
		switch {
		case slices.Contains(grokRefused, call.Tool):
			return decide("deny", grokNoHere)
		case len(call.Input) == 0:
			return decide("deny", closedNoRead)
		case refused != "":
			return decide("deny", refused)
		case slices.Contains(grokFree, call.Tool):
			return 0
		case gate.Mode == "plan":
			return decide("deny", grokNoPlan)
		case call.Tool == "web_fetch":
			if gate.Mode == "accept-all" {
				return 0
			}
			return decide("deny", grokNoFetch)
		}
		return decide("ask", "Mimamori asks before this.")
	}
	return 2
}
