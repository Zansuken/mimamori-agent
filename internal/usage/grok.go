package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// The grok terminal (MIM-46): grok writes each session's usage itself, per turn and per model, in
// `<grok home>/sessions/<cwd>/<session>/usage.json`. Only that file is read: never `updates.jsonl` (the conversation).

// grokSession is the shape of a grok session id: a UUID. Anything else is never put in a path pattern.
var grokSession = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{0,99}$`)

// grokTicksPerMicro: grok prices in ticks of 10^-10 USD; Reply.Cost is in millionths of a USD.
const grokTicksPerMicro = 10_000

// grokHome is grok's folder: GROK_HOME when set, else ~/.grok (grok's own rule).
func grokHome(home string) string {
	if dir := os.Getenv("GROK_HOME"); dir != "" && filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(home, ".grok")
}

// grokCounts lists the only fields of grok's usage.json that are read: counts and model ids.
type grokCounts struct {
	InputTokens         int64  `json:"inputTokens"`
	OutputTokens        int64  `json:"outputTokens"`
	CachedReadTokens    int64  `json:"cachedReadTokens"`
	CacheCreationTokens int64  `json:"cacheCreationTokens"`
	ModelCalls          int64  `json:"modelCalls"`
	CostUsdTicks        *int64 `json:"costUsdTicks"`
}

type grokTurn struct {
	grokCounts
	TurnNumber     int                   `json:"turnNumber"`
	EndedAt        string                `json:"endedAt"`
	PrimaryModelID string                `json:"primaryModelId"`
	ModelUsage     map[string]grokCounts `json:"modelUsage"`
}

type grokUsage struct {
	Turns []grokTurn `json:"turns"`
}

func loadGrok(path string) (grokUsage, error) {
	var u grokUsage
	raw, err := os.ReadFile(path)
	if err != nil {
		return u, err
	}
	err = json.Unmarshal(raw, &u)
	return u, err
}

// lastTurn is the highest turn number in the file, 0 for none.
func (u grokUsage) lastTurn() int {
	last := 0
	for _, t := range u.Turns {
		last = max(last, t.TurnNumber)
	}
	return last
}

// trackGrok notes a grok session's usage.json and the turns it already holds: usage counts from the moment the
// machine knew Usage was on. The session's folder exists from its start; usage.json only after its first turn.
func trackGrok(home, notePath, session string, project *string) {
	if !grokSession.MatchString(session) {
		return
	}
	dirs, _ := filepath.Glob(filepath.Join(grokHome(home), "sessions", "*", session))
	if len(dirs) != 1 {
		return
	}
	path := filepath.Join(dirs[0], "usage.json")
	turns := 0
	if u, err := loadGrok(path); err == nil {
		turns = u.lastTurn()
	}
	_ = save(notePath, Note{Tool: "grok", Session: session, Project: project, Path: path, Turns: turns})
}

// GrokReplies turns the finished turns after `after` into replies: one per turn and model, its id
// `<session>:<turn>:<model>`. Each turn is sent once (his choice, 2026-12-14): a turn grok writes again later is not.
func GrokReplies(u grokUsage, session string, after int) []Reply {
	var replies []Reply
	for _, t := range u.Turns {
		if t.TurnNumber <= after || t.EndedAt == "" {
			continue
		}
		byModel := t.ModelUsage
		if len(byModel) == 0 && t.PrimaryModelID != "" {
			byModel = map[string]grokCounts{t.PrimaryModelID: t.grokCounts}
		}
		models := make([]string, 0, len(byModel))
		for model := range byModel {
			models = append(models, model)
		}
		slices.Sort(models)
		for _, model := range models {
			if reply, ok := grokReply(session, t, model, byModel[model]); ok {
				replies = append(replies, reply)
			}
		}
	}
	return replies
}

func grokReply(session string, t grokTurn, model string, c grokCounts) (Reply, bool) {
	id := session + ":" + strconv.Itoa(t.TurnNumber) + ":" + model
	if model == "" || len(model) > 100 || len(id) > 128 || c.ModelCalls <= 0 {
		return Reply{}, false
	}
	if c.InputTokens < 0 || c.OutputTokens < 0 || c.CachedReadTokens < 0 || c.CacheCreationTokens < 0 {
		return Reply{}, false
	}
	// grok's input counts the cache too; the contract's input is the fresh part only, as for Claude Code.
	fresh := max(0, c.InputTokens-c.CachedReadTokens-c.CacheCreationTokens)
	at := t.EndedAt
	if parsed, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = parsed.UTC().Format(time.RFC3339Nano)
	}
	reply := Reply{ID: id, At: at, Model: model, Input: fresh, Output: c.OutputTokens, CacheRead: c.CachedReadTokens,
		CacheCreation: c.CacheCreationTokens}
	if c.ModelCalls > 1 {
		reply.Replies = c.ModelCalls
	}
	if c.CostUsdTicks != nil && *c.CostUsdTicks >= 0 {
		micros := *c.CostUsdTicks / grokTicksPerMicro
		reply.Cost = &micros
	}
	return reply, true
}

// readGrok returns the finished turns grok wrote since the note, and the note with the last turn read.
func readGrok(note Note) ([]Reply, Note) {
	u, err := loadGrok(note.Path)
	if err != nil {
		return nil, note
	}
	replies := GrokReplies(u, note.Session, note.Turns)
	for _, t := range u.Turns {
		if t.TurnNumber > note.Turns && t.EndedAt != "" {
			note.Turns = t.TurnNumber
		}
	}
	return replies, note
}
