package changes

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

// One turn's Git work on a real repository, MIMA_TURN_REPO, when it is set: the snapshot before the turn, the comparison
// after it, and git status as a lead's folder gets it. With MIMA_TURN_FOLDER set, a folder thread's instead: the
// comparison is with a snapshot of its start. Ten times, after one that is not counted; the times are logged.
func TestTimeOfATurn(t *testing.T) {
	dir := os.Getenv("MIMA_TURN_REPO")
	if dir == "" {
		t.Skip("MIMA_TURN_REPO is not set")
	}
	folder := os.Getenv("MIMA_TURN_FOLDER") != ""
	ctx := context.Background()
	own := t.TempDir()
	first := time.Now()
	start, err := Snapshot(ctx, dir, own, "refs/mimamori/bench-start")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first snapshot: %v", time.Since(first))
	from := "HEAD"
	if folder {
		from = start
	}
	var took []time.Duration
	for range 11 {
		begin := time.Now()
		if _, err := SnapshotWorktree(ctx, dir, own, "refs/mimamori/bench"); err != nil {
			t.Fatal(err)
		}
		if _, err := Compare(ctx, dir, own, from, folder, &mask.Masker{}); err != nil {
			t.Fatal(err)
		}
		CleanUnasked(ctx, dir, own)
		took = append(took, time.Since(begin))
	}
	Forget(ctx, dir, "refs/mimamori/bench")
	Forget(ctx, dir, "refs/mimamori/bench-start")
	took = took[1:]
	slices.Sort(took)
	t.Logf("each: %v", took)
	t.Logf("median: %v", took[len(took)/2])
}
