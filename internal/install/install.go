// Package install is `mima install` and `mima uninstall`: it writes Mimamori's plugins for the coding tools found on
// the machine, and removes them (decisions 0015 and 0017).
//
// Claude Code gets a local marketplace in ~/.mimamori/plugin, registered with the claude command, or with the two
// settings entries when the command is missing. Cursor gets its plugin in ~/.cursor/plugins/local/mimamori. Codex gets
// its hooks in $CODEX_HOME/hooks.json, beside the person's own (MIM-32), and Gemini CLI in ~/.gemini/settings.json
// (MIM-65), and Antigravity in ~/.gemini/config/hooks.json (MIM-67). OpenCode gets one plugin file in its global
// plugins folder (MIM-114). Every hook
// runs ~/.mimamori/bin/mima by its absolute path; mima copies itself there when it runs from elsewhere. Nothing is
// written before the person says yes, and nothing outside Mimamori's own entries and folders is touched.
package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/plugin"
)

const (
	// MarketplaceName is the local Claude Code marketplace in ~/.mimamori/plugin.
	MarketplaceName = "mimamori"
	// PluginID is Mimamori's Claude Code plugin within it.
	PluginID = "mimamori@mimamori"
)

// State is what Check finds for a tool (a code, decision 0018).
type State string

const (
	NotFound  State = "not-found"   // the tool is not on this machine
	Missing   State = "missing"     // the tool is here, Mimamori's plugin is not
	Installed State = "installed"   // the plugin is there and matches this mima
	OutOfDate State = "out-of-date" // the plugin or the installed binary differs from this mima: run mima install
	NotShown  State = "not-shown"   // the tool is here in a version Mimamori has no plugin for (OpenCode 2)
)

// The tools' names, as Check and mima status give them.
const (
	ClaudeCode      = "Claude Code"
	Cursor          = "Cursor"
	EditorExtension = "Editor extension"
)

// Tool is one coding tool and its plugin's state.
type Tool struct {
	Name  string
	State State
}

// Options are what install, uninstall and status run with. Tests replace the machine and the person.
type Options struct {
	Home     string
	Exe      string // the running mima (os.Executable)
	GOOS     string
	Getenv   func(string) string
	LookPath func(string) (string, error)
	// Run runs a command in dir and returns its combined output.
	Run     func(ctx context.Context, dir, name string, args ...string) ([]byte, error)
	Out     io.Writer
	Confirm func(question string) bool
	Yes     bool // --yes: no question
	Now     func() time.Time
	// EditorApps are where the editor's command may be when it is not on the PATH (see EditorApps).
	EditorApps []string
}

// BinPath is where the hooks find mima.
func BinPath(home, goos string) string {
	name := "mima"
	if goos == "windows" {
		name += ".exe"
	}
	return filepath.Join(home, ".mimamori", "bin", name)
}

// machine is what Mimamori finds on this computer.
type machine struct {
	opts        Options
	bin         string
	claudeCLI   string
	claudeDir   string
	claudeFound bool
	cursorFound bool
	codexFound  bool
	geminiFound bool
	agyFound    bool
	ocFound     bool
	marketplace string
	cursorDir   string
	editorCLI   string // the Grok Build editor's command, or ""
}

func look(opts Options) machine {
	m := machine{
		opts:        opts,
		bin:         BinPath(opts.Home, opts.GOOS),
		claudeDir:   filepath.Join(opts.Home, ".claude"),
		marketplace: filepath.Join(opts.Home, ".mimamori", "plugin"),
		cursorDir:   filepath.Join(opts.Home, ".cursor", "plugins", "local", "mimamori"),
	}
	if dir := opts.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		m.claudeDir = dir
	}
	if path, err := opts.LookPath("claude"); err == nil {
		m.claudeCLI = path
	}
	m.claudeFound = m.claudeCLI != "" || isDir(m.claudeDir)
	m.cursorFound = isDir(filepath.Join(opts.Home, ".cursor"))
	m.codexFound = codexFound(opts)
	m.geminiFound = geminiFound(opts)
	m.agyFound = antigravityFound(opts)
	m.ocFound = openCodeFound(opts)
	if m.cursorFound {
		m.editorCLI = editorCLI(opts)
	}
	return m
}

func (m machine) settingsPath() string { return filepath.Join(m.claudeDir, "settings.json") }

// step is one change, listed to the person before anything is written.
type step struct {
	say   string
	apply func(ctx context.Context) error
}

// Install lists what it would add, asks, then adds it. Run again with nothing to change, it says so and adds nothing.
func Install(ctx context.Context, opts Options) error {
	m := look(opts)
	if !m.claudeFound {
		say(opts.Out, "Claude Code: not found on this machine.\n")
	}
	if !m.cursorFound {
		say(opts.Out, "Cursor: not found on this machine.\n")
	}
	if !m.codexFound {
		say(opts.Out, "Codex: not found on this machine.\n")
	}
	if !m.geminiFound {
		say(opts.Out, "Gemini CLI: not found on this machine.\n")
	}
	if !m.agyFound {
		say(opts.Out, "Antigravity: not found on this machine.\n")
	}
	if !m.ocFound {
		say(opts.Out, "OpenCode: not found on this machine.\n")
	}
	if !m.claudeFound && !m.cursorFound && !m.codexFound && !m.geminiFound && !m.agyFound && !m.ocFound {
		say(opts.Out, "Nothing to install: mima works with Claude Code, Cursor, Codex, Gemini CLI, Antigravity and OpenCode.\n")
		return nil
	}
	var steps []step
	if m.binaryDiffers() {
		verb := "Copy this mima to"
		if exists(m.bin) {
			verb = "Replace"
		}
		steps = append(steps, step{fmt.Sprintf("%s %s", verb, m.tilde(m.bin)), func(context.Context) error {
			return copyBinary(m.opts.Exe, m.bin, m.opts.GOOS)
		}})
	}
	if m.claudeFound {
		claudeSteps, err := m.installClaude()
		if err != nil {
			return err
		}
		steps = append(steps, claudeSteps...)
	}
	if m.cursorFound {
		files := renderCursor(opts.Home, opts.GOOS)
		if !treeMatches(m.cursorDir, files) {
			verb := "Write"
			if exists(m.cursorDir) {
				verb = "Update"
			}
			steps = append(steps, step{fmt.Sprintf("%s the Cursor plugin in %s", verb, m.tilde(m.cursorDir)), func(context.Context) error {
				return writeTree(m.cursorDir, files)
			}})
		}
		steps = append(steps, m.installEditor()...)
	}
	var codexAdded bool
	if m.codexFound {
		codexSteps, err := m.installCodex()
		if err != nil {
			return err
		}
		codexAdded = len(codexSteps) > 0
		steps = append(steps, codexSteps...)
	}
	var geminiAdded bool
	if m.geminiFound {
		geminiSteps, err := m.installGemini()
		if err != nil {
			return err
		}
		geminiAdded = len(geminiSteps) > 0
		steps = append(steps, geminiSteps...)
	}
	var agyAdded bool
	if m.agyFound {
		agySteps, err := m.installAntigravity()
		if err != nil {
			return err
		}
		agyAdded = len(agySteps) > 0
		steps = append(steps, agySteps...)
	}
	var openCodeAdded bool
	if m.ocFound {
		openCodeSteps, err := m.installOpenCode(ctx)
		if err != nil {
			return err
		}
		openCodeAdded = len(openCodeSteps) > 0
		steps = append(steps, openCodeSteps...)
	}
	if len(steps) == 0 {
		say(opts.Out, "Nothing to add: mima and its plugins are up to date.\n")
		return nil
	}
	if !m.agree("mima install will:", steps) {
		return nil
	}
	if err := apply(ctx, steps); err != nil {
		return err
	}
	say(opts.Out, "Done.\n")
	if m.claudeFound {
		say(opts.Out, "Claude Code: start a new session, or run /reload-plugins, to load the plugin.\n")
	}
	if m.cursorFound {
		say(opts.Out, "Cursor: reload the window (Developer: Reload Window) to load the plugin.\n")
		if m.editorCLI != "" {
			say(opts.Out, "Editor: open the Mimamori view in the side bar and sign in to see your team.\n")
		}
	}
	if codexAdded {
		// Codex runs a hook only once the person has trusted it, and asks again whenever it changes.
		say(opts.Out, "Codex: run /hooks in Codex once and trust Mimamori's hooks, then start a new session.\n")
	}
	if geminiAdded {
		say(opts.Out, "Gemini CLI: start a new session to load the hooks.\n")
	}
	if agyAdded {
		say(opts.Out, "Antigravity: start a new conversation to load the hook.\n")
	}
	if openCodeAdded {
		say(opts.Out, "OpenCode: restart it to load the plugin.\n")
	}
	if _, err := credentials.Load(opts.Home); err != nil {
		say(opts.Out, "This machine is not linked yet: run mima login.\n")
	}
	return nil
}

func (m machine) installClaude() ([]step, error) {
	var steps []step
	s, err := readSettings(m.settingsPath())
	if err != nil {
		return nil, err
	}
	files := renderClaude(m.opts.Home, m.opts.GOOS)
	filesMatch := treeMatches(m.marketplace, files)
	if !filesMatch {
		verb := "Write"
		if exists(m.marketplace) {
			verb = "Update"
		}
		steps = append(steps, step{fmt.Sprintf("%s the Claude Code plugin in %s", verb, m.tilde(m.marketplace)), func(context.Context) error {
			return writeTree(m.marketplace, files)
		}})
	}
	path, listed := s.marketplacePath()
	marketplaceOK := path == m.marketplace
	enabled, _ := s.pluginEnabled()
	if m.claudeCLI == "" {
		// Only the settings entries count here: they are all mima can write without the command.
		if !marketplaceOK || !enabled {
			what := fmt.Sprintf("Add the plugin to %s (extraKnownMarketplaces and enabledPlugins), after a backup next to it", m.tilde(s.path))
			steps = append(steps, step{what, func(context.Context) error {
				fresh, err := readSettings(s.path)
				if err != nil {
					return err
				}
				fresh.addPlugin(m.marketplace)
				return fresh.save(m.opts.Now())
			}})
		}
		return steps, nil
	}
	if known, knownListed := knownMarketplace(m.claudeDir); !marketplaceOK && knownListed {
		marketplaceOK, listed = known == m.marketplace, true
	}
	if !marketplaceOK {
		if listed {
			steps = append(steps, m.claude("plugin", "marketplace", "remove", MarketplaceName))
		}
		steps = append(steps, m.claude("plugin", "marketplace", "add", m.marketplace, "--scope", "user"))
	}
	switch {
	case !enabled:
		steps = append(steps, m.claude("plugin", "install", PluginID, "--scope", "user"))
	case !filesMatch:
		steps = append(steps, m.claude("plugin", "update", PluginID, "--scope", "user"))
	}
	return steps, nil
}

// Uninstall lists Mimamori's plugin entries and folders, asks, then removes them. The machine stays linked.
func Uninstall(ctx context.Context, opts Options) error {
	m := look(opts)
	var steps []step
	if m.claudeFound {
		s, err := readSettings(m.settingsPath())
		if err != nil {
			return err
		}
		_, pluginListed := s.pluginEnabled()
		pluginListed = pluginListed || installedPlugin(m.claudeDir)
		_, marketplaceListed := s.marketplacePath()
		switch {
		case m.claudeCLI != "":
			_, known := knownMarketplace(m.claudeDir)
			marketplaceListed = marketplaceListed || known
			if pluginListed {
				steps = append(steps, m.claude("plugin", "uninstall", PluginID, "--scope", "user"))
			}
			if marketplaceListed {
				steps = append(steps, m.claude("plugin", "marketplace", "remove", MarketplaceName))
			}
		case pluginListed || marketplaceListed:
			what := fmt.Sprintf("Remove the plugin from %s (extraKnownMarketplaces and enabledPlugins), after a backup next to it", m.tilde(s.path))
			steps = append(steps, step{what, func(context.Context) error {
				fresh, err := readSettings(s.path)
				if err != nil {
					return err
				}
				fresh.removePlugin()
				return fresh.save(m.opts.Now())
			}})
		}
	}
	steps = append(steps, m.uninstallEditor()...)
	codexSteps, err := m.uninstallCodex()
	if err != nil {
		return err
	}
	steps = append(steps, codexSteps...)
	geminiSteps, err := m.uninstallGemini()
	if err != nil {
		return err
	}
	steps = append(steps, geminiSteps...)
	agySteps, err := m.uninstallAntigravity()
	if err != nil {
		return err
	}
	steps = append(steps, agySteps...)
	openCodeSteps, err := m.uninstallOpenCode()
	if err != nil {
		return err
	}
	steps = append(steps, openCodeSteps...)
	for _, dir := range []string{m.marketplace, m.cursorDir} {
		if exists(dir) {
			steps = append(steps, step{"Remove " + m.tilde(dir), func(context.Context) error { return os.RemoveAll(dir) }})
		}
	}
	if len(steps) == 0 {
		say(opts.Out, "Nothing to remove: no Mimamori plugin is installed.\n")
		return nil
	}
	if !m.agree("mima uninstall will:", steps) {
		return nil
	}
	if err := apply(ctx, steps); err != nil {
		return err
	}
	say(opts.Out, "Done. This machine stays linked: revoke it on the Machines page to unlink it.\n")
	return nil
}

// Refresh brings the plugins already installed up to date with this mima, without asking (MIM-52): each tool whose
// plugin Check finds out of date gets the steps `mima install` would run for it. A tool where the plugin is missing gets
// nothing: only `mima install` adds one. The binary the hooks run is replaced when it exists and differs. It returns the
// tools it refreshed.
func Refresh(ctx context.Context, opts Options) ([]string, error) {
	m := look(opts)
	var steps []step
	if exists(m.bin) && m.binaryDiffers() {
		steps = append(steps, step{"Replace " + m.tilde(m.bin), func(context.Context) error {
			return copyBinary(m.opts.Exe, m.bin, m.opts.GOOS)
		}})
	}
	var refreshed []string
	for _, tool := range Check(opts) {
		if tool.State != OutOfDate {
			continue
		}
		var toolSteps []step
		switch tool.Name {
		case ClaudeCode:
			claudeSteps, err := m.installClaude()
			if err != nil {
				return nil, err
			}
			toolSteps = claudeSteps
		case Cursor:
			files := renderCursor(opts.Home, opts.GOOS)
			if !treeMatches(m.cursorDir, files) {
				toolSteps = []step{{"Update the Cursor plugin", func(context.Context) error { return writeTree(m.cursorDir, files) }}}
			}
		case EditorExtension:
			toolSteps = m.installEditor()
		case Codex:
			codexSteps, err := m.installCodex()
			if err != nil {
				return nil, err
			}
			toolSteps = codexSteps
		case Gemini:
			geminiSteps, err := m.installGemini()
			if err != nil {
				return nil, err
			}
			toolSteps = geminiSteps
		case Antigravity:
			agySteps, err := m.installAntigravity()
			if err != nil {
				return nil, err
			}
			toolSteps = agySteps
		case OpenCode:
			openCodeSteps, err := m.installOpenCode(ctx)
			if err != nil {
				return nil, err
			}
			toolSteps = openCodeSteps
		}
		if len(toolSteps) > 0 {
			steps = append(steps, toolSteps...)
			refreshed = append(refreshed, tool.Name)
		}
	}
	if err := apply(ctx, steps); err != nil {
		return refreshed, err
	}
	return refreshed, nil
}

// Check reads each tool's plugin, for mima status. It writes nothing.
func Check(opts Options) []Tool {
	m := look(opts)
	binaryOK := !m.binaryDiffers()
	claude := Tool{Name: ClaudeCode, State: NotFound}
	if m.claudeFound {
		claude.State = Missing
		if s, err := readSettings(m.settingsPath()); err == nil {
			path, _ := s.marketplacePath()
			if known, _ := knownMarketplace(m.claudeDir); path != m.marketplace {
				path = known
			}
			if enabled, _ := s.pluginEnabled(); enabled && path == m.marketplace {
				claude.State = OutOfDate
				if binaryOK && treeMatches(m.marketplace, renderClaude(opts.Home, opts.GOOS)) {
					claude.State = Installed
				}
			}
		}
	}
	cursor := Tool{Name: Cursor, State: NotFound}
	if m.cursorFound {
		cursor.State = Missing
		if exists(m.cursorDir) {
			cursor.State = OutOfDate
			if binaryOK && treeMatches(m.cursorDir, renderCursor(opts.Home, opts.GOOS)) {
				cursor.State = Installed
			}
		}
	}
	tools := []Tool{claude, cursor}
	if m.cursorFound {
		tools = append(tools, m.checkEditor())
	}
	codex := Tool{Name: Codex, State: NotFound}
	if m.codexFound {
		codex.State = Missing
		if state, _, err := m.codexState(); err == nil {
			codex.State = state
			// The hooks call ~/.mimamori/bin/mima: a different binary there is out of date too.
			if state == Installed && !binaryOK {
				codex.State = OutOfDate
			}
		}
	}
	gemini := Tool{Name: Gemini, State: NotFound}
	if m.geminiFound {
		gemini.State = Missing
		if state, _, err := m.geminiState(); err == nil {
			gemini.State = state
			if state == Installed && !binaryOK {
				gemini.State = OutOfDate
			}
		}
	}
	agy := Tool{Name: Antigravity, State: NotFound}
	if m.agyFound {
		agy.State = Missing
		if state, _, err := m.antigravityState(); err == nil {
			agy.State = state
			if state == Installed && !binaryOK {
				agy.State = OutOfDate
			}
		}
	}
	openCode := Tool{Name: OpenCode, State: NotFound}
	if m.ocFound {
		openCode.State = Missing
		if m.openCodeUnshown(context.Background()) {
			openCode.State = NotShown
		} else if state, _, err := m.openCodeState(); err == nil {
			openCode.State = state
			if state == Installed && !binaryOK {
				openCode.State = OutOfDate
			}
		}
	}
	return append(tools, codex, gemini, agy, openCode)
}

func (m machine) claude(args ...string) step {
	shown := make([]string, len(args))
	for i, arg := range args {
		shown[i] = m.tilde(arg)
	}
	return step{"Run: claude " + strings.Join(shown, " "), func(ctx context.Context) error {
		out, err := m.opts.Run(ctx, m.opts.Home, m.claudeCLI, args...)
		if err != nil {
			return fmt.Errorf("claude %s failed: %v\n%s", strings.Join(args, " "), err, bytes.TrimSpace(out))
		}
		return nil
	}}
}

func (m machine) agree(intro string, steps []step) bool {
	say(m.opts.Out, "%s\n", intro)
	for _, s := range steps {
		say(m.opts.Out, "  - %s\n", s.say)
	}
	if m.opts.Yes || m.opts.Confirm("Proceed?") {
		return true
	}
	say(m.opts.Out, "Nothing changed.\n")
	return false
}

func apply(ctx context.Context, steps []step) error {
	for _, s := range steps {
		if err := s.apply(ctx); err != nil {
			return err
		}
	}
	return nil
}

// binaryDiffers is true when the hooks' binary is missing or is not the mima running now.
func (m machine) binaryDiffers() bool {
	installed, err := os.Stat(m.bin)
	if err != nil {
		return true
	}
	if running, err := os.Stat(m.opts.Exe); err == nil && os.SameFile(running, installed) {
		return false
	}
	a, errA := os.ReadFile(m.opts.Exe)
	b, errB := os.ReadFile(m.bin)
	return errA != nil || errB != nil || !bytes.Equal(a, b)
}

func (m machine) tilde(path string) string {
	if rest, ok := strings.CutPrefix(path, m.opts.Home); ok && (rest == "" || rest[0] == filepath.Separator) {
		return "~" + filepath.ToSlash(rest)
	}
	return path
}

// renderClaude is the Claude Code marketplace, by path relative to ~/.mimamori/plugin.
func renderClaude(home, goos string) map[string][]byte { return render("claude", home, goos) }

// renderCursor is the Cursor plugin, by path relative to ~/.cursor/plugins/local/mimamori.
func renderCursor(home, goos string) map[string][]byte { return render("cursor", home, goos) }

// render fills in the binary's path, then stamps a version that changes whenever the hooks do, so Claude Code sees an
// update to apply.
func render(root, home, goos string) map[string][]byte {
	command, _ := json.Marshal(shellWord(BinPath(home, goos), goos))
	command = command[1 : len(command)-1]
	files := map[string][]byte{}
	_ = fs.WalkDir(plugin.Files, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := plugin.Files.ReadFile(path)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(path, root+"/")] = bytes.ReplaceAll(raw, []byte("__MIMA__"), command)
		return nil
	})
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	hash := sha256.New()
	for _, path := range paths {
		if !bytes.Contains(files[path], []byte("__VERSION__")) {
			_, _ = fmt.Fprintf(hash, "%s\n%s\n", path, files[path])
		}
	}
	version := []byte("1.0.0-" + hex.EncodeToString(hash.Sum(nil))[:10])
	for path, raw := range files {
		files[path] = bytes.ReplaceAll(raw, []byte("__VERSION__"), version)
	}
	return files
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellWord writes the binary's path for the hook's command line: as is when it needs no quoting, otherwise in double
// quotes. On Windows, with forward slashes, which both Git Bash and cmd read.
func shellWord(path, goos string) string {
	if goos == "windows" {
		path = strings.ReplaceAll(path, `\`, "/")
	}
	if plainWord.MatchString(path) {
		return path
	}
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(path)
	return `"` + escaped + `"`
}

// ShellWord is shellWord for a hook another package writes (decision 0078, MIM-189).
func ShellWord(path, goos string) string { return shellWord(path, goos) }

func treeMatches(dir string, files map[string][]byte) bool {
	for path, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

// writeTree replaces dir with files: written beside it first, then swapped in.
func writeTree(dir string, files map[string][]byte) error {
	next, old := dir+".new", dir+".old"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	for path, raw := range files {
		target := filepath.Join(next, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if exists(dir) {
		if err := os.Rename(dir, old); err != nil {
			return err
		}
	}
	if err := os.Rename(next, dir); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

// copyBinary puts the running mima where the hooks call it. A running copy is never overwritten in place: the new one
// is written beside it and renamed over it (on Windows, the old one is moved aside first).
func copyBinary(src, dst, goos string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, raw, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	err = os.Rename(tmp, dst)
	if err != nil && goos == "windows" {
		aside := dst + ".old"
		_ = os.Remove(aside)
		if os.Rename(dst, aside) == nil {
			err = os.Rename(tmp, dst)
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func writeAtomic(path string, raw []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func say(out io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(out, format, args...) }
