// Package usage sends a team's Usage (decision 0042, spec MIM-40): per Claude Code reply, the model id and four token
// counts, read from the session's transcript. `mima hook` only notes where the transcript is, while the server says the
// team's Usage is on; `mima flush` reads what is new and posts it to `POST /api/usage`. No text and no path leave the
// machine: only the fields of Reply.
package usage

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/chat"
	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/send"
)

// MaxBatch is the most replies one request carries (packages/protocol, MAX_USAGE_BATCH).
const MaxBatch = 500

// Kept: a note whose transcripts have not changed for this long is deleted.
const Kept = 24 * time.Hour

// synthetic is the model Claude Code writes on a reply it made itself (an API error): no model ran.
const synthetic = "<synthetic>"

// Reply is what leaves the machine for one agent reply: counts, never words.
type Reply struct {
	ID            string `json:"id"`
	At            string `json:"at"`
	Model         string `json:"model"`
	Input         int64  `json:"input"`
	Output        int64  `json:"output"`
	CacheRead     int64  `json:"cacheRead"`
	CacheCreation int64  `json:"cacheCreation"`
	// CacheCreation1h is the part of CacheCreation written to the 1-hour cache, priced higher (MIM-42).
	CacheCreation1h int64 `json:"cacheCreation1h"`
	// Replies is how many model calls the counts add up, when more than one: a grok turn (MIM-46). Absent means one.
	Replies int64 `json:"replies,omitempty"`
	// Cost is what the tool itself priced the calls at, in millionths of a USD (grok's costUsdTicks, MIM-46).
	Cost *int64 `json:"cost,omitempty"`
	// Subagent: the reply was made inside a subagent (MIM-66, decision 0062), for the share on Stats.
	Subagent bool `json:"subagent,omitempty"`
}

// Batch is the body of `POST /api/usage` (packages/protocol, UsageBatch).
type Batch struct {
	Tool    string  `json:"tool"`
	Session string  `json:"session"`
	Project *string `json:"project"`
	Replies []Reply `json:"replies"`
}

// claudeLine lists the only fields of a Claude Code transcript line that Parse reads.
type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			Split         *struct {
				OneHour int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

// Parse reads one line of a Claude Code transcript and keeps a reply's usage: an assistant line with a message id, a
// model and its usage. Any other line, and a reply no model made, gives nothing. A subagent's line counts too.
func Parse(raw []byte) (Reply, bool) {
	var l claudeLine
	if json.Unmarshal(raw, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil {
		return Reply{}, false
	}
	m := l.Message
	if m.ID == "" || m.Model == "" || m.Model == synthetic || len(m.ID) > 128 || len(m.Model) > 100 {
		return Reply{}, false
	}
	u := m.Usage
	if u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheCreation < 0 {
		return Reply{}, false
	}
	var oneHour int64
	if u.Split != nil && u.Split.OneHour > 0 {
		oneHour = min(u.Split.OneHour, u.CacheCreation)
	}
	return Reply{ID: m.ID, At: l.Timestamp, Model: m.Model, Input: u.Input, Output: u.Output, CacheRead: u.CacheRead,
		CacheCreation: u.CacheCreation, CacheCreation1h: oneHour}, true
}

// Replies reads a transcript's lines and keeps one Reply per message: Claude Code writes a line per content block of a
// reply, each with the same usage, so the last line of a message id stands for it.
func Replies(lines [][]byte) []Reply {
	var order []string
	byID := map[string]Reply{}
	for _, raw := range lines {
		reply, ok := Parse(raw)
		if !ok {
			continue
		}
		if _, seen := byID[reply.ID]; !seen {
			order = append(order, reply.ID)
		}
		byID[reply.ID] = reply
	}
	replies := make([]Reply, 0, len(order))
	for _, id := range order {
		replies = append(replies, byID[id])
	}
	return replies
}

// Note is what the hook writes for a session: its transcript, its subagents' transcripts, and how far each is sent.
type Note struct {
	Tool      string           `json:"tool"`
	Session   string           `json:"session"`
	Project   *string          `json:"project"`
	Path      string           `json:"path"`
	Offset    int64            `json:"offset"`
	Subagents map[string]int64 `json:"subagents,omitempty"`
	// Own is the agent's own id of the conversation, when it isn't Session: a driven thread's (decision 0116). It stays here.
	Own string `json:"own,omitempty"`
	// Turns is the last grok turn sent (MIM-46): Path is then the session's usage.json, not a transcript.
	Turns int `json:"turns,omitempty"`
}

// Dir is where the notes live, given the home folder.
func Dir(home string) string { return filepath.Join(credentials.Dir(home), "usage") }

func notePath(home, tool, session string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + session))
	return filepath.Join(Dir(home), hex.EncodeToString(sum[:12])+".json")
}

// subagentsOf is where Claude Code writes the session's subagents' transcripts: `<session>/subagents/*.jsonl`, beside
// the session's own transcript.
func subagentsOf(transcript string) []string {
	found, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "*.jsonl"))
	return found
}

func sizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// Track notes a Claude Code session's transcript, a Gemini CLI session's file (MIM-65), an Antigravity transcript (MIM-67), or a grok session's usage.json
// (MIM-46), once, for flush to read. Called by the hook while the team's Usage is
// on. It records each transcript's size (no read): usage counts from the moment the machine knew Usage was on.
func Track(home string, raw []byte, tool, session string, project *string) {
	TrackOwn(home, raw, tool, session, session, project)
}

// ownKey keys the note of a conversation a driven thread went on in, beside the one it started in.
func ownKey(session, own string) string { return session + "\x00" + own }

// TrackOwn is Track for a session counted under another name than own, its agent's: a driven thread's. A thread that goes
// back goes on in another conversation (decision 0116), which gets a note of its own.
func TrackOwn(home string, raw []byte, tool, session, own string, project *string) {
	if session == "" || (tool != "claude-code" && tool != "grok" && tool != "gemini" && tool != "antigravity") {
		return
	}
	path := notePath(home, tool, session)
	first, err := load(path)
	if err == nil && (first.Own == own || first.Own == "" && own == session) {
		return
	}
	noted := err == nil
	if noted {
		path = notePath(home, tool, ownKey(session, own))
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	if tool == "grok" {
		trackGrok(home, path, session, project)
		return
	}
	var in struct {
		TranscriptPath string `json:"transcript_path"`
		// Antigravity's camelCase name for it (MIM-67).
		AgyTranscriptPath string `json:"transcriptPath"`
	}
	_ = json.Unmarshal(raw, &in)
	transcript := in.TranscriptPath
	if tool == "antigravity" {
		transcript = in.AgyTranscriptPath
	}
	if transcript == "" || !filepath.IsAbs(transcript) || filepath.Ext(transcript) != ".jsonl" {
		return
	}
	if noted && first.Path == transcript {
		return
	}
	note := Note{Tool: tool, Session: session, Project: project, Path: transcript, Offset: sizeOf(transcript)}
	if own != session {
		note.Own = own
	}
	if tool == "gemini" || tool == "antigravity" {
		// Gemini's and Antigravity's subagents write elsewhere: not read yet (decisions 0062, 0063).
		_ = save(path, note)
		return
	}
	for _, sub := range subagentsOf(transcript) {
		if note.Subagents == nil {
			note.Subagents = map[string]int64{}
		}
		note.Subagents[filepath.Base(sub)] = sizeOf(sub)
	}
	_ = save(path, note)
}

// Untrack deletes one session's note: its agent works outside the machine's folders (MIM-38), so nothing more of it
// is read.
func Untrack(home, tool, session string) { _ = os.Remove(notePath(home, tool, session)) }

// UntrackOwn is Untrack for a session TrackOwn noted.
func UntrackOwn(home, tool, session, own string) {
	Untrack(home, tool, session)
	Untrack(home, tool, ownKey(session, own))
}

// Forget deletes every note: Usage is off.
func Forget(home string) { _ = os.RemoveAll(Dir(home)) }

// Outcome is what sending the notes ended with.
type Outcome int

const (
	// Done: every note was sent as far as its transcripts go, or will be tried again at the next flush.
	Done Outcome = iota
	// Off: the server said the team's Usage is off (403 usage-off). The notes are deleted.
	Off
	// Unlinked: the server refused the machine token.
	Unlinked
)

// Send posts what is new in each noted transcript, its subagents' included. It stops at the first answer that says to.
func Send(ctx context.Context, client *http.Client, home string, creds credentials.Credentials, now time.Time) Outcome {
	// The editor's held turns first (MIM-49): each is one small batch.
	dropStalePending(home, now)
	switch got, stop := sendPending(func(b Batch) answer { return post(ctx, client, creds, b) }, home); {
	case stop && got == answerOff:
		Forget(home)
		return Off
	case stop:
		return Unlinked
	}
	paths, _ := filepath.Glob(filepath.Join(Dir(home), "*.json"))
	for _, path := range paths {
		note, err := load(path)
		if err != nil {
			_ = os.Remove(path)
			continue
		}
		if !recent(note, now) {
			_ = os.Remove(path)
			continue
		}
		var replies []Reply
		var next Note
		switch note.Tool {
		case "grok":
			replies, next = readGrok(note)
		case "gemini":
			replies, next = readGemini(note)
		case "antigravity":
			replies, next = readAntigravity(note)
		default:
			replies, next = read(note)
		}
		// What a copy holds from before was counted, or not, under the session it was said in (decision 0099).
		keep := floor.Keeps(home, cmp.Or(note.Own, note.Session))
		replies = slices.DeleteFunc(replies, func(r Reply) bool { return !keep(r.At) })
		for i := range replies {
			if _, err := time.Parse(time.RFC3339Nano, replies[i].At); err != nil {
				replies[i].At = now.UTC().Format(time.RFC3339Nano)
			}
		}
		sent := true
		for start := 0; start < len(replies) && sent; start += MaxBatch {
			batch := Batch{Tool: note.Tool, Session: note.Session, Project: note.Project,
				Replies: replies[start:min(start+MaxBatch, len(replies))]}
			switch post(ctx, client, creds, batch) {
			case answerOff:
				Forget(home)
				return Off
			case answerUnlinked:
				return Unlinked
			case answerRetry:
				// The offsets stay: the next flush sends these replies again, and the server drops the duplicates.
				sent = false
			}
		}
		if sent {
			_ = save(path, next)
		}
	}
	return Done
}

// recent tells whether one of the note's transcripts changed within Kept.
func recent(note Note, now time.Time) bool {
	files := []string{note.Path}
	if note.Tool == "claude-code" {
		files = append(files, subagentsOf(note.Path)...)
	}
	for _, file := range files {
		if info, err := os.Stat(file); err == nil && now.Sub(info.ModTime()) <= Kept {
			return true
		}
	}
	return false
}

// read returns the new replies of the note's transcripts, and the note with the offsets the next read starts from.
func read(note Note) ([]Reply, Note) {
	var lines [][]byte
	if raws, next, err := chat.ReadLines(note.Path, note.Offset); err == nil {
		lines = append(lines, raws...)
		note.Offset = next
	}
	replies := Replies(lines)
	var inside [][]byte
	for _, sub := range subagentsOf(note.Path) {
		name := filepath.Base(sub)
		raws, next, err := chat.ReadLines(sub, note.Subagents[name])
		if err != nil {
			continue
		}
		inside = append(inside, raws...)
		if note.Subagents == nil {
			note.Subagents = map[string]int64{}
		}
		note.Subagents[name] = next
	}
	for _, reply := range Replies(inside) {
		reply.Subagent = true
		replies = append(replies, reply)
	}
	return replies, note
}

type answer int

const (
	answerOK answer = iota
	answerOff
	answerUnlinked
	answerRetry
)

func post(ctx context.Context, client *http.Client, creds credentials.Credentials, batch Batch) answer {
	body, err := json.Marshal(batch)
	if err != nil {
		return answerOK
	}
	ctx, cancel := context.WithTimeout(ctx, send.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/usage", bytes.NewReader(body))
	if err != nil {
		return answerOK
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.Token)
	res, err := client.Do(req)
	if err != nil {
		return answerRetry
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusForbidden {
		var refused struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&refused)
		if refused.Error == "usage-off" {
			return answerOff
		}
	}
	switch send.Of(res.StatusCode) {
	case send.Unlinked:
		return answerUnlinked
	case send.Retry:
		return answerRetry
	default:
		// Accepted, or refused for good (402, 400, 413): these replies are not sent again.
		return answerOK
	}
}

func load(path string) (Note, error) {
	var note Note
	raw, err := os.ReadFile(path)
	if err != nil {
		return note, err
	}
	if err := json.Unmarshal(raw, &note); err != nil || note.Path == "" || note.Session == "" {
		return note, errors.New("broken note")
	}
	return note, nil
}

// save writes a note through a temporary file, so a reader never sees half of it.
func save(path string, note Note) error {
	raw, err := json.Marshal(note)
	if err != nil {
		return err
	}
	return writeFile(path, raw)
}

// writeFile writes through a temporary file in the same folder, so a reader never sees half of it.
func writeFile(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".note-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
