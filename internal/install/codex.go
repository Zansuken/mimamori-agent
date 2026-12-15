package install

import "path/filepath"

// Codex is the OpenAI Codex CLI (MIM-32), as Check and mima status name it.
const Codex = "Codex"

// codexVia ends the command of every hook Mimamori adds to Codex: how mima tells its own handlers from the person's.
const codexVia = "hook --via codex"

// codexHook is one event Mimamori follows in Codex (https://learn.chatgpt.com/docs/hooks). Matchers only apply to the
// tool events; SessionEnd and Interrupt may run 3 seconds at most (1 by default), and the hook takes milliseconds.
type codexHook = fileHook

// codexHooks are the events `mima install` adds to $CODEX_HOME/hooks.json, in this order. PostModelRequest carries a
// request's model and token counts, kept only while the team's Usage is on (decision 0042).
var codexHooks = []codexHook{
	{event: "SessionStart"},
	{event: "UserPromptSubmit"},
	{event: "PreToolUse", matcher: "*"},
	{event: "PermissionRequest", matcher: "*"},
	{event: "PostToolUse", matcher: "*"},
	{event: "PostModelRequest"},
	{event: "PreCompact"},
	{event: "SubagentStart"},
	{event: "SubagentStop"},
	{event: "Stop"},
	{event: "Interrupt", timeout: 3},
	{event: "SessionEnd", timeout: 3},
}

// codexHome is Codex's own folder: $CODEX_HOME, else ~/.codex.
func codexHome(opts Options) string {
	if dir := opts.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(opts.Home, ".codex")
}

func codexFound(opts Options) bool {
	if _, err := opts.LookPath("codex"); err == nil {
		return true
	}
	return isDir(codexHome(opts))
}

func (m machine) codexHooksPath() string { return filepath.Join(codexHome(m.opts), "hooks.json") }

// codexCommand is the command line each hook runs: the installed mima, by its absolute path.
func codexCommand(home, goos string) string {
	return shellWord(BinPath(home, goos), goos) + " " + codexVia
}

// codexFile is Codex's hooks file, as hookFile edits it.
func (m machine) codexFile() hookFile {
	return hookFile{path: m.codexHooksPath(), via: codexVia, hooks: codexHooks,
		command: codexCommand(m.opts.Home, m.opts.GOOS)}
}

func (m machine) codexState() (State, *settings, error) { return m.codexFile().state() }

func (m machine) installCodex() ([]step, error) { return m.installHookFile(m.codexFile()) }

func (m machine) uninstallCodex() ([]step, error) { return m.uninstallHookFile(m.codexFile()) }
