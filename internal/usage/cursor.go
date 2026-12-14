package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"time"
)

// The Grok Build editor, formerly Cursor (MIM-49): its `stop` hook carries the turn's model and token counts (seen in
// the installed 3.34 build, MIM-41; not in its documentation). The hook keeps only those numbers, as a pending batch
// that `mima flush` sends; the payload's other fields never leave the hook. `afterAgentResponse`, which carries the
// reply's text, stays ignored.

// cursorStop lists the only fields of a `stop` payload that are read for usage.
type cursorStop struct {
	HookEventName  string `json:"hook_event_name"`
	ConversationID string `json:"conversation_id"`
	GenerationID   string `json:"generation_id"`
	Model          string `json:"model"`
	ModelID        string `json:"model_id"`
	Input          *int64 `json:"input_tokens"`
	Output         *int64 `json:"output_tokens"`
	CacheRead      *int64 `json:"cache_read_tokens"`
	CacheWrite     *int64 `json:"cache_write_tokens"`
	EstimatedCost  *struct {
		ChargedCents *float64 `json:"charged_cents"`
	} `json:"estimated_cost"`
}

// pendingDir holds the batches the hook built, one file per turn, until flush sends them.
func pendingDir(home string) string { return filepath.Join(Dir(home), "pending") }

// CursorReply reads a `stop` payload's usage: one reply for the turn, its id `<conversation>:<generation>`. A payload
// without the four counts (an older build, the CLI's print mode) gives nothing, never zeros.
func CursorReply(raw []byte, now time.Time) (Reply, bool) {
	var in cursorStop
	if json.Unmarshal(raw, &in) != nil || in.HookEventName != "stop" {
		return Reply{}, false
	}
	if in.Input == nil || in.Output == nil || in.CacheRead == nil || in.CacheWrite == nil {
		return Reply{}, false
	}
	if *in.Input < 0 || *in.Output < 0 || *in.CacheRead < 0 || *in.CacheWrite < 0 {
		return Reply{}, false
	}
	model := in.ModelID
	if model == "" {
		model = in.Model
	}
	id := in.ConversationID + ":" + in.GenerationID
	if model == "" || len(model) > 100 || in.ConversationID == "" || in.GenerationID == "" || len(id) > 128 {
		return Reply{}, false
	}
	reply := Reply{ID: id, At: now.UTC().Format(time.RFC3339Nano), Model: model,
		Input: cursorFreshInput(*in.Input, *in.CacheRead, *in.CacheWrite), Output: *in.Output,
		CacheRead: *in.CacheRead, CacheCreation: *in.CacheWrite}
	if in.EstimatedCost != nil && in.EstimatedCost.ChargedCents != nil && *in.EstimatedCost.ChargedCents >= 0 &&
		!math.IsInf(*in.EstimatedCost.ChargedCents, 0) {
		// Cents to millionths of a USD.
		micros := int64(math.Round(*in.EstimatedCost.ChargedCents * 10_000))
		reply.Cost = &micros
	}
	return reply, true
}

// Hold keeps a turn's usage from the editor's `stop` hook, or a request's from Codex's PostModelRequest, for flush: called by the hook while the team's Usage is on.
// It writes one small file and never touches the network.
func Hold(home string, raw []byte, tool, session string, project *string, now time.Time) {
	if session == "" {
		return
	}
	var reply Reply
	var ok bool
	switch tool {
	case "cursor":
		reply, ok = CursorReply(raw, now)
	case "codex":
		// Codex's PostModelRequest, one per model request (MIM-32).
		reply, ok = CodexReply(raw, now)
	}
	if !ok {
		return
	}
	body, err := json.Marshal(Batch{Tool: tool, Session: session, Project: project, Replies: []Reply{reply}})
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte(tool + "\x00" + reply.ID))
	path := filepath.Join(pendingDir(home), hex.EncodeToString(sum[:12])+".json")
	if writeFile(path, body) == nil {
		// Staleness is judged on the file's time: stamp it with the hook's clock, not the file system's.
		_ = os.Chtimes(path, now, now)
	}
}

// PendingKept: a held turn the server could not take for this long is dropped.
const PendingKept = 7 * 24 * time.Hour

func dropStalePending(home string, now time.Time) {
	paths, _ := filepath.Glob(filepath.Join(pendingDir(home), "*.json"))
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && now.Sub(info.ModTime()) > PendingKept {
			_ = os.Remove(path)
		}
	}
}

// sendPending posts the held batches; each is deleted once the server took it or refused it for good.
func sendPending(post func(Batch) answer, home string) (answer, bool) {
	paths, _ := filepath.Glob(filepath.Join(pendingDir(home), "*.json"))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		var batch Batch
		if err != nil || json.Unmarshal(raw, &batch) != nil || len(batch.Replies) == 0 {
			_ = os.Remove(path)
			continue
		}
		switch got := post(batch); got {
		case answerOff, answerUnlinked:
			return got, true
		case answerRetry:
			continue
		default:
			_ = os.Remove(path)
		}
	}
	return answerOK, false
}

// cursorFreshInput is the contract's input, the part not read from or written to the cache. The editor sums what its
// providers report, some counting the cache in the input and some not; it tells them apart itself with this rule
// (`promptTokensOf` in its agent host, MIM-49): with a cache and an input at least as large, the input includes it.
func cursorFreshInput(input, cacheRead, cacheWrite int64) int64 {
	cache := cacheRead + cacheWrite
	if cache > 0 && input >= cache {
		return input - cache
	}
	return input
}
