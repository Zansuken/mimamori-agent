package drive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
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
		m.opts.Log("the lasting approvals of a folder can't be read: %v", err)
	}
	if err != nil || len(kept.Permissions.Allow) == 0 {
		return nil
	}
	return []string{"--settings", path}
}

func (m *Manager) turnSettingsPath(thread string) string {
	return filepath.Join(credentials.Dir(m.opts.Home), "permissions", "thread-"+thread+".json")
}

// claudeReads are the rules that let Claude Code read the thread's files without asking (decision 0119). A rule's path
// starts with `//` from the disk's root, a Windows drive as `//c/`.
func (m *Manager) claudeReads(thread string) []string {
	var rules []string
	for _, dir := range m.readableDirs(thread) {
		switch {
		case len(dir) > 1 && dir[1] == ':':
			dir = "/" + strings.ToLower(dir[:1]) + dir[2:]
		case !strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, "//"):
			// Neither: a network share. It asks there.
			continue
		}
		rules = append(rules, "Read(/"+dir+"/**)")
	}
	return rules
}

// claudeSettings gives a turn its settings. Claude Code takes one file: the rules kept for its folder and those of its
// thread's files go together, in a file of the thread's own.
func (m *Manager) claudeSettings(thread, folder string) []string {
	kept := m.lastingArgs(folder)
	reads := m.claudeReads(thread)
	if len(reads) == 0 {
		return kept
	}
	// Read as it is, so that whatever else the member wrote there stays.
	settings := map[string]any{}
	if kept != nil {
		if raw, err := os.ReadFile(kept[1]); err != nil || json.Unmarshal(raw, &settings) != nil {
			return kept
		}
	}
	permissions, _ := settings["permissions"].(map[string]any)
	if permissions == nil {
		permissions = map[string]any{}
	}
	allow, _ := permissions["allow"].([]any)
	for _, rule := range reads {
		allow = append(allow, rule)
	}
	permissions["allow"] = allow
	settings["permissions"] = permissions
	raw, _ := json.Marshal(settings)
	path := m.turnSettingsPath(thread)
	if err := writeAtomic(filepath.Dir(path), path, raw); err != nil {
		// It asks for the files then.
		m.opts.Log("thread %s: its settings were not written: %v", thread, bare(err))
		return kept
	}
	return []string{"--settings", path}
}
