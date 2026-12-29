package drive

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// The turn reads Codex's limits while the reader takes what Codex still says: run with -race.
func TestCodexLimitsAreReadWhileCodexSpeaks(t *testing.T) {
	var p codexTurn
	var speaking sync.WaitGroup
	speaking.Add(1)
	go func() {
		defer speaking.Done()
		for used := range 200 {
			p.Notification("account/rateLimits/updated", json.RawMessage(
				fmt.Sprintf(`{"rateLimits":{"limitId":"l%d","primary":{"usedPercent":%d,"resetsAt":%d}}}`, used%7, used%101, resetsAt.Unix())))
		}
	}()
	for range 200 {
		_ = p.limits.full()
		_ = p.limits.resets()
		time.Sleep(time.Microsecond)
	}
	speaking.Wait()
}
