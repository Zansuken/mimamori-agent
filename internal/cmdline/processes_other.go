//go:build !windows && !linux

package cmdline

import (
	"os/exec"
	"strconv"
	"strings"
)

// processes is every process of the machine but those already dead, from ps. It says no session.
func processes() []proc {
	cmd := exec.Command("/bin/ps", "-axo", "pid=,ppid=,pgid=,stat=,lstart=")
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var all []proc
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 5 || strings.HasPrefix(fields[3], "Z") {
			continue
		}
		p := proc{start: strings.Join(fields[4:], " ")}
		p.pid, _ = strconv.Atoi(fields[0])
		p.ppid, _ = strconv.Atoi(fields[1])
		p.group, _ = strconv.Atoi(fields[2])
		all = append(all, p)
	}
	return all
}
