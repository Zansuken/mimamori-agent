package spool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func TestAppendWritesOneLinePerEvent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool")
	for i := range 3 {
		if err := Append(dir, []byte(fmt.Sprintf(`{"id":"evt_%d"}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	files, err := Take(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("Take: %v %v", files, err)
	}
	lines, _, err := ReadFrom(files[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || string(lines[2]) != `{"id":"evt_2"}` {
		t.Errorf("lines = %q", lines)
	}
	info, _ := os.Stat(dir)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("spool folder mode = %o, want 700", info.Mode().Perm())
	}
}

// Hooks run in parallel, one process each: their lines never interleave.
func TestConcurrentAppendsKeepEveryLineWhole(t *testing.T) {
	dir := t.TempDir()
	const writers, each = 8, 200
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				line := fmt.Sprintf(`{"writer":%d,"i":%d,"pad":"%0200d"}`, w, i, 0)
				if err := Append(dir, []byte(line)); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	files, _ := Take(dir)
	lines, _, err := ReadFrom(files[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != writers*each {
		t.Fatalf("got %d lines, want %d", len(lines), writers*each)
	}
	for _, line := range lines {
		var v map[string]any
		if err := json.Unmarshal(line, &v); err != nil {
			t.Fatalf("broken line %q: %v", line, err)
		}
	}
}

func TestTakeKeepsEarlierBatchesFirst(t *testing.T) {
	dir := t.TempDir()
	_ = Append(dir, []byte(`{"n":1}`))
	first, _ := Take(dir)
	_ = Append(dir, []byte(`{"n":2}`))
	files, err := Take(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0] != first[0] {
		t.Fatalf("files = %v, want %s first", files, first[0])
	}
	if Count(dir) != 2 {
		t.Errorf("Count = %d, want 2", Count(dir))
	}
}

// A hook that opened the file just before Take writes into the file being sent: ReadFrom picks the rest up.
func TestReadFromPicksUpALateLine(t *testing.T) {
	dir := t.TempDir()
	_ = Append(dir, []byte(`{"n":1}`))
	files, _ := Take(dir)
	lines, offset, _ := ReadFrom(files[0], 0)
	f, _ := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write([]byte("{\"n\":2}\n{\"n\":3"))
	_ = f.Close()
	more, _, _ := ReadFrom(files[0], offset)
	if len(lines) != 1 || len(more) != 1 || string(more[0]) != `{"n":2}` {
		t.Errorf("first %q, then %q: a half-written last line waits", lines, more)
	}
}

func TestTheLockIsHeldByOneSender(t *testing.T) {
	dir := t.TempDir()
	if Held(dir, t0) {
		t.Fatal("held before anyone took it")
	}
	lock, ok, err := TryLock(dir, t0)
	if err != nil || !ok {
		t.Fatalf("first sender: ok=%v err=%v", ok, err)
	}
	if !Held(dir, t0.Add(30*time.Second)) {
		t.Error("not held while its sender runs")
	}
	if _, ok, _ := TryLock(dir, t0.Add(30*time.Second)); ok {
		t.Error("a second sender took a live lock")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if Held(dir, t0) {
		t.Error("held after release")
	}
}

func TestAStaleLockIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	lock, _, _ := TryLock(dir, t0)
	if err := lock.Refresh(t0.Add(50 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := TryLock(dir, t0.Add(100*time.Second)); ok {
		t.Error("taken 50 seconds after its last refresh")
	}
	if Held(dir, t0.Add(111*time.Second)) {
		t.Error("held 61 seconds after its last refresh")
	}
	if _, ok, err := TryLock(dir, t0.Add(111*time.Second)); err != nil || !ok {
		t.Errorf("stale lock not taken over: ok=%v err=%v", ok, err)
	}
}

func TestDropRemovesEveryQueuedEvent(t *testing.T) {
	dir := t.TempDir()
	_ = Append(dir, []byte(`{"n":1}`))
	_, _ = Take(dir)
	_ = Append(dir, []byte(`{"n":2}`))
	if err := Drop(dir); err != nil {
		t.Fatal(err)
	}
	if Count(dir) != 0 {
		t.Errorf("Count = %d after Drop", Count(dir))
	}
}
