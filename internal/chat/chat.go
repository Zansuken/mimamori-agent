// Package chat sends a member's shared agent chat (decision 0027, spec MIM-8). `mima hook` only notes where a session's
// transcript is, on the machine; `mima flush` reads what is new in it and posts prompts, text replies and tool names to
// `POST /api/chat`, only while the server says the member shares and the team allows it. No path leaves the machine.
package chat

import (
	"bufio"
	"bytes"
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

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/event"
	"github.com/Zansuken/mimamori-agent/internal/floor"
	"github.com/Zansuken/mimamori-agent/internal/send"
)

// MaxBatch is the most messages one request carries, and what the first read of a transcript keeps (packages/protocol,
// MAX_CHAT_BATCH).
const MaxBatch = 200

// Kept: a note whose transcript has not changed for this long is deleted (the server forgets the chat by then).
const Kept = 24 * time.Hour

// maxLine bounds one transcript line: a longer one (a big tool result) is skipped, never read whole.
const maxLine = 4 << 20

// Note is what the hook writes for a session: its transcript, and how far flush has sent it.
type Note struct {
	Tool    string `json:"tool"`
	Session string `json:"session"`
	Path    string `json:"path"`
	Offset  int64  `json:"offset"`
	// Hooks: Path is Mimamori's own log of what the hooks gave (RecordHooks), not the tool's transcript.
	Hooks bool `json:"hooks,omitempty"`
	// Subagents: a Claude Code session's subagent runs the hook saw start, by id, with their type and how far flush
	// has sent their transcript (MIM-66).
	Subagents map[string]*SubagentRead `json:"subagents,omitempty"`
	// Replies is an Antigravity transcript, read for its replies beside the hooks' log (MIM-67), and how far it is sent.
	Replies       string `json:"replies,omitempty"`
	RepliesOffset int64  `json:"repliesOffset,omitempty"`
}

// SubagentRead is one subagent run of a noted session: its type, and the offset in its transcript.
type SubagentRead struct {
	Type   string `json:"type"`
	Offset int64  `json:"offset"`
}

// maxSubagents bounds the runs one note keeps.
const maxSubagents = 100

// TrackSubagent notes a Claude Code subagent run, at its start, so flush reads the names of its tools (MIM-66). It
// needs the session's note, which Track wrote at an earlier hook.
func TrackSubagent(home, tool, session string, sub event.Subagent) {
	if tool != "claude-code" {
		return
	}
	path := notePath(home, tool, session)
	note, err := load(path)
	if err != nil || note.Hooks {
		return
	}
	if note.Subagents == nil {
		note.Subagents = map[string]*SubagentRead{}
	}
	if _, seen := note.Subagents[sub.Run]; seen || len(note.Subagents) >= maxSubagents {
		return
	}
	note.Subagents[sub.Run] = &SubagentRead{Type: sub.Type}
	_ = save(path, note)
}

// subagentTranscript is where Claude Code writes a run's transcript, beside the session's: `agent-<id>.jsonl`, or
// `<id>.jsonl` when the id already starts with `agent-`.
func subagentTranscript(transcript, run string) string {
	name := run
	if !strings.HasPrefix(name, "agent-") {
		name = "agent-" + name
	}
	if strings.ContainsAny(run, `/\`) || strings.Contains(run, "..") {
		return ""
	}
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", name+".jsonl")
}

// readSubagents returns the new tool calls of the note's subagent runs, updating their offsets in the note.
func readSubagents(note *Note) []Message {
	var found []Message
	for run, sub := range note.Subagents {
		path := subagentTranscript(note.Path, run)
		if path == "" {
			continue
		}
		lines, next, err := readLines(path, sub.Offset)
		if err != nil {
			continue
		}
		for _, l := range lines {
			found = append(found, ParseSubagent(l.Raw, event.Subagent{Run: run, Type: sub.Type})...)
		}
		sub.Offset = next
	}
	return found
}

// ownLog: the note's file is Mimamori's own log, deleted with its note. Codex notes from 0.1.8 say so by their tool.
func ownLog(note Note) bool { return note.Hooks || note.Tool == "codex" }

// Dir is where the notes live, given the home folder.
func Dir(home string) string { return filepath.Join(credentials.Dir(home), "chat") }

func notePath(home, tool, session string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + session))
	return filepath.Join(Dir(home), hex.EncodeToString(sum[:12])+".json")
}

// transcriptOf reads the transcript's path from a hook's input.
func transcriptOf(raw []byte) string {
	var in struct {
		TranscriptPath string `json:"transcript_path"`
	}
	_ = json.Unmarshal(raw, &in)
	return in.TranscriptPath
}

// Track notes the session's transcript, once, for flush to read. Called by the hook while the chat is shared. It writes a small file at most once per session and never reads the transcript.
func Track(home string, raw []byte, tool, session string) {
	if session == "" || (tool != "claude-code" && tool != "cursor" && tool != "grok") {
		return
	}
	path := notePath(home, tool, session)
	if _, err := os.Stat(path); err == nil {
		return
	}
	transcript := transcriptOf(raw)
	if transcript == "" || !filepath.IsAbs(transcript) {
		return
	}
	_ = save(path, Note{Tool: tool, Session: session, Path: transcript})
}

// Untrack deletes one session's note: its agent works outside the machine's folders (MIM-38), so nothing more of it
// is read.
func Untrack(home, tool, session string) {
	path := notePath(home, tool, session)
	if note, err := load(path); err == nil && ownLog(note) {
		_ = os.Remove(note.Path)
	}
	_ = os.Remove(path)
}

// Forget deletes every note: the chat is no longer shared.
func Forget(home string) { _ = os.RemoveAll(Dir(home)) }

// Outcome is what sending the notes ended with.
type Outcome int

const (
	// Done: every note was sent as far as its transcript goes, or will be tried again at the next flush.
	Done Outcome = iota
	// Off: the server said the chat is not shared (403 chat-off). The notes are deleted.
	Off
	// Unlinked: the server refused the machine token.
	Unlinked
)

// Send posts what is new in each noted transcript. It stops at the first answer that says to stop.
func Send(ctx context.Context, client *http.Client, home string, creds credentials.Credentials, now time.Time) Outcome {
	paths, _ := filepath.Glob(filepath.Join(Dir(home), "*.json"))
notes:
	for _, path := range paths {
		note, err := load(path)
		if err != nil {
			_ = os.Remove(path)
			continue
		}
		info, err := os.Stat(source(note))
		if err != nil || now.Sub(info.ModTime()) > Kept {
			_ = os.Remove(path)
			if ownLog(note) {
				// The log is Mimamori's own copy (MIM-32, MIM-58): it goes with its note.
				_ = os.Remove(note.Path)
			}
			continue
		}
		format := note.Tool
		if ownLog(note) {
			format = "codex"
		}
		messages, next, err := read(format, source(note), note.Offset)
		if err != nil {
			continue
		}
		if !ownLog(note) && len(note.Subagents) > 0 {
			messages = append(messages, readSubagents(&note)...)
		}
		if note.Replies != "" {
			messages, note.RepliesOffset = withAntigravityReplies(messages, note)
		}
		// What a copy holds from before it was said in a terminal (decision 0099): it stays there.
		keep := floor.KeepsChat(home, note.Session)
		messages = slices.DeleteFunc(messages, func(m Message) bool { return !keep(m.At) })
		// A line without a usable time is dated by its reading, so the server does not refuse the whole batch.
		for i := range messages {
			if _, err := time.Parse(time.RFC3339Nano, messages[i].At); err != nil {
				messages[i].At = now.UTC().Format(time.RFC3339Nano)
			}
		}
		if note.Offset == 0 && len(messages) > MaxBatch {
			messages = messages[len(messages)-MaxBatch:]
		}
		for start := 0; start < len(messages); start += MaxBatch {
			switch post(ctx, client, creds, note, messages[start:min(start+MaxBatch, len(messages))]) {
			case answerOff:
				Forget(home)
				return Off
			case answerUnlinked:
				return Unlinked
			case answerRetry:
				// The offset stays: the next flush sends these lines again, and the server drops the duplicates.
				continue notes
			}
		}
		note.Offset = next
		_ = save(path, note)
	}
	return Done
}

// line is one whole line of a transcript and where it starts. Raw is nil for a line longer than maxLine, never read.
type line struct {
	Offset int64
	Raw    []byte
}

// read returns the messages of the whole lines after offset, and the offset the next read starts from.
func read(tool, path string, offset int64) ([]Message, int64, error) {
	lines, next, err := readLines(path, offset)
	if err != nil {
		return nil, offset, err
	}
	switch tool {
	case "cursor":
		return parseCursorLines(lines), next, nil
	case "grok":
		messages, upTo := parseGrokLines(lines, next)
		return messages, upTo, nil
	case "codex":
		return parseCodexLines(lines), next, nil
	default:
		var messages []Message
		for _, l := range lines {
			messages = append(messages, Parse(l.Raw)...)
		}
		return messages, next, nil
	}
}

// EachLine gives fn every whole line of the file, one at a time: a transcript can be far larger than what should be held.
// A line longer than maxLine is skipped.
func EachLine(path string, fn func(raw []byte)) error {
	_, err := eachLine(path, 0, func(l line) {
		if l.Raw != nil {
			fn(l.Raw)
		}
	})
	return err
}

// readLines returns the whole lines after offset, and the offset after the last whole line.
func readLines(path string, offset int64) ([]line, int64, error) {
	var lines []line
	next, err := eachLine(path, offset, func(l line) { lines = append(lines, l) })
	return lines, next, err
}

// eachLine gives fn each whole line after offset, and returns the offset after the last one.
func eachLine(path string, offset int64, fn func(line)) (int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return offset, err
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}
	reader := bufio.NewReaderSize(file, 64<<10)
	next := offset
	for {
		raw, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// A line longer than the buffer: read to its end without keeping it.
			size := int64(len(raw))
			for errors.Is(err, bufio.ErrBufferFull) {
				raw, err = reader.ReadSlice('\n')
				size += int64(len(raw))
			}
			if err != nil {
				return next, nil
			}
			l := line{Offset: next}
			if size <= maxLine {
				// Long but bounded: worth reading whole once.
				l.Raw = readAt(file, next, size)
			}
			fn(l)
			next += size
			continue
		}
		if err != nil {
			// The end, or a line still being written: it is read next time.
			return next, nil
		}
		fn(line{Offset: next, Raw: bytes.TrimSpace(bytes.Clone(raw))})
		next += int64(len(raw))
	}
}

func readAt(file *os.File, offset, size int64) []byte {
	raw := make([]byte, size)
	if _, err := file.ReadAt(raw, offset); err != nil {
		return nil
	}
	return bytes.TrimSpace(raw)
}

type answer int

const (
	answerOK answer = iota
	answerOff
	answerUnlinked
	answerRetry
)

func post(ctx context.Context, client *http.Client, creds credentials.Credentials, note Note, messages []Message) answer {
	body, err := json.Marshal(struct {
		Tool     string    `json:"tool"`
		Session  string    `json:"session"`
		Messages []Message `json:"messages"`
	}{note.Tool, note.Session, messages})
	if err != nil {
		return answerOK
	}
	ctx, cancel := context.WithTimeout(ctx, send.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, creds.API+"/api/chat", bytes.NewReader(body))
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
		if refused.Error == "chat-off" {
			return answerOff
		}
	}
	switch send.Of(res.StatusCode) {
	case send.Unlinked:
		return answerUnlinked
	case send.Retry:
		return answerRetry
	default:
		// Accepted, or refused for good (402, 400, 413): these lines are not sent again.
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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(note)
	if err != nil {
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

// ReadLines returns the whole lines of a transcript after offset, and the offset the next read starts from. A line
// longer than the bound is skipped (nil), never read whole. Usage (MIM-40) reads transcripts the same way.
func ReadLines(path string, offset int64) ([][]byte, int64, error) {
	lines, next, err := readLines(path, offset)
	raws := make([][]byte, 0, len(lines))
	for _, l := range lines {
		raws = append(raws, l.Raw)
	}
	return raws, next, err
}
