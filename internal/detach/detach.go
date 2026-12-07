// Package detach starts a process that outlives the one starting it: `mima hook` starts `mima flush` this way and
// returns at once. The child gets no stdin, stdout or stderr, so the coding tool never waits on its output.
package detach

import "os/exec"

// Start runs path with args in the background, in its own session or process group, and lets it go.
func Start(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
