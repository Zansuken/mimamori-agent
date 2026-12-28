package update

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

// LockStale is how long an update's lock lasts: past it, a process that died holding it no longer blocks the next one.
// Longer than flush's own bound on an update (45 seconds) and `mima serve`'s (90 seconds).
const LockStale = 2 * time.Minute

// ErrBusy: another update, from flush, `mima serve` or `mima update`, holds the lock (MIM-219, decision 0124).
var ErrBusy = errors.New("another update is running")

// lockRefresh is how often a holder touches its lock while it works: staleness is judged on the last touch, so a holder
// that runs longer than LockStale (a manual `mima update` has no other bound) keeps it, and one that died loses it.
var lockRefresh = 30 * time.Second

// Lock is a process's hold on the swap of mima's file.
type Lock struct {
	path, token string
	stop        chan struct{}
	done        chan struct{}
}

// keepAlive touches the lock's file until Release.
func (l *Lock) keepAlive() {
	defer close(l.done)
	ticker := time.NewTicker(lockRefresh)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case now := <-ticker.C:
			if l.mine() {
				_ = os.Chtimes(l.path, now, now)
			}
		}
	}
}

func (l *Lock) mine() bool {
	raw, err := os.ReadFile(l.path)
	return err == nil && strings.TrimSpace(string(raw)) == l.token
}

// LockPath is where the lock lives: in mima's own folder.
func LockPath(home string) string { return filepath.Join(credentials.Dir(home), "update.lock") }

// TryLock takes the update lock, taking over one left for LockStale. ErrBusy when another process holds it.
func TryLock(home string, now time.Time) (*Lock, error) {
	if err := os.MkdirAll(credentials.Dir(home), 0o700); err != nil {
		return nil, err
	}
	path := LockPath(home)
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	token := hex.EncodeToString(raw)
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := f.WriteString(token)
			_ = f.Close()
			if werr != nil {
				_ = os.Remove(path)
				return nil, werr
			}
			l := &Lock{path: path, token: token, stop: make(chan struct{}), done: make(chan struct{})}
			go l.keepAlive()
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, serr := os.Stat(path)
		if errors.Is(serr, os.ErrNotExist) {
			continue
		}
		if serr != nil {
			return nil, serr
		}
		if now.Sub(info.ModTime()) < LockStale {
			return nil, ErrBusy
		}
		_ = os.Remove(path)
	}
	return nil, ErrBusy
}

// Release gives the lock up, unless another process took it over meanwhile.
func (l *Lock) Release() {
	if l == nil {
		return
	}
	select {
	case <-l.stop:
	default:
		close(l.stop)
	}
	<-l.done
	if l.mine() {
		_ = os.Remove(l.path)
	}
}
