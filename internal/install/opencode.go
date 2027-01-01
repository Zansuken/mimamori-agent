package install

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/Zansuken/mimamori-agent/plugin"
)

// OpenCode is OpenCode (MIM-114, decision 0106), as Check and mima status name it. It has no command hooks: Mimamori
// gives it one plugin file, which runs `mima hook`.
const OpenCode = "OpenCode"

// openCodeMarker starts the plugin mima writes: a file of the same name without it is the member's, left alone.
const openCodeMarker = "// mimamori-plugin:"

// openCodeDir is OpenCode's global config folder: `opencode` in $XDG_CONFIG_HOME, else in ~/.config, on every system.
// OPENCODE_CONFIG_DIR adds a folder to it and does not replace it.
func openCodeDir(opts Options) string {
	if dir := opts.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "opencode")
	}
	return filepath.Join(opts.Home, ".config", "opencode")
}

func openCodeFound(opts Options) bool {
	if _, err := opts.LookPath("opencode"); err == nil {
		return true
	}
	return isDir(openCodeDir(opts))
}

// openCodeFirstOther is the first major version the plugin is not made for (decision 0106 as amended): a session's end
// isn't told there, and its terminal was not tried.
const openCodeFirstOther = 2

// openCodeSaid is a version as 1.x writes it, "1.19.6", and as 2.x does, "opencode v2.7.0".
var openCodeSaid = regexp.MustCompile(`(?m)^(?:opencode v)?([0-9]+)\.[0-9]+\.\S+\s*$`)

// openCodeUnshown asks the `opencode` of this machine its version, and says whether the live view doesn't show it. When
// it doesn't answer, nobody knows, and it is taken as version 1.
func (m machine) openCodeUnshown(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, name := range []string{
		"opencode", filepath.Join(m.opts.Home, ".opencode", "bin", "opencode"), filepath.Join(m.opts.Home, "AppData", "Roaming", "npm", "opencode"),
	} {
		path, err := m.opts.LookPath(name)
		if err != nil {
			continue
		}
		out, err := m.opts.Run(ctx, m.opts.Home, path, "--version")
		if said := openCodeSaid.FindSubmatch(out); err == nil && said != nil {
			major, err := strconv.Atoi(string(said[1]))
			return err == nil && major >= openCodeFirstOther
		}
		return false
	}
	return false
}

func (m machine) openCodePath() string {
	return filepath.Join(openCodeDir(m.opts), "plugins", "mimamori.js")
}

// renderOpenCode is the plugin, with the installed mima's path written as a JavaScript string.
func renderOpenCode(home, goos string) []byte {
	raw, _ := plugin.Files.ReadFile("opencode/mimamori.js")
	bin, _ := json.Marshal(BinPath(home, goos))
	return bytes.Replace(raw, []byte("__MIMA__"), bin, 1)
}

// openCodeState reads the plugin file. foreign: a file is there that mima did not write (state is then Missing).
func (m machine) openCodeState() (state State, foreign bool, err error) {
	raw, err := os.ReadFile(m.openCodePath())
	switch {
	case os.IsNotExist(err):
		return Missing, false, nil
	case err != nil:
		return Missing, false, err
	case !bytes.HasPrefix(raw, []byte(openCodeMarker)):
		return Missing, true, nil
	case bytes.Equal(raw, renderOpenCode(m.opts.Home, m.opts.GOOS)):
		return Installed, false, nil
	}
	return OutOfDate, false, nil
}

func (m machine) installOpenCode(ctx context.Context) ([]step, error) {
	if m.openCodeUnshown(ctx) {
		say(m.opts.Out, "OpenCode: the live view doesn't show OpenCode 2 yet, so Mimamori's plugin is not added.\n")
		return nil, nil
	}
	state, foreign, err := m.openCodeState()
	if err != nil {
		return nil, err
	}
	path := m.openCodePath()
	if foreign {
		say(m.opts.Out, "OpenCode: %s is not Mimamori's: left as it is.\n", m.tilde(path))
		return nil, nil
	}
	if state == Installed {
		return nil, nil
	}
	verb := "Write"
	if state == OutOfDate {
		verb = "Update"
	}
	return []step{{fmt.Sprintf("%s the OpenCode plugin %s", verb, m.tilde(path)), func(context.Context) error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return writeAtomic(path, renderOpenCode(m.opts.Home, m.opts.GOOS), 0o644)
	}}}, nil
}

func (m machine) uninstallOpenCode() ([]step, error) {
	state, _, err := m.openCodeState()
	// A file mima cannot read, or did not write, is not its to remove.
	if err != nil || state == Missing {
		return nil, nil
	}
	path := m.openCodePath()
	return []step{{"Remove the OpenCode plugin " + m.tilde(path), func(context.Context) error { return os.Remove(path) }}}, nil
}
