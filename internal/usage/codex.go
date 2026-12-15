package usage

import (
	"encoding/json"
	"strconv"
	"time"
)

// Codex CLI (MIM-32): its PostModelRequest hook carries each model request's model and token counts, in its documented
// hook schema (codex-rs/hooks/schema/generated/model-request.command.input.schema.json). The hook keeps those numbers
// as a pending batch for flush, as for the editor's stop (MIM-49); nothing else of the payload is kept.

// codexRequest lists the only fields of a PostModelRequest payload that are read for usage.
type codexRequest struct {
	HookEventName string  `json:"hook_event_name"`
	Model         string  `json:"model"`
	RequestID     string  `json:"request_id"`
	Attempt       int64   `json:"attempt_number"`
	ResponseID    *string `json:"response_id"`
	AgentID       string  `json:"agent_id"`
	TokenUsage    *struct {
		Input      int64 `json:"input_tokens"`
		Cached     int64 `json:"cached_input_tokens"`
		CacheWrite int64 `json:"cache_write_input_tokens"`
		Output     int64 `json:"output_tokens"`
	} `json:"token_usage"`
}

// CodexReply reads a PostModelRequest payload's usage: one reply per request attempt, its id the provider's response
// id, else `<request>:<attempt>`. OpenAI counts cached tokens inside the input and reasoning inside the output: the
// contract's input is the part not read from the cache. A request without counts gives nothing, never zeros.
func CodexReply(raw []byte, now time.Time) (Reply, bool) {
	var in codexRequest
	if json.Unmarshal(raw, &in) != nil || in.HookEventName != "PostModelRequest" || in.TokenUsage == nil {
		return Reply{}, false
	}
	u := in.TokenUsage
	if u.Input < 0 || u.Cached < 0 || u.CacheWrite < 0 || u.Output < 0 || u.Input+u.Output == 0 {
		return Reply{}, false
	}
	id := ""
	if in.ResponseID != nil {
		id = *in.ResponseID
	}
	if id == "" && in.RequestID != "" {
		id = in.RequestID + ":" + strconv.FormatInt(in.Attempt, 10)
	}
	if id == "" || len(id) > 128 || in.Model == "" || len(in.Model) > 100 {
		return Reply{}, false
	}
	cached := min(u.Cached, u.Input)
	return Reply{ID: id, At: now.UTC().Format(time.RFC3339Nano), Model: in.Model, Input: u.Input - cached,
		Output: u.Output, CacheRead: cached, CacheCreation: u.CacheWrite, Subagent: in.AgentID != ""}, true
}
