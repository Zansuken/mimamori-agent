package drive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
)

// The whole of a message that a handover only holds the start of (MIM-269, decision 0131 as amended): the agent a thread
// changed to reads it in a file, in the folder of the thread's files, where it may read already (decision 0121). It is no
// attachment: nothing counts it, checks its size or sends it, and no entry, log or message on the wire names it.

// Their names: an attached file's starts with 8 hexadecimal digits and a dash (filePath), so none can be one of these.
const (
	wholeRequest = "whole-request.txt"
	wholeLatest  = "whole-latest-message.txt"
)

// What ends a part that is cut, for the agent and in the thread's entry.
const (
	cutForAgent = "[Cut here. The whole message is in a file, named under \"Whole messages\" below.]"
	cutNotKept  = "[Cut here. The rest wasn't kept. Ask for it if you need it.]"
	cutPassed   = "[Cut here. The whole message was passed on.]"
	cutLost     = "[Cut here. The rest wasn't passed on.]"
)

// longer is what a part of a handover leaves out of its message.
type longer struct {
	// text is the whole message, "" when the part holds it all or when it wasn't kept.
	text string
	// path is the file that holds it, once written: for the agent alone.
	path string
	// cut says the part isn't the whole message.
	cut bool
}

// longerThan is what a part of max characters leaves out of a prompt. One an older mima cut is at its bound.
func longerThan(one knownEntry, max int) longer {
	switch n := Length(one.Entry.Text); {
	case one.Whole && n > max:
		return longer{text: one.Entry.Text, cut: true}
	case !one.Whole && n >= max-1:
		return longer{cut: true}
	}
	return longer{}
}

// part is text within max characters, its last line saying that it is cut when it is.
func (l longer) part(text string, max int, passed, lost string) string {
	if !l.cut {
		return cut(text, max)
	}
	note := lost
	if l.path != "" {
		note = passed
	}
	note = "\n" + note
	return cut(text, max-Length(note)) + note
}

// writeWhole puts the whole messages h leaves something out of in the thread's files, in the place of an earlier
// handover's. One that can't be written is said to be cut, and no file is named. Called with the lock held.
func (m *Manager) writeWhole(t *thread, h *Handover) {
	for name, l := range map[string]*longer{wholeRequest: &h.LongRequest, wholeLatest: &h.LongLatest} {
		l.text = t.masker.Text(l.text)
		path, err := m.wholeFile(t.id, name, l.text)
		if err != nil {
			m.opts.Log("thread %s: a whole message could not be passed on: %v", t.id, pathless.Bare(err))
			continue
		}
		l.path = path
	}
}

// wholeFile writes text in the thread's files under name, as a file of a message is (files.go), and says where. No text
// removes the one that is there.
func (m *Manager) wholeFile(thread, name, text string) (string, error) {
	target := filepath.Join(m.filesDir(thread), name)
	if text == "" {
		if realDir(m.filesRoot()) != nil || realDir(m.filesDir(thread)) != nil {
			return "", nil
		}
		if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", pathless.Bare(err)
		}
		return "", nil
	}
	if err := m.threadFiles(thread); err != nil {
		return "", err
	}
	part, err := os.CreateTemp(m.filesDir(thread), ".part-*")
	if err != nil {
		return "", pathless.Bare(err)
	}
	defer func() { _ = os.Remove(part.Name()) }()
	_, err = part.WriteString(text)
	if closing := part.Close(); err == nil {
		err = closing
	}
	if err == nil {
		err = os.Chmod(part.Name(), 0o400)
	}
	if err != nil {
		return "", pathless.Bare(err)
	}
	// A read-only file is not replaced on Windows, and what sits there may be a link: it goes first, never followed.
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", pathless.Bare(err)
	}
	if err := os.Rename(part.Name(), target); err != nil {
		return "", pathless.Bare(err)
	}
	return target, nil
}

// wholeLines tell the agent where the whole messages are, nil for none.
func (h Handover) wholeLines() []string {
	var lines []string
	for _, one := range []struct {
		longer
		title string
	}{{h.LongRequest, "The request"}, {h.LongLatest, "The latest message before this change"}} {
		if one.path != "" {
			lines = append(lines, fmt.Sprintf(`- %s: "%s" (%s)`, one.title, one.path, sizeText(len(one.text))))
		}
	}
	if lines == nil {
		return nil
	}
	return append([]string{"Each is saved whole on this computer, as it is only cut above. Read it all before you start:"}, lines...)
}
