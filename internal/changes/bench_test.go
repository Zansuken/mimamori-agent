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
// after it, and git status as a lead's folder gets it. Ten times; the times are logged, slowest last.
func TestTimeOfATurn(t *testing.T) {
	dir := os.Getenv("MIMA_TURN_REPO")
	if dir == "" {
		t.Skip("MIMA_TURN_REPO is not set")
	}
	ctx := context.Background()
	own := t.TempDir()
	var took []time.Duration
	for i := range 10 {
		start := time.Now()
		if _, err := SnapshotWorktree(ctx, dir, own, "refs/mimamori/bench"); err != nil {
			t.Fatal(err)
		}
		if _, err := Compare(ctx, dir, own, "HEAD", false, &mask.Masker{}); err != nil {
			t.Fatal(err)
		}
		CleanUnasked(ctx, dir, own)
		took = append(took, time.Since(start))
		_ = i
	}
	Forget(ctx, dir, "refs/mimamori/bench")
	slices.Sort(took)
	t.Logf("each: %v", took)
	t.Logf("median: %v", took[len(took)/2])
}
