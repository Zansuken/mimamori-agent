//go:build windows

package drive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// npmLauncher is what npm writes on Windows for a program with no Node beside it: `node` by its bare name.
const npmLauncher = "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n\r\n" +
	"IF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n  SET PATHEXT=%PATHEXT:;.JS;=;%\r\n)\r\n\r\n" +
	"endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\" %*\r\n"

// planted is a `node` that stands where an agent starts, to run in place of the member's own.
type planted struct {
	t *testing.T
	// find is an agent as npm installs it: its launcher, whose Node, in the PATH, is this test's program.
	find   func() (string, error)
	marker string
}

func newPlanted(t *testing.T) *planted {
	t.Helper()
	// Claude Code sets it for what it runs, this test maybe. t.Setenv puts it back.
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "")
	if err := os.Unsetenv("NoDefaultCurrentDirectoryInExePath"); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	launcher, bin := filepath.Join(t.TempDir(), "agent.cmd"), t.TempDir()
	write(t, launcher, npmLauncher)
	write(t, filepath.Join(bin, "node.cmd"), "@\""+program+"\" %*\r\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &planted{t: t, find: func() (string, error) { return launcher, nil }, marker: filepath.Join(t.TempDir(), "ran")}
}

// in plants a harmless one in dir.
func (p *planted) in(dir string) {
	p.t.Helper()
	write(p.t, filepath.Join(dir, "node.cmd"), "@echo ran>> \""+p.marker+"\"\r\n@exit /b 1\r\n")
}

func (p *planted) check() {
	p.t.Helper()
	if _, err := os.Stat(p.marker); err == nil {
		p.t.Error("the folder's own node ran in place of Node")
	}
}

func finders(o *Options) map[string]*func() (string, error) {
	return map[string]*func() (string, error){
		AgentClaude: &o.Claude, AgentCodex: &o.Codex, AgentAntigravity: &o.Antigravity,
		AgentPi: &o.Pi, AgentOpenCode: &o.OpenCode, AgentGrok: &o.Grok,
	}
}

// A turn, then one that resumes its conversation, for every agent (MIM-216).
func TestATurnNeverRunsTheProjectsNode(t *testing.T) {
	for _, agent := range ruledAgents() {
		t.Run(agent.name, func(t *testing.T) {
			s := agent.setup(t)
			p := newPlanted(t)
			p.in(s.folder)
			*finders(&s.m.opts)[agent.name] = p.find
			mode := "accept-all"
			if agent.name == AgentAntigravity {
				mode = "accept-edits"
			}
			agent.start(s, "reply", mode)
			s.turned(1)
			p.check()
			s.m.Send(id, "reply", "default", mode)
			for _, e := range s.turned(2) {
				if e.Kind == KindTurn && e.Status != StatusDone {
					t.Errorf("a turn ended %s: %s", e.Status, why(e))
				}
			}
			p.check()
		})
	}
}

// The copy an agent makes of its conversation to go back (decision 0116).
func TestGoingBackNeverRunsTheProjectsNode(t *testing.T) {
	for _, agent := range []string{AgentClaude, AgentAntigravity, AgentCodex, AgentOpenCode} {
		t.Run(agent, func(t *testing.T) {
			s := remembering(t, agent)
			s.starts(agent, false, "do know PLUM")
			s.turned(1)
			s.says("do know CEDAR")
			before := s.turned(2)
			p := newPlanted(t)
			p.in(s.folder)
			// OpenCode's server runs there.
			p.in(filepath.Join(credentials.Dir(s.home), "agents"))
			*finders(&s.m.opts)[agent] = p.find
			s.goBack(at(t, before, KindPrompt, "do know CEDAR"), false, "do know OAK")
			if got := knows(s.turned(3)); got != "do know PLUM|do know OAK" {
				t.Errorf("after going back it remembers %q", got)
			}
			p.check()
		})
	}
}

// Its name is short: see led.
func TestHelperNode(t *testing.T) {
	l := newLed(t)
	p := newPlanted(t)
	p.in(l.tree(id))
	l.git(l.tree(id), "add", "-A")
	l.git(l.tree(id), "commit", "-q", "-m", "a node of its own")
	key := l.works("accept-all")
	l.m.opts.Claude = p.find
	l.starts(key, otherID, 1, "", "reply", "accept-all")
	if e := lastOf(l.waitTurns(otherID, 1)); e.Status != StatusDone {
		t.Errorf("the helper's turn: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(l.tree(otherID), "node.cmd")); err != nil {
		t.Error("the helper's worktree has no node of its own")
	}
	p.check()
}

// What `mima` asks an agent outside a turn: version, sign-in, models.
func TestAProbeNeverRunsTheFoldersNode(t *testing.T) {
	for agent, fake := range map[string]string{
		AgentClaude: "CLAUDE", AgentCodex: "CODEX", AgentAntigravity: "AGY", AgentPi: "PI", AgentOpenCode: "OPENCODE", AgentGrok: "GROK",
	} {
		t.Run(agent, func(t *testing.T) {
			p, home, here := newPlanted(t), t.TempDir(), t.TempDir()
			t.Setenv("MIMA_FAKE_"+fake, filepath.Join(t.TempDir(), "told"))
			p.in(filepath.Join(credentials.Dir(home), "agents"))
			// Some are asked from the folder `mima` itself runs in.
			p.in(here)
			t.Chdir(here)
			var finds Options
			for _, find := range finders(&finds) {
				*find = func() (string, error) { return "", errors.New("no") }
			}
			*finders(&finds)[agent] = p.find
			agents := Probe(context.Background(), home, finds.Claude, finds.Antigravity, finds.Pi, finds.Codex, finds.OpenCode, finds.Grok)
			i := slices.IndexFunc(agents, func(a MachineAgent) bool { return a.Agent == agent })
			if agents[i].Version == nil || len(agents[i].Models) == 0 {
				raw, _ := json.Marshal(agents[i])
				t.Errorf("it did not answer: %s", raw)
			}
			p.check()
		})
	}
}

func TestAskingForSkillsNeverRunsTheFoldersNode(t *testing.T) {
	for agent, setup := range map[string]func(*testing.T) *setup{AgentClaude: newSetup, AgentCodex: newCodexSetup} {
		t.Run(agent, func(t *testing.T) {
			s := setup(t)
			p := newPlanted(t)
			p.in(s.folder)
			p.in(filepath.Join(credentials.Dir(s.home), "agents"))
			*finders(&s.m.opts)[agent] = p.find
			claudeCommands(t, claudeEntry("mine", "Mine.", "user"))
			codexSkillList(t, codexSkill("mine", "Mine.", "user", filepath.Join(s.home, "mine", "SKILL.md")))
			if got, failure := s.m.Skills(t.Context(), agent, "~/code/api", s.folder, ""); failure != "" || listedNames(got) != "mine" {
				t.Errorf("%q %q", failure, listedNames(got))
			}
			p.check()
		})
	}
}
