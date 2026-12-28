package drive

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/Zansuken/mimamori-agent/internal/cmdline"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// What this machine's owner agreed to run (MIM-166, decision 0123). `mima` keeps it here and asks it before each start,
// whatever the server says: a text that differs by one character, an entry that is missing or a file that can't be read
// runs nothing.

// agreement is one yes: the exact text, and all that decides what running it does.
type agreement struct {
	// Project is its id here, and Folder the home-relative folder it is linked to.
	Project string `json:"project"`
	Folder  string `json:"folder"`
	// Kind is kindSetup or kindNamed, Place placeWorktree or placeFolder.
	Kind   string `json:"kind"`
	Place  string `json:"place"`
	System string `json:"system"`
	Text   string `json:"text"`
}

const (
	kindSetup = "setup"
	kindNamed = "named"

	placeWorktree = "worktree"
	placeFolder   = "folder"
)

// maxAgreed bounds the file: the oldest goes, and is asked again.
const maxAgreed = 500

// commandsDir holds the agreements and the threads' runs. Decision 0121 closes it to agents, as all it does not open.
func (m *Manager) commandsDir() string {
	return filepath.Join(credentials.Dir(m.opts.Home), "commands")
}

func (m *Manager) agreedPath() string { return filepath.Join(m.commandsDir(), "agreed.json") }

func (m *Manager) agreements() ([]agreement, error) {
	raw, err := os.ReadFile(m.agreedPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, pathless.Bare(err)
	}
	var all []agreement
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, errors.New("not a list of agreements")
	}
	return all, nil
}

// agreed says whether the owner said yes to exactly this. It is read from the disk each time.
func (m *Manager) agreed(a agreement) bool {
	if a.Project == "" || a.Folder == "" || !cmdline.Shown(a.Text, cmdline.MaxText) {
		return false
	}
	all, err := m.agreements()
	if err != nil {
		m.opts.Log("the agreements could not be read: %v", pathless.Bare(err))
		return false
	}
	return slices.Contains(all, a)
}

// agree writes a yes down. A file that can't be read is written anew: what it held is asked again.
func (m *Manager) agree(a agreement) error {
	all, err := m.agreements()
	if err != nil {
		m.opts.Log("the agreements could not be read: %v", pathless.Bare(err))
	}
	if slices.Contains(all, a) {
		return nil
	}
	all = append(all, a)
	if extra := len(all) - maxAgreed; extra > 0 {
		all = all[extra:]
	}
	raw, err := json.MarshalIndent(all, "", "\t")
	if err != nil {
		return err
	}
	return pathless.Bare(writeAtomic(m.commandsDir(), m.agreedPath(), raw))
}

// projectOf is the project st's thread was started for, "" when that is not known or its folder is not linked to it any
// more: nothing asked or agreed to for one project runs for another.
func (m *Manager) projectOf(st state) string {
	if st.Project == "" || st.Project != m.opts.Project(st.Path) {
		return ""
	}
	return st.Project
}

// follow takes the room's word on the project of a thread that has none written down, one a mima before this one started.
// It decides nothing by itself: projectOf still asks the link, and the owner is asked about that project's text. Where one
// is written down it stays, and what the room names another for does not run (tryRun, setUp). Called with the lock held.
func (t *thread) follow(project string) {
	if t.state.Project == "" {
		t.state.Project = project
	}
}

// agreementTo is what running that text in the thread needs.
func (m *Manager) agreementTo(st state, key, text string) agreement {
	a := agreement{Project: m.projectOf(st), Folder: st.Path, Kind: kindNamed, Place: placeOf(st), System: runtime.GOOS, Text: text}
	if key == KeySetup {
		a.Kind = kindSetup
	}
	return a
}

func placeOf(st state) string {
	if st.Worktree {
		return placeWorktree
	}
	return placeFolder
}
