package drive

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
)

// The home folder is kept in Git and the project is a folder of it: the thread's diff has the agent's edit and nothing
// of ~/.mimamori, where the thread's own state changes at each turn, and no object of the repository holds the token
// (MIM-209).
func TestAHomeKeptInGitKeepsMimasFolderOutOfTheDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	const falseToken = "mima_FALSE_token_209"
	s := newSetup(t)
	s.git(s.home, "init", "-q", "-b", "dev")
	s.git(s.home, "config", "core.autocrlf", "false")
	s.put(filepath.Join(s.folder, "kept.txt"), "kept\n")
	s.git(s.home, "add", "code")
	s.git(s.home, "commit", "-q", "-m", "init")
	s.put(filepath.Join(s.home, ".mimamori", "credentials.json"), `{"token":"`+falseToken+`"}`+"\n")
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.m.Send(id, "edit", "default", "accept-all")
	s.waitTurns(id, 2)
	if c := s.latest(id).Changes; names(c) != "added code/api/edited.txt" {
		t.Errorf("changes %s %+v", names(c), c)
	}
	out, err := exec.Command("git", "-C", s.home, "cat-file", "--batch-all-objects", "--batch").Output()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(falseToken)) {
		t.Error("an object of the repository holds the token")
	}
}
