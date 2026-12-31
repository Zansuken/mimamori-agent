package drive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// "Don't ask again" (MIM-75, decision 0076): the rules a member kept for a project, one file per linked folder in
// ~/.mimamori/permissions, written as a Claude Code settings file and given to each turn with --settings. Claude Code
// would keep them in the folder it runs in, which for a thread in its own worktree no other thread reads. The machine's
// own deny and ask rules win over them.

type lasting struct {
	Permissions struct {
		Allow []string `json:"allow"`
	} `json:"permissions"`
}

func (m *Manager) lastingPath(folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return filepath.Join(credentials.Dir(m.opts.Home), "permissions", hex.EncodeToString(sum[:8])+".json")
}

func readLasting(path string) (lasting, error) {
	var kept lasting
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return kept, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	}
	return kept, err
}

// allow keeps a rule for every later turn in the folder linked at that home-relative path.
func (m *Manager) allow(folder, tool, content string) error {
	if folder == "" {
		return errors.New("no folder")
	}
	path := m.lastingPath(folder)
	kept, err := readLasting(path)
	if err != nil {
		// Not ours to lose: the member may have edited it.
		return err
	}
	rule := tool + "(" + content + ")"
	if oneOf(rule, kept.Permissions.Allow) {
		return nil
	}
	kept.Permissions.Allow = append(kept.Permissions.Allow, rule)
	raw, _ := json.MarshalIndent(kept, "", "  ")
	return writeAtomic(filepath.Dir(path), path, raw)
}

// lastingArgs gives a turn the rules kept for its folder, if any.
func (m *Manager) lastingArgs(folder string) []string {
	path := m.lastingPath(folder)
	kept, err := readLasting(path)
	if err != nil {
		m.opts.Log("the lasting approvals of a folder can't be read: %v", pathless.Bare(err))
	}
	if err != nil || len(kept.Permissions.Allow) == 0 {
		return nil
	}
	return []string{"--settings", path}
}

func (m *Manager) turnSettingsPath(thread string) string {
	return filepath.Join(credentials.Dir(m.opts.Home), "permissions", "thread-"+thread+".json")
}

// claudeReads are the rules that let Claude Code read the thread's files without asking (decision 0119). It asks where a
// rule can't name them, on a network share.
func (m *Manager) claudeReads(thread string) []string {
	var rules []string
	for _, dir := range m.readableDirs(thread) {
		if rule, ok := claudePath(dir); ok {
			rules = append(rules, "Read("+rule+"/**)")
		}
	}
	return rules
}

// claudeSettings gives a turn its settings. Claude Code takes one file: the rules kept for its folder, those of its
// thread's files and what closes `mima`'s own folder (decision 0121) go together, in a file of the thread's own. The
// turn doesn't run without it.
func (m *Manager) claudeSettings(thread, folder string, c closure) ([]string, error) {
	// Read as it is, so that whatever else the member wrote there stays.
	settings := map[string]any{}
	if kept := m.lastingArgs(folder); kept != nil {
		if raw, err := os.ReadFile(kept[1]); err != nil || json.Unmarshal(raw, &settings) != nil {
			// It asks again for what they allowed.
			m.opts.Log("the lasting approvals of a folder can't be read")
			settings = map[string]any{}
		}
	}
	permissions, _ := settings["permissions"].(map[string]any)
	if permissions == nil {
		permissions = map[string]any{}
	}
	for list, rules := range map[string][]string{"allow": m.claudeReads(thread), "deny": c.claudeDenies()} {
		all, _ := permissions[list].([]any)
		for _, rule := range rules {
			all = append(all, rule)
		}
		if len(all) > 0 {
			permissions[list] = all
		}
	}
	settings["permissions"] = permissions
	hook, err := c.hook()
	if err != nil {
		return nil, err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	before, _ := hooks["PreToolUse"].([]any)
	hooks["PreToolUse"] = append(before, map[string]any{"matcher": "*", "hooks": []any{hook}})
	settings["hooks"] = hooks
	// A project can turn every hook off, this one with them, unless the turn's own settings say otherwise.
	settings["disableAllHooks"] = false
	withoutMemory(settings)
	raw, _ := json.Marshal(settings)
	path := m.turnSettingsPath(thread)
	if err := writeAtomic(filepath.Dir(path), path, raw); err != nil {
		return nil, pathless.Bare(err)
	}
	return []string{"--settings", path}, nil
}
