//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `mima install` runs `claude` and the editor's command, which npm may have installed as a script that starts `node` by
// its bare name: never the one of the folder it runs in, whichever kind of program that is (MIM-216).
func TestInstallNeverRunsTheFoldersNode(t *testing.T) {
	// Claude Code sets it for what it runs, this test maybe. t.Setenv puts it back.
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "")
	if err := os.Unsetenv("NoDefaultCurrentDirectoryInExePath"); err != nil {
		t.Fatal(err)
	}
	put := func(path string, content []byte) {
		t.Helper()
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	put(filepath.Join(bin, "node.cmd"), []byte("@echo the real one\r\n"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	launcher := filepath.Join(t.TempDir(), "claude.cmd")
	put(launcher, []byte("@ECHO off\r\n\"node\" %*\r\n"))
	// Any program of Windows does for the .exe.
	program, err := os.ReadFile(filepath.Join(os.Getenv("SystemRoot"), "System32", "whoami.exe"))
	if err != nil {
		t.Fatal(err)
	}
	opts, err := installOptions()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"node.exe": program, "node.cmd": []byte("@echo planted\r\n"), "node.bat": []byte("@echo planted\r\n"),
	} {
		dir := t.TempDir()
		put(filepath.Join(dir, name), content)
		out, err := opts.Run(t.Context(), dir, launcher, "--version")
		if err != nil || strings.TrimSpace(string(out)) != "the real one" {
			t.Errorf("%s: %v, %d bytes that are not Node's", name, err, len(out))
		}
	}
}
