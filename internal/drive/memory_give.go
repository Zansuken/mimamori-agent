package drive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// How a turn's agent is given its member's notes (MIM-253, decision 0132). Each has a way of its own for instructions
// that last one run, seen in the trial of 0132, and is given them on every turn: a note changed is read on the next one.
// Where a file is used, the agent's own process reads it, or mima's hook, before any tool runs: decision 0121 opens
// nothing for it. Nothing of them is in what the thread shows.

// notesUnknown is NotesGiven for a conversation that may hold notes, when nobody can say which.
const notesUnknown = "unknown"

// notesGone is NotesGiven for a conversation whose agent was told that no note is left. "" is one never given any.
const notesGone = "gone"

// turnNotes is what the turn being set up gives its agent.
type turnNotes struct {
	// block is what the agent reads, "" for none, and digest what NotesGiven says of it.
	block, digest string
	count         int
	// fresh says the conversation was not given these.
	fresh bool
	// file holds the block for an agent that takes a file, "" for another.
	file string
	// snapshot says this Claude Code can be told to read its instructions again on a resume.
	snapshot bool
}

func (m *Manager) notesDir() string { return filepath.Join(credentials.Dir(m.opts.Home), "notes") }

func notesDigest(block string) string {
	sum := sha256.Sum256([]byte(block))
	return hex.EncodeToString(sum[:])
}

// giveNotes makes the turn's notes ready, for the driver to give, and returns what ends them. command says its owner's
// text is one of the agent's own commands: nothing goes in front of it, and the notes wait for the next message where
// that is the only way.
func (m *Manager) giveNotes(t *thread, msg *message, command bool) (over func()) {
	over = func() {}
	m.mu.Lock()
	list, st, agent := t.memory, t.state, agentOf(t)
	t.giving = nil
	m.mu.Unlock()
	// A server that doesn't know them.
	if list == nil {
		return over
	}
	block := notes.Block(list)
	n := &turnNotes{block: block, digest: notesDigest(block), count: len(list)}
	if block == "" {
		n.digest = notesGone
		// Its agent never had any, or knows already that none is left.
		if st.NotesGiven == "" || st.NotesGiven == notesGone {
			return over
		}
	}
	n.fresh = n.digest != st.NotesGiven
	filed, front := block, false
	switch agent {
	case AgentCodex:
		// On `turn/start`, in the driver.
		filed = ""
	case AgentGrok:
		filed, front = "", n.fresh
	case AgentAntigravity:
		if block == "" {
			// What its hook gave it before stays in its conversation.
			filed = notes.Gone
		}
	case AgentClaude:
		n.snapshot = m.claudeSnapshot(t)
		// This Claude Code may have recorded what its conversation began with.
		front = !n.snapshot && n.fresh && (st.Started || st.Fork != nil || st.Resume != "")
	}
	if filed != "" {
		n.file = filepath.Join(m.notesDir(), random(8)+".md")
		if err := writeAtomic(m.notesDir(), n.file, []byte(filed)); err != nil {
			// An error of the system names paths: none is logged.
			m.opts.Log("thread %s: no notes: the turn's file could not be written", t.id)
			_ = os.Remove(n.file)
			return over
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	msg.notes = n
	if !front || !command {
		t.giving = n
	}
	if front && !command {
		msg.front = orElse(block, notes.Gone)
	}
	return func() {
		if n.file != "" {
			_ = os.Remove(n.file)
		}
	}
}

// noteGiven says the turn's prompt goes to its agent now, with the notes: the room is told how many when they are new to
// the conversation. Called with the lock held.
func (m *Manager) noteGiven(t *thread) {
	n := t.giving
	if n == nil {
		return
	}
	t.giving = nil
	if !n.fresh {
		return
	}
	t.state.NotesGiven = n.digest
	m.save(t)
	if n.count > 0 {
		m.notesRead = append(m.notesRead, NotesRead{Thread: t.id, Entry: t.asked, Count: n.count})
		m.signal()
	}
}

// notesLost says the conversation may not hold the notes it was last given: they are given again.
func (t *thread) notesLost() {
	if t.state.NotesGiven != "" {
		t.state.NotesGiven = notesUnknown
	}
}

// claudeSnapshotFlag tells Claude Code to use the instructions of each run: by default it records those of a
// conversation's first request, and a note changed since would not be read.
const claudeSnapshotFlag = "--system-prompt-snapshot"

// claudeSnapshot says whether the installed Claude Code knows that flag, by its own help, never by a turn that fails:
// asked once for each version of the program, one that can't answer included. Stop ends the question, which then answers
// nothing.
func (m *Manager) claudeSnapshot(t *thread) bool {
	path, err := m.opts.Claude()
	if err != nil {
		return false
	}
	real := resolve(path)
	info, err := os.Stat(real)
	if err != nil {
		return false
	}
	program := claudeProgram{real, info.ModTime(), info.Size()}
	m.mu.Lock()
	known, ok := m.claudeHelp, m.claudeHelpOf == program
	m.mu.Unlock()
	if ok {
		return known
	}
	turn, over := m.bound(t)
	defer over()
	ctx, cancel := context.WithTimeout(turn, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--help")
	cmd.WaitDelay = time.Second
	asAgent(cmd)
	said, err := cmd.Output()
	if turn.Err() != nil {
		return false
	}
	// It ended well, whatever child of it keeps the output open.
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	known = err == nil && bytes.Contains(said, []byte(claudeSnapshotFlag))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claudeHelp, m.claudeHelpOf = known, program
	return known
}

// claudeProgram is a Claude Code as it was found: an update changes it.
type claudeProgram struct {
	path    string
	changed time.Time
	size    int64
}
