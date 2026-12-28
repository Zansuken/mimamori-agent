//go:build windows

package cmdline

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func alive(pid int) bool {
	process, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(process) }()
	state, _ := syscall.WaitForSingleObject(process, 0)
	return state == syscall.WAIT_TIMEOUT
}

func deaf() {}

// leave has a program ask to leave its parent's job and group.
func leave(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// A program of the folder never stands for one of the PATH. Called by its path, it runs.
func TestAProgramOfTheFolderIsNotTakenForAnother(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "whoami.bat"), []byte("@echo planted\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// As a service has it: some shells set it themselves.
	env := []string{"nodefaultcurrentdirectoryinexepath="}
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); !strings.EqualFold(name, pathOnly) {
			env = append(env, v)
		}
	}
	for text, planted := range map[string]bool{"whoami": false, `.\whoami.bat`: true} {
		p, err := Start(text, dir, Env(env), nothing)
		if err != nil {
			t.Fatal(err)
		}
		ended(t, p)
		if said, _ := p.Tail.Read(); strings.Contains(said, "planted") != planted {
			t.Errorf("%s: %q", text, said)
		}
	}
}
