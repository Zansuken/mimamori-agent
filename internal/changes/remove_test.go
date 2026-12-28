package changes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Many threads leave at once when driving goes off (MIM-213): Git fails a removal that meets another's half-removed one.
func TestManyWorktreesOfOneRepositoryAreRemovedAtOnce(t *testing.T) {
	r := newRepository(t)
	r.write("a.txt", numbered)
	r.commit("start")
	root := t.TempDir()
	trees := make([]string, 24)
	for i := range trees {
		trees[i] = filepath.Join(root, fmt.Sprint("t", i))
		r.git("worktree", "add", "-q", "-b", fmt.Sprint("b", i), trees[i])
	}
	errs := make([]error, len(trees))
	var all sync.WaitGroup
	for i, tree := range trees {
		all.Go(func() { errs[i] = RemoveWorktree(t.Context(), tree, "", time.Minute) })
	}
	all.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("%d: %v", i, err)
		}
		if _, err := os.Stat(trees[i]); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%d is still there", i)
		}
	}
}

// One that takes long never holds the others for ever, nor those of another repository.
func TestARemovalWaitsForItsTurnOnlySoLong(t *testing.T) {
	var trees []string
	for range 2 {
		r := newRepository(t)
		r.commit("start")
		tree := filepath.Join(t.TempDir(), "tree")
		r.git("worktree", "add", "-q", "-b", "side", tree)
		trees = append(trees, tree)
	}
	common, err := commonDir(t.Context(), trees[0])
	if err != nil {
		t.Fatal(err)
	}
	done, err := removals.take(t.Context(), common)
	if err != nil {
		t.Fatal(err)
	}
	brief, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := RemoveWorktree(brief, trees[0], "", time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the one behind: %v", err)
	}
	if err := RemoveWorktree(t.Context(), trees[1], "", time.Minute); err != nil {
		t.Errorf("another repository's: %v", err)
	}
	done()
	if err := RemoveWorktree(t.Context(), trees[0], "", time.Minute); err != nil {
		t.Errorf("once its turn came: %v", err)
	}
}
