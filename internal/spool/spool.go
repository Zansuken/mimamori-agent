// Package spool is the queue between `mima hook` and `mima flush`: ~/.mimamori/spool.
//
// The hook appends one JSON line per event to events.jsonl and returns: it never touches the network (CLAUDE.md,
// rule 2). One sender at a time holds flush.lock, renames events.jsonl to a sending-*.jsonl file so hooks start a new
// one, sends it, and removes it. A sending file left by a sender that stopped is sent by the next one, oldest first.
package spool

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// StaleAfter is how long a lock lasts without a refresh before another sender takes it over.
const StaleAfter = 60 * time.Second

const (
	queueName   = "events.jsonl"
	lockName    = "flush.lock"
	sendingGlob = "sending-*.jsonl"
)

// ErrLockLost means another sender took the lock over: this one must stop.
var ErrLockLost = errors.New("the spool lock was taken over")

// Dir is ~/.mimamori/spool, given the home folder.
func Dir(home string) string { return filepath.Join(home, ".mimamori", "spool") }

// Append adds one event line to the queue, in a single write so that concurrent hooks never interleave.
func Append(dir string, line []byte) error {
	if err := ensureDir(dir); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, queueName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	buf := make([]byte, 0, len(line)+1)
	buf = append(append(buf, line...), '\n')
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Take moves the queue aside for sending, then lists every file waiting to be sent, oldest first. Only the lock's
// holder calls it.
func Take(dir string) ([]string, error) {
	queue := filepath.Join(dir, queueName)
	if info, err := os.Stat(queue); err == nil && info.Size() > 0 {
		if err := os.Rename(queue, nextSendingName(dir)); err != nil {
			return nil, err
		}
	}
	return pending(dir)
}

// ReadFrom returns the complete lines of a file from offset on, and the offset after the last of them. A last line
// without its newline is still being written: it is left for the next read.
func ReadFrom(path string, offset int64) (lines [][]byte, next int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, offset, err
	}
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		return nil, offset, nil
	}
	for _, line := range bytes.Split(data[:end], []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) > 0 {
			lines = append(lines, line)
		}
	}
	return lines, offset + int64(end) + 1, nil
}

// Count is the number of events waiting, queued or being sent.
func Count(dir string) int {
	files, _ := pending(dir)
	files = append(files, filepath.Join(dir, queueName))
	n := 0
	for _, path := range files {
		if data, err := os.ReadFile(path); err == nil {
			n += bytes.Count(data, []byte{'\n'})
		}
	}
	return n
}

// Drop removes every event waiting: the machine was unlinked, nothing in the queue can be sent.
func Drop(dir string) error {
	files, err := pending(dir)
	if err != nil {
		return err
	}
	files = append(files, filepath.Join(dir, queueName))
	for _, path := range files {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Remove deletes a file once it is sent.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Lock is the sender's hold on the spool.
type Lock struct {
	path  string
	token string
}

// Held tells the hook whether a sender is running: the lock exists and was refreshed within StaleAfter.
func Held(dir string, now time.Time) bool {
	info, err := os.Stat(filepath.Join(dir, lockName))
	if err != nil {
		return false
	}
	return now.Sub(info.ModTime()) < StaleAfter
}

// TryLock takes the lock for a sender, taking over one left stale. ok is false when another sender holds it.
func TryLock(dir string, now time.Time) (lock *Lock, ok bool, err error) {
	if err := ensureDir(dir); err != nil {
		return nil, false, err
	}
	path := filepath.Join(dir, lockName)
	for attempt := 0; attempt < 2; attempt++ {
		token := randomToken()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := fmt.Fprintf(f, "%s %d\n", token, os.Getpid())
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(path)
				return nil, false, errors.Join(werr, cerr)
			}
			l := &Lock{path: path, token: token}
			return l, true, l.touch(now)
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, false, err
		}
		if Held(dir, now) {
			return nil, false, nil
		}
		// Stale: its sender stopped without releasing it. Remove it and try once more.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
	}
	return nil, false, nil
}

// Refresh keeps the lock alive. ErrLockLost means another sender took it over.
func (l *Lock) Refresh(now time.Time) error {
	if !l.mine() {
		return ErrLockLost
	}
	return l.touch(now)
}

// Release lets the next hook start a sender. It never removes a lock another sender took over.
func (l *Lock) Release() error {
	if !l.mine() {
		return nil
	}
	return Remove(l.path)
}

func (l *Lock) mine() bool {
	data, err := os.ReadFile(l.path)
	return err == nil && strings.HasPrefix(string(data), l.token+" ")
}

func (l *Lock) touch(now time.Time) error { return os.Chtimes(l.path, now, now) }

func pending(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, sendingGlob))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// nextSendingName sorts after every existing sending file, so batches keep their order.
func nextSendingName(dir string) string {
	n := time.Now().UnixNano()
	files, _ := pending(dir)
	if len(files) > 0 {
		var last int64
		if _, err := fmt.Sscanf(filepath.Base(files[len(files)-1]), "sending-%d.jsonl", &last); err == nil && last >= n {
			n = last + 1
		}
	}
	return filepath.Join(dir, fmt.Sprintf("sending-%020d.jsonl", n))
}

func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func randomToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
