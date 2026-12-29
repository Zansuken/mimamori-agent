package drive

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// agyUsageWait is how long `agy usage --json` has. It only asks the account's service for what is left, and runs after a
// turn that failed already: a few seconds, then the turn keeps its own error.
var agyUsageWait = 5 * time.Second

// agyUsageSince is the first agy that has the command (its maintainers say 1.5.22). An older one is not asked: an
// unknown word may be taken for a prompt.
var agyUsageSince = [3]int{1, 5, 22}

const agyUsageMost = 1 << 20

// agyAtLeast says version is x.y.z, or later than since. Whatever it can't read is older.
func agyAtLeast(version string, since [3]int) bool {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".", 3)
	if len(parts) != 3 {
		return false
	}
	for i, part := range parts {
		// 1.6.0-beta: the number before the dash.
		part, _, _ = strings.Cut(part, "-")
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return false
		}
		if n != since[i] {
			return n > since[i]
		}
	}
	return true
}

// agyLimited asks agy what is left after a turn failed, and says whether the limit of the group that covers the
// thread's model is reached (decision 0115), and when it resets: the zero time when nobody knows. Only an answer that
// reads as the command's own, whose group covers the model and holds a limit at zero, counts. Whatever else: the command
// failing, timing out or printing something else, an agy that is too old, a model nobody covers, a limit with something
// left: no limit. Its words, and what is left, are never read, kept or sent.
func agyLimited(agy, version, model string) (time.Time, bool) {
	if model == "" || model == "default" || !agyAtLeast(version, agyUsageSince) {
		return time.Time{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyUsageWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, agy, "usage", "--json")
	cmd.Dir, cmd.WaitDelay = os.TempDir(), time.Second
	asAgent(cmd)
	out, err := cmd.Output()
	if err != nil || len(out) > agyUsageMost {
		return time.Time{}, false
	}
	var usage struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Left  *float64 `json:"remaining_fraction"`
						Reset string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(out, &usage) != nil || usage.Status != "SUCCESS" || usage.Command.Name != "usage" {
		return time.Time{}, false
	}
	var resets time.Time
	limited, known := false, true
	for _, group := range usage.Command.Data.Groups {
		if !agyCovers(group.Name, model) {
			continue
		}
		for _, bucket := range group.Buckets {
			if bucket.Left == nil || *bucket.Left > 0 {
				continue
			}
			limited = true
			at, err := time.Parse(time.RFC3339, bucket.Reset)
			if err != nil {
				known = false
			} else if at.After(resets) {
				resets = at
			}
		}
	}
	if !limited || !known {
		return time.Time{}, limited
	}
	return resets, true
}

// agyCovers says a group of limits covers a model: the first word of its name and the first word of the model's id,
// before its first dash, are the same ("Gemini Models" and gemini-4-hydrogen-high). Nothing else is guessed.
func agyCovers(group, model string) bool {
	word, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(model)), "-")
	first, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(group)), " ")
	return word != "" && word == first
}
