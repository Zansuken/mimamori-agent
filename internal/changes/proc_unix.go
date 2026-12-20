//go:build !windows

package changes

import "os/exec"

func quiet(*exec.Cmd) {}
