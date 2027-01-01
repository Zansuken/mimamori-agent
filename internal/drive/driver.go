package drive

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/cmdline"
)

// The agents a thread may drive (packages/protocol ThreadAgent).
const (
	AgentClaude      = "claude-code"
	AgentAntigravity = "antigravity"
	AgentPi          = "pi"
	AgentCodex       = "codex"
	AgentOpenCode    = "opencode"
	AgentGrok        = "grok"
)

// Agents are those this mima drives.
var Agents = []string{AgentClaude, AgentAntigravity, AgentPi, AgentCodex, AgentOpenCode, AgentGrok}

// ValidAgent checks a thread's agent.
func ValidAgent(agent string) bool { return oneOf(agent, Agents) }

// driver is how one agent's turn runs (decision 0078). The manager keeps what does not depend on the agent: the thread,
// its journal, its queue and the requests that wait for the member.
type driver interface {
	// turn plays one turn in dir, and says how it ended, and why if it failed.
	turn(t *thread, msg message, dir string) (status, failure string)

	// The rest is called with the manager's lock held, while a turn runs, and returns at once.

	// answer sends the member's answer to an approval, and returns what became of it.
	answer(t *thread, a ask, approve, always bool) string
	// reply sends the member's answers to questions: replies as they picked them, answers as text. False: it could not.
	reply(t *thread, a ask, replies []Reply, answers []string) bool
	// mode takes a change of permission mode.
	mode(t *thread, mode string)
	// interrupt ends the running process.
	interrupt(t *thread)
	// noResult is what a turn that failed without a word says.
	noResult() string
}

func (m *Manager) driver(t *thread) driver {
	switch t.state.Agent {
	case AgentAntigravity:
		return antigravity{m}
	case AgentPi:
		return pi{m}
	case AgentCodex:
		return codex{m}
	case AgentOpenCode:
		return openCode{m}
	case AgentGrok:
		return grok{m}
	}
	return claude{m}
}

// asAgent makes ready a process that is an agent, whatever it is started for: without a window, and with programs looked
// for in the PATH alone (cmdline.PathOnly). To be called once cmd has its folder and its environment.
func asAgent(cmd *exec.Cmd) {
	detach(cmd)
	cmdline.PathOnly(cmd)
}

// launch starts a turn's process, unless the turn was stopped meanwhile, or the team's rules no longer allow the mode
// it was made ready in. ready runs with the lock held, as soon as the
// process can be written to. The output ends once the process has, and exited then says how.
func (m *Manager) launch(t *thread, mode string, cmd *exec.Cmd, name string, ready func()) (out *bufio.Reader, exited <-chan error, status, failure string) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, StatusFailed, "could not start " + name + ": " + err.Error()
	}
	reader, writer := io.Pipe()
	cmd.Stdout = writer
	cmd.WaitDelay = 5 * time.Second
	asAgent(cmd)

	m.mu.Lock()
	defer m.mu.Unlock()
	if t.stopping || m.closing {
		_ = stdin.Close()
		return nil, nil, StatusStopped, ""
	}
	if t.outruled(mode) {
		_ = stdin.Close()
		return nil, nil, statusOutruled, ""
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, StatusFailed, "could not start " + name + ": " + err.Error()
	}
	afterStart(cmd)
	done := make(chan struct{})
	t.cmd, t.done, t.stdin = cmd, done, feed(stdin)
	ready()
	ended := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		t.left.processEnded(cmd.Process.Pid)
		release(cmd)
		close(done)
		_ = writer.Close()
		ended <- err
	}()
	return bufio.NewReader(reader), ended, "", ""
}

// exitFailure is a process that ended badly, in words.
func exitFailure(name string, err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Sprintf("%s exited with status %d", name, exit.ExitCode())
	}
	return err.Error()
}

// download fetches the images of a message, in order, and saves its files (decision 0119). Stop and Close end it.
func (m *Manager) download(t *thread, msg message) ([][]byte, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mu.Lock()
	if t.stopping || m.closing {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	t.cancel = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		t.cancel = nil
		m.mu.Unlock()
	}()
	var images [][]byte
	for _, image := range msg.images {
		raw, err := m.opts.Image(ctx, t.id, image.ID)
		if err != nil {
			return nil, err
		}
		images = append(images, raw)
	}
	for _, file := range msg.files {
		if err := m.saveFile(ctx, t.id, file); err != nil {
			// By its id only: a name is in no log.
			return nil, fmt.Errorf("file %s: %w", file.ID, err)
		}
	}
	return images, nil
}

// findProgram is a program of the member's own: on the PATH, else where its installers put it (a service's PATH is
// short).
func findProgram(name string, candidates ...string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New(name + " not found")
}

// FindClaude is the member's own `claude`.
func FindClaude(home string) (string, error) {
	candidates := []string{
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".claude", "local", "claude"),
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin/claude", "/usr/local/bin/claude")
	} else {
		candidates = append(candidates, filepath.Join(home, "AppData", "Roaming", "npm", "claude"))
	}
	return findProgram("claude", candidates...)
}

// FindAntigravity is the member's own `agy`.
func FindAntigravity(home string) (string, error) {
	candidates := []string{filepath.Join(home, ".local", "bin", "agy")}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/opt/homebrew/bin/agy", "/usr/local/bin/agy")
	} else {
		candidates = append(candidates, filepath.Join(home, "AppData", "Local", "agy", "bin", "agy"))
	}
	return findProgram("agy", candidates...)
}

// joinAnswer is the member's answer to one question as text: the labels they picked, then their own words.
func joinAnswer(q Question, reply Reply) string {
	var parts []string
	for _, choice := range reply.Choices {
		parts = append(parts, q.Options[choice].Label)
	}
	if reply.Text != "" {
		parts = append(parts, reply.Text)
	}
	return strings.Join(parts, ", ")
}
