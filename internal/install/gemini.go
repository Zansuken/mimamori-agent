package install

import "path/filepath"

// Gemini is Google's Gemini CLI (MIM-65), as Check and mima status name it.
const Gemini = "Gemini CLI"

// geminiVia ends the command of every hook Mimamori adds to Gemini CLI.
const geminiVia = "hook --via gemini"

// geminiHooks are the events `mima install` adds to Gemini CLI's user settings.json (geminicli.com/docs/hooks), in this
// order. No matcher: every tool. Hooks in the user's own settings run without a trust step; only a project's are
// fingerprinted. The default timeout (60 s) stands: the hook takes milliseconds. AfterModel, which runs on every streamed
// chunk, is left out (decision 0061): usage comes from the session's file.
var geminiHooks = []fileHook{
	{event: "SessionStart"},
	{event: "BeforeAgent"},
	{event: "BeforeTool"},
	{event: "AfterTool"},
	{event: "Notification"},
	{event: "AfterAgent"},
	{event: "PreCompress"},
	{event: "SessionEnd"},
}

// geminiDir is Gemini CLI's own folder: `.gemini` in $GEMINI_CLI_HOME, else in the home folder.
func geminiDir(opts Options) string {
	home := opts.Home
	if dir := opts.Getenv("GEMINI_CLI_HOME"); dir != "" {
		home = dir
	}
	return filepath.Join(home, ".gemini")
}

// geminiFound: the gemini command, Gemini CLI's settings or its sessions' folder. Not ~/.gemini alone: Antigravity
// keeps its own data there too (MIM-67).
func geminiFound(opts Options) bool {
	if _, err := opts.LookPath("gemini"); err == nil {
		return true
	}
	return exists(filepath.Join(geminiDir(opts), "settings.json")) || isDir(filepath.Join(geminiDir(opts), "tmp"))
}

// geminiFile is Gemini CLI's user settings, as hookFile edits it. Its handlers are named, for Gemini's /hooks panel.
func (m machine) geminiFile() hookFile {
	return hookFile{path: filepath.Join(geminiDir(m.opts), "settings.json"), via: geminiVia, hooks: geminiHooks,
		command: shellWord(BinPath(m.opts.Home, m.opts.GOOS), m.opts.GOOS) + " " + geminiVia, name: "mimamori"}
}

func (m machine) geminiState() (State, *settings, error) { return m.geminiFile().state() }

func (m machine) installGemini() ([]step, error) { return m.installHookFile(m.geminiFile()) }

func (m machine) uninstallGemini() ([]step, error) { return m.uninstallHookFile(m.geminiFile()) }
