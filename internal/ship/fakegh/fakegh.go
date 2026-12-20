// Package fakegh stands for `gh` in the tests: it keeps one branch's pull request in a file. Only tests import it.
package fakegh

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// State is what it knows, and how it behaves: Mode is "", signed-out, base-missing or refused.
type State struct {
	Mode                     string
	Number                   int
	Title, Body, Base, Head  string
	State, Mergeable, Checks string
}

func file(dir string) string { return filepath.Join(dir, "gh.json") }

// Read is its state, empty before the first Write.
func Read(dir string) State {
	var s State
	raw, _ := os.ReadFile(file(dir))
	_ = json.Unmarshal(raw, &s)
	return s
}

// Write sets its state.
func Write(dir string, s State) {
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(file(dir), raw, 0o600); err != nil {
		panic(err)
	}
}

// Play runs `gh` with the process's arguments and returns its exit code.
func Play(dir string) int {
	s := Read(dir)
	args := os.Args[1:]
	say := func(code int, text string) int {
		_, _ = fmt.Fprintln(os.Stderr, text)
		return code
	}
	if s.Mode == "signed-out" {
		return say(4, "To get started with GitHub CLI, please run:  gh auth login")
	}
	if len(args) < 2 || args[0] != "pr" || os.Getenv("GH_PROMPT_DISABLED") == "" {
		return say(1, "unexpected: "+strings.Join(args, " "))
	}
	switch args[1] {
	case "view":
		if s.Number == 0 {
			return say(1, `no pull requests found for branch "`+args[2]+`"`)
		}
		checks := json.RawMessage(s.Checks)
		if s.Checks == "" {
			checks = json.RawMessage("[]")
		}
		out, _ := json.Marshal(map[string]any{"number": s.Number, "title": s.Title, "url": fmt.Sprintf("https://github.com/acme/api/pull/%d", s.Number),
			"state": s.State, "mergeable": s.Mergeable, "baseRefName": s.Base, "headRefOid": s.Head, "statusCheckRollup": checks})
		fmt.Println(string(out))
		return 0
	case "create":
		switch s.Mode {
		case "base-missing":
			return say(1, "pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, No commits between dev and mimamori/1, Base ref must be a branch (createPullRequest)")
		case "refused":
			return say(1, "pull request create failed: GraphQL: No commits between dev and mimamori/1 (createPullRequest)")
		}
		body, _ := io.ReadAll(os.Stdin)
		next := State{Number: s.Number + 1, Body: string(body), State: "OPEN", Mergeable: "MERGEABLE"}
		for _, arg := range args[2:] {
			if value, ok := strings.CutPrefix(arg, "--title="); ok {
				next.Title = value
			}
			if value, ok := strings.CutPrefix(arg, "--base="); ok {
				next.Base = value
			}
		}
		head, _ := exec.Command("git", "rev-parse", "HEAD").Output()
		next.Head = strings.TrimSpace(string(head))
		Write(dir, next)
		return 0
	}
	return say(1, "unexpected: "+args[1])
}
