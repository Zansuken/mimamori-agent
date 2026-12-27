//go:build !windows

package cmdline

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

const (
	// A command's processes are looked at often while it starts them, then seldom: one that leaves its group and its
	// session between two looks is not found.
	lookSoon  = 200 * time.Millisecond
	lookLater = 2 * time.Second
	soon      = 10 * time.Second
	// endGrace is what they get to end by themselves.
	endGrace = 3 * time.Second
	endTries = 50
)

// proc is one process of the machine.
type proc struct {
	pid, ppid, group int
	// session is 0 where the system doesn't say.
	session int
	start   string
}

// The command waits for a line before it starts, which comes once it is written down: a `mima` that dies in between
// leaves nothing. Then its text runs in sh, under the member's login shell, whose PATH a service doesn't have.
const (
	gate  = `read -r go || exit 1; exec "$@" </dev/null`
	inner = `exec /bin/sh -c "$1"`
	fish  = `exec /bin/sh -c $argv[1]`
)

func shell(text string) (*exec.Cmd, error) {
	args := []string{"-c", gate, "sh"}
	login := os.Getenv("SHELL")
	if !filepath.IsAbs(login) {
		login = "/bin/sh"
	}
	switch filepath.Base(login) {
	case "bash", "zsh", "ksh", "dash", "sh":
		args = append(args, login, "-l", "-c", inner, "sh", text)
	case "fish":
		args = append(args, login, "-l", "-c", fish, text)
	default:
		args = append(args, "/bin/sh", "-c", text)
	}
	cmd := exec.Command("/bin/sh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, nil
}

// tree is what a command started, as far as it was seen.
type tree struct {
	mu sync.Mutex
	// root leads the session the command was given: its number is no one else's while a process of it is left.
	root  int
	known map[int]string
	seen  func([]Member) error
	over  chan struct{}
	once  sync.Once
}

func begin(cmd *exec.Cmd, seen func([]Member) error) (*tree, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	t := &tree{root: cmd.Process.Pid, known: map[int]string{}, seen: seen, over: make(chan struct{})}
	err = os.ErrProcessDone
	if start, ok := startOf(t.root); ok {
		t.known[t.root] = start
		if err = seen(t.members()); err == nil {
			_, err = stdin.Write([]byte("go\n"))
		}
	}
	_ = stdin.Close()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	go t.watch()
	return t, nil
}

func (t *tree) members() []Member {
	all := make([]Member, 0, len(t.known))
	for pid, start := range t.known {
		all = append(all, Member{Pid: pid, Start: start})
	}
	slices.SortFunc(all, func(a, b Member) int { return a.Pid - b.Pid })
	return all
}

func (t *tree) watch() {
	began := time.Now()
	for {
		wait := lookLater
		if time.Since(began) < soon {
			wait = lookSoon
		}
		select {
		case <-t.over:
			return
		case <-time.After(wait):
			t.mu.Lock()
			if t.look() {
				_ = t.seen(t.members())
			}
			t.mu.Unlock()
		}
	}
}

// look finds what the known processes started, forgets those that ended, and says whether that changed anything. Called
// with the lock held.
func (t *tree) look() bool {
	all := processes()
	if all == nil {
		return false
	}
	now := belong(all, t.known, t.root)
	changed := len(now) != len(t.known)
	for pid, start := range now {
		changed = changed || t.known[pid] != start
	}
	t.known = now
	return changed
}

// belong is those of all that are the command's: the known ones still there, whatever is in the session root led, 0 for
// none, and then each one whose parent is the command's, or that shares a group or a session with one that is. A group or
// a session is made by a process for what it starts, so another's never holds one of these.
func belong(all []proc, known map[int]string, root int) map[int]string {
	now, groups, sessions := map[int]string{}, map[int]bool{}, map[int]bool{}
	if root != 0 {
		groups[root], sessions[root] = true, true
	}
	take := func(p proc) {
		now[p.pid], groups[p.group] = p.start, true
		if p.session != 0 {
			sessions[p.session] = true
		}
	}
	for _, p := range all {
		if start, ok := known[p.pid]; ok && start == p.start {
			take(p)
		}
	}
	for more := true; more; {
		more = false
		for _, p := range all {
			if _, ok := now[p.pid]; ok {
				continue
			}
			_, child := now[p.ppid]
			if child || groups[p.group] || sessions[p.session] {
				take(p)
				more = true
			}
		}
	}
	return now
}

// end asks what the command started to end, then ends it.
func (t *tree) end() {
	t.once.Do(func() { close(t.over) })
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.root == 0 {
		return
	}
	t.known = endAll(t.known, t.root)
	_ = t.seen(t.members())
	if len(t.known) == 0 {
		// Its number may be another's from now on.
		t.root = 0
	}
}

func endAll(known map[int]string, root int) map[int]string {
	left := func() bool {
		known = belong(processes(), known, root)
		return len(known) > 0
	}
	if !left() {
		return known
	}
	for pid := range known {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	for until := time.Now().Add(endGrace); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if !left() {
			return known
		}
	}
	// What starts another one while it is ended is looked for again.
	for range endTries {
		for pid := range known {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		time.Sleep(20 * time.Millisecond)
		if !left() {
			break
		}
	}
	return known
}

// End ends what a `mima` that is gone had started and wrote down, with what those started since: only processes with the
// same number that began at the same time.
func End(members []Member) {
	known := map[int]string{}
	for _, m := range members {
		known[m.Pid] = m.Start
	}
	endAll(known, 0)
}

func startOf(pid int) (string, bool) {
	for _, p := range processes() {
		if p.pid == pid {
			return p.start, true
		}
	}
	return "", false
}
