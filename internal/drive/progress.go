package drive

import (
	"encoding/json"
	"regexp"
	"sort"
)

// What a step is writing (MIM-101, decision 0087): how much, never the words. It is kept in memory for the daemon to
// send now and then, and ends with the thread's next entry.

// What an agent does between two entries (packages/protocol ThreadDoing).
const (
	DoingReading  = "reading"
	DoingThinking = "thinking"
	DoingReply    = "reply"
	DoingTool     = "tool"
)

// Progress is what a thread's running step is writing. Seq is the number its next entry will have.
type Progress struct {
	Thread  string `json:"thread"`
	Seq     int    `json:"seq"`
	Doing   string `json:"doing"`
	Tool    string `json:"tool,omitempty"`
	Summary string `json:"summary,omitempty"`
	Chars   int    `json:"chars"`
}

// maxProgressArgs is how much of a call's arguments is kept to find the file they name first.
const maxProgressArgs = 4_096

// firstPath is the file a call names, when its arguments, still being written, begin with it.
var firstPath = regexp.MustCompile(`^\s*\{\s*"path"\s*:\s*("(?:[^"\\]|\\.)*")`)

func pathSoFar(args []byte) string {
	found := firstPath.FindSubmatch(args)
	if found == nil {
		return ""
	}
	var path string
	_ = json.Unmarshal(found[1], &path)
	return path
}

// Progressed is signalled when a step's progress changed: Progress then holds it.
func (m *Manager) Progressed() <-chan struct{} { return m.progressed }

// Progress is what each thread's running step is writing now, if it is known.
func (m *Manager) Progress() []Progress {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Progress
	for id, t := range m.threads {
		if t.progress == nil || t.stopping {
			continue
		}
		p := *t.progress
		p.Thread, p.Seq = id, t.state.Next
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Thread < all[j].Thread })
	return all
}

// writing sets what the step is writing. Called with the lock held.
func (m *Manager) writing(t *thread, p Progress) {
	t.progress = &p
	select {
	case m.progressed <- struct{}{}:
	default:
	}
}
