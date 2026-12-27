//go:build linux

package cmdline

import (
	"os"
	"strconv"
	"strings"
)

// processes is every process of the machine but those already dead, from /proc. A start is the time since the machine
// itself started, with that start's own id.
func processes() []proc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	since := strings.TrimSpace(string(boot))
	var all []proc
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		// The name is in parentheses and may hold anything. After it, from the third field: state, ppid, pgrp, session,
		// and further on starttime, the 22nd.
		fields := strings.Fields(string(raw)[strings.LastIndexByte(string(raw), ')')+1:])
		if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
			continue
		}
		p := proc{pid: pid, start: since + "/" + fields[19]}
		p.ppid, _ = strconv.Atoi(fields[1])
		p.group, _ = strconv.Atoi(fields[2])
		p.session, _ = strconv.Atoi(fields[3])
		all = append(all, p)
	}
	return all
}
