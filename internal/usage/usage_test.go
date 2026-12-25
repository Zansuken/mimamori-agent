package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/floor"
)

var contract = filepath.Join("..", "..", "testdata", "contract", "usage")

func lines(t *testing.T, path string) [][]byte {
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
}

// The contract (ironclad rule 5): what mima builds from the transcript fixture is the batch packages/protocol accepts.
func TestRepliesFromTheTranscriptFixtureMatchTheContract(t *testing.T) {
	project := "acme-api"
	got := Batch{Tool: "claude-code", Session: "sess-1", Project: &project,
		Replies: Replies(lines(t, filepath.Join(contract, "claude-code.transcript.jsonl")))}
	raw, err := os.ReadFile(filepath.Join(contract, "claude-code.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want Batch
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// MIM-42: the 1-hour cache writes are kept apart, never more than every cache write, and 0 when the line has no split.
func TestParseKeepsTheOneHourCacheWrites(t *testing.T) {
	line := `{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":400,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":300}}}}`
	reply, ok := Parse([]byte(line))
	if !ok || reply.CacheCreation != 400 || reply.CacheCreation1h != 300 {
		t.Errorf("got %+v, %v", reply, ok)
	}
	over := `{"type":"assistant","message":{"id":"m2","model":"claude-opus-5-5","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":99}}}}`
	if reply, _ := Parse([]byte(over)); reply.CacheCreation1h != 10 {
		t.Errorf("1-hour writes above the total: %+v", reply)
	}
	if reply, _ := Parse([]byte(replyLine("m3", 5))); reply.CacheCreation1h != 0 {
		t.Errorf("no split: %+v", reply)
	}
}

// Counts, never words: the JSON of a reply has exactly the contract's fields, and no transcript text reaches it.
func TestAReplyCarriesOnlyTheModelAndTokenCounts(t *testing.T) {
	replies := Replies(lines(t, filepath.Join(contract, "claude-code.transcript.jsonl")))
	raw, err := json.Marshal(replies)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("SECRET")) || bytes.Contains(raw, []byte("/Users")) {
		t.Errorf("content leaked: %s", raw)
	}
	var fields []map[string]any
	_ = json.Unmarshal(raw, &fields)
	want := []string{"at", "cacheCreation", "cacheCreation1h", "cacheRead", "id", "input", "model", "output"}
	for _, f := range fields {
		var keys []string
		for k := range f {
			keys = append(keys, k)
		}
		if len(keys) != len(want) {
			t.Errorf("fields %v, want %v", keys, want)
		}
		for _, k := range want {
			if _, ok := f[k]; !ok {
				t.Errorf("missing %s in %v", k, keys)
			}
		}
	}
	batchType := reflect.TypeOf(Batch{})
	for i := 0; i < batchType.NumField(); i++ {
		if name := batchType.Field(i).Name; name == "Text" || name == "Path" {
			t.Errorf("Batch has a %s field", name)
		}
	}
}

func TestParseSkipsWhatIsNotAModelReply(t *testing.T) {
	for name, line := range map[string]string{
		"a prompt":            `{"type":"user","message":{"id":"m","model":"x","usage":{"input_tokens":1}}}`,
		"no usage":            `{"type":"assistant","message":{"id":"m","model":"claude-opus-4-5"}}`,
		"no id":               `{"type":"assistant","message":{"model":"claude-opus-4-5","usage":{"input_tokens":1}}}`,
		"a synthetic reply":   `{"type":"assistant","message":{"id":"m","model":"<synthetic>","usage":{"input_tokens":0}}}`,
		"a negative count":    `{"type":"assistant","message":{"id":"m","model":"claude-opus-4-5","usage":{"input_tokens":-1}}}`,
		"not JSON":            `SECRET`,
		"a summary":           `{"type":"summary","summary":"SECRET"}`,
		"too long a model id": `{"type":"assistant","message":{"id":"m","model":"` + strings.Repeat("x", 101) + `","usage":{}}}`,
	} {
		if _, ok := Parse([]byte(line)); ok {
			t.Errorf("%s gave a reply", name)
		}
	}
}

// server plays POST /api/usage: statuses lists the answer to each request in turn, then 202.
type server struct {
	mu       sync.Mutex
	statuses []string
	got      []Batch
	http     *httptest.Server
}

func newServer(t *testing.T, statuses ...string) *server {
	s := &server{statuses: statuses}
	s.http = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path != "/api/usage" || r.Header.Get("Authorization") != "Bearer mima_t" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		answer := "202"
		if len(s.statuses) > 0 {
			answer, s.statuses = s.statuses[0], s.statuses[1:]
		}
		var body Batch
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch answer {
		case "usage-off":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"usage-off"}`))
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			s.got = append(s.got, body)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(s.http.Close)
	return s
}

func (s *server) ids() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, b := range s.got {
		for _, r := range b.Replies {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func replyLine(id string, output int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-13T18:00:00.000Z","message":{"id":%q,"model":"claude-opus-4-5-20251101","content":[{"type":"text","text":"SECRET"}],"usage":{"input_tokens":1,"output_tokens":%d,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}`, id, output) + "\n"
}

func write(t *testing.T, path, text string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func track(home, transcript string) {
	project := "acme-api"
	Track(home, []byte(fmt.Sprintf(`{"session_id":"sess-1","transcript_path":%q}`, transcript)), "claude-code", "sess-1", &project)
}

func creds(s *server) credentials.Credentials {
	return credentials.Credentials{API: s.http.URL, Token: "mima_t", MachineID: "m1"}
}

func TestSendPostsNewRepliesOnceAndOnlyThoseAfterTheNote(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "sess-1.jsonl")
	write(t, transcript, replyLine("before-usage-on", 10))
	track(home, transcript)
	write(t, transcript, replyLine("m1", 10)+replyLine("m1", 10)+replyLine("m2", 20))
	s := newServer(t)
	if got := Send(context.Background(), http.DefaultClient, home, creds(s), time.Now()); got != Done {
		t.Fatalf("outcome %v", got)
	}
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"m1", "m2"}) {
		t.Errorf("sent %v", ids)
	}
	if s.got[0].Project == nil || *s.got[0].Project != "acme-api" || s.got[0].Session != "sess-1" || s.got[0].Tool != "claude-code" {
		t.Errorf("batch %+v", s.got[0])
	}
	// Nothing new: nothing sent again.
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	write(t, transcript, replyLine("m3", 30))
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"m1", "m2", "m3"}) {
		t.Errorf("sent %v", ids)
	}
}

func TestSendCountsSubagentsUnderTheParentSession(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	transcript := filepath.Join(dir, "sess-1.jsonl")
	write(t, transcript, "")
	old := filepath.Join(dir, "sess-1", "subagents", "agent-old.jsonl")
	write(t, old, replyLine("sub-before", 1))
	track(home, transcript)
	write(t, old, replyLine("sub-old", 1))
	write(t, filepath.Join(dir, "sess-1", "subagents", "agent-new.jsonl"), replyLine("sub-new", 1))
	write(t, transcript, replyLine("main", 1))
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	ids := s.ids()
	if len(ids) != 3 || ids[0] != "main" {
		t.Errorf("sent %v", ids)
	}
	for _, b := range s.got {
		if b.Session != "sess-1" {
			t.Errorf("subagent sent under %q", b.Session)
		}
	}
}

func TestSendRetriesLaterAndStopsWhenUsageIsOff(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "sess-1.jsonl")
	track(home, transcript)
	write(t, transcript, replyLine("m1", 1))
	s := newServer(t, "500")
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"m1"}) {
		t.Errorf("after a retry, sent %v", ids)
	}

	write(t, transcript, replyLine("m2", 1))
	off := newServer(t, "usage-off")
	if got := Send(context.Background(), http.DefaultClient, home, creds(off), time.Now()); got != Off {
		t.Errorf("outcome %v, want Off", got)
	}
	if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
		t.Errorf("the notes were kept: %v", err)
	}

	track(home, transcript)
	write(t, transcript, replyLine("m3", 1))
	if got := Send(context.Background(), http.DefaultClient, home, creds(newServer(t, "401")), time.Now()); got != Unlinked {
		t.Errorf("outcome %v, want Unlinked", got)
	}
}

// abs is a path made absolute on Windows too, where one needs its drive.
func abs(path string) string {
	if runtime.GOOS == "windows" {
		return "C:" + path
	}
	return path
}

func TestTrackNotesOnlyClaudeCodeWithAnAbsoluteTranscript(t *testing.T) {
	home := t.TempDir()
	Track(home, []byte(`{"transcript_path":"`+abs("/x/c1.jsonl")+`"}`), "cursor", "c1", nil)
	Track(home, []byte(`{"transcript_path":"relative.jsonl"}`), "claude-code", "s1", nil)
	Track(home, []byte(`{}`), "claude-code", "s2", nil)
	Track(home, []byte(`{"transcript_path":"`+abs("/x/s3.jsonl")+`"}`), "claude-code", "", nil)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 0 {
		t.Errorf("noted %v", notes)
	}
	Track(home, []byte(`{"transcript_path":"`+abs("/x/s4.jsonl")+`"}`), "claude-code", "s4", nil)
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 1 {
		t.Errorf("noted %v", notes)
	}
}

func TestANoteIsDroppedOnceItsTranscriptIsQuiet(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "sess-1.jsonl")
	write(t, transcript, "")
	track(home, transcript)
	Send(context.Background(), http.DefaultClient, home, creds(newServer(t)), time.Now().Add(Kept+time.Hour))
	if notes, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(notes) != 0 {
		t.Errorf("kept %v", notes)
	}
}

// Decision 0099: the replies a copy of a terminal session holds from before the copy are not counted for it.
func TestACopiedSessionCountsNothingFromBeforeTheCopy(t *testing.T) {
	home := t.TempDir()
	transcript := filepath.Join(t.TempDir(), "sess-1.jsonl")
	write(t, transcript, "")
	track(home, transcript)
	if err := floor.Set(home, "sess-1", time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// Claude Code writes the whole history into the copy, after its first hook.
	write(t, transcript, replyLine("copied", 10)+strings.Replace(replyLine("new", 20), "18:00:00", "19:00:00", 1))
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	if ids := s.ids(); !reflect.DeepEqual(ids, []string{"new"}) {
		t.Errorf("sent %v", ids)
	}
}

// Usage may be turned on once a driven thread went back: its copy is noted first, then Undo returns to the session that
// has the thread's own id (decision 0116).
func TestAThreadThatLeavesItsCopyIsStillCounted(t *testing.T) {
	home := t.TempDir()
	const thread, copied = "0b9d6c1e-2f4a-4f0e-9a51-7f3c2d1e8a90", "5a4c9d0e-1b2f-4c3d-8e6f-7a8b9c0d1e2f"
	folder := t.TempDir()
	for range 2 {
		for _, own := range []string{copied, thread} {
			path := filepath.Join(folder, own+".jsonl")
			if _, err := os.Stat(path); err != nil {
				write(t, path, replyLine("before-"+own, 1))
			}
			TrackOwn(home, []byte(fmt.Sprintf(`{"transcript_path":%q}`, path)), "claude-code", thread, own, nil)
			write(t, path, replyLine("after-"+own, 1))
		}
	}
	s := newServer(t)
	Send(context.Background(), http.DefaultClient, home, creds(s), time.Now())
	ids := s.ids()
	slices.Sort(ids)
	if got := slices.Compact(ids); !slices.Equal(got, []string{"after-" + thread, "after-" + copied}) {
		t.Errorf("sent %v", got)
	}
	UntrackOwn(home, "claude-code", thread, thread)
	if left, _ := filepath.Glob(filepath.Join(Dir(home), "*.json")); len(left) != 0 {
		t.Errorf("notes left: %v", left)
	}
}
