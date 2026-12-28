package drive

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// filtered makes the linked folder's *.bin files go through a filter that only the repository's config sets, which
// changes their content, as Git LFS set with --local does (decision 0113).
func (s *setup) filtered() {
	s.t.Helper()
	s.put(filepath.Join(s.folder, ".gitattributes"), "*.bin filter=lfs -text\n")
	s.git(s.folder, "config", "filter.lfs.clean", "sed 's/^/stored: /'")
	s.git(s.folder, "config", "filter.lfs.smudge", "sed 's/^stored: //'")
	s.put(filepath.Join(s.folder, "a.bin"), "first\n")
	s.git(s.folder, "add", "-A")
	s.git(s.folder, "commit", "-q", "-m", "filtered")
}

// touch writes the file again with its bytes, later: Git sees it touched.
func (s *setup) touch(path string) {
	s.t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	s.put(path, string(raw))
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(path, later, later)
}

// A worktree's files are compared with a commit, whose copy went through the filter: a file Git sees touched is left
// out, and the report says so. A report that went without it to a server that did not take it goes again.
func TestAWorktreeLeavesOutWhatItCantTell(t *testing.T) {
	// A Git LFS installed for the whole system, as on GitHub's runners, would be the member's own filter: it then runs.
	ownConfig(t)
	s := newRepo(t)
	s.filtered()
	s.m.Start(id, "~/code/api", true, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	s.touch(filepath.Join(s.tree(), "a.bin"))
	s.later(time.Minute)
	s.m.Look(id)
	r := s.latest(id)
	if names(r.Changes) != "added edited.txt" || !r.Changes.Unsure {
		t.Fatalf("report %s, unsure %v", names(r.Changes), r.Changes.Unsure)
	}
	s.m.AckChanges(id, r.Rev)
	s.m.ReportAgain(id)
	if again := s.latest(id); again.Rev != r.Rev+1 || !again.Changes.Unsure {
		t.Errorf("again %d, unsure %v", again.Rev, again.Changes.Unsure)
	}
	s.m.mu.Lock()
	points := s.m.threads[id].points.List
	s.m.mu.Unlock()
	if len(points) == 0 || !points[0].OnDisk || points[0].Tree == "" {
		t.Errorf("points %+v", points)
	}
}

// A folder thread's start is a snapshot of the bytes on disk: such a file counts as changed only when they changed.
func TestAFolderComparesTheBytesOfAFilteredFile(t *testing.T) {
	ownConfig(t)
	s := newRepo(t)
	s.filtered()
	s.m.Start(id, "~/code/api", false, "edit", "default", "accept-all")
	s.waitTurns(id, 1)
	r := s.latest(id)
	if names(r.Changes) != "added edited.txt" || r.Changes.Unsure {
		t.Fatalf("report %s, unsure %v", names(r.Changes), r.Changes.Unsure)
	}
	s.m.mu.Lock()
	onDisk := s.m.threads[id].state.OnDisk
	s.m.mu.Unlock()
	if !onDisk {
		t.Error("its start is not said to hold the bytes")
	}
	// Nothing to say again without it.
	s.m.AckChanges(id, r.Rev)
	s.m.ReportAgain(id)
	if got := s.m.Reports(); len(got) > 0 {
		t.Errorf("reported again without it: %+v", got)
	}
	s.touch(filepath.Join(s.folder, "a.bin"))
	s.later(time.Minute)
	s.m.Look(id)
	s.quiet(id)
	if got := s.m.Reports(); len(got) > 0 {
		t.Errorf("touched, its bytes the same: %+v", got)
	}
	s.put(filepath.Join(s.folder, "a.bin"), "second\n")
	s.later(time.Minute)
	s.m.Look(id)
	if r := s.latest(id); names(r.Changes) != "modified a.bin|added edited.txt" || r.Changes.Unsure {
		t.Errorf("report %s, unsure %v", names(r.Changes), r.Changes.Unsure)
	}
}
