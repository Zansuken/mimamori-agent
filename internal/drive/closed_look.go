package drive

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// What judging one call costs (decision 0121). An agent chooses how long its command is, and a hook that takes too long
// is a hook Codex goes on without: so the disk is asked each thing once, and a call that still takes too long is refused.

const (
	// judgeTime is when the judge gives up between two words, and judgeLimit when it is no longer waited for: a disk
	// may not answer. Both end well before the 20 seconds an agent gives its hook.
	judgeTime  = 6 * time.Second
	judgeLimit = 9 * time.Second
)

// look is what judging one call has read of the disk. A nil one keeps nothing, and has no end.
type look struct {
	end    time.Time
	late   atomic.Bool
	folder *known
	stats  map[string]found
	lstats map[string]found
	links  map[string]string
	lists  map[string][]string
	judged map[judged]zone
	// scripts are the texts judged as commands, each by where it would run.
	scripts map[string][]string
	// renamed: the call gives a command's name to something else.
	renamed bool
	// asked counts what the disk was asked.
	asked int
	// trust: a `cd` to a folder that is there happens, whatever ran before it. Only to find a hint (closed_data.go),
	// never to let a call through.
	trust bool
}

func (l *look) trusts() bool { return l != nil && l.trust }

type found struct {
	info fs.FileInfo
	err  error
}

// judged is a name as it was given, and from where.
type judged struct{ name, cwd string }

func newLook(limit time.Duration) *look {
	return &look{
		end: time.Now().Add(limit), stats: map[string]found{}, lstats: map[string]found{}, links: map[string]string{},
		lists: map[string][]string{}, scripts: map[string][]string{},
		judged: map[judged]zone{},
	}
}

// looking is the closure for one call.
func (c closure) looking() closure {
	if c.look == nil {
		c.look = newLook(judgeTime)
	}
	return c
}

// over says the judge took too long: whatever is asked is refused.
func (l *look) over() bool {
	if l == nil {
		return false
	}
	if !l.late.Load() && time.Now().After(l.end) {
		l.late.Store(true)
	}
	return l.late.Load()
}

func (l *look) stat(name string) (fs.FileInfo, error) {
	if l == nil {
		return os.Stat(name)
	}
	known, ok := l.stats[name]
	if !ok {
		l.asked++
		known.info, known.err = os.Stat(name)
		l.stats[name] = known
	}
	return known.info, known.err
}

func (l *look) lstat(name string) (fs.FileInfo, error) {
	if l == nil {
		return os.Lstat(name)
	}
	known, ok := l.lstats[name]
	if !ok {
		l.asked++
		known.info, known.err = os.Lstat(name)
		l.lstats[name] = known
	}
	return known.info, known.err
}

// readlink is where a link leads, or "" for what is none.
func (l *look) readlink(name string) string {
	if l == nil {
		target, _ := os.Readlink(name)
		return target
	}
	target, ok := l.links[name]
	if !ok {
		l.asked++
		target, _ = os.Readlink(name)
		l.links[name] = target
	}
	return target
}

// linksIn are the links that stand in a folder.
func (l *look) linksIn(folder string) []string {
	if l == nil {
		l = newLook(judgeTime)
	}
	found, ok := l.lists[folder]
	if !ok {
		l.asked++
		entries, _ := os.ReadDir(folder)
		for _, entry := range entries {
			if entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				found = append(found, filepath.Join(folder, entry.Name()))
			}
		}
		l.lists[folder] = found
	}
	return found
}

// repository is the folder of the Git repository a folder is in, or the folder itself.
func (l *look) repository(folder string) string {
	for _, at := range lineage(textual(folder)) {
		if _, err := l.lstat(filepath.Join(at, ".git")); err == nil {
			return at
		}
	}
	return folder
}

// inTime is what judge says, or why the call is refused when it takes too long.
func inTime(limit time.Duration, judge func() string) string {
	said := make(chan string, 1)
	go func() {
		defer func() {
			// A text the judge can't go through is refused, and `mima serve` goes on.
			if recover() != nil {
				said <- closedNoRead
			}
		}()
		said <- judge()
	}()
	late := time.NewTimer(limit)
	defer late.Stop()
	select {
	case why := <-said:
		return why
	case <-late.C:
		return closedTooLong
	}
}
