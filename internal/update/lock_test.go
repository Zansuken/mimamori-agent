package update

import (
	"path/filepath"
	"strings"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestLockAllowsOneUpdateAtATime(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	first, err := TryLock(home, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(home, now.Add(time.Second)); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second lock while the first is held: %v", err)
	}
	first.Release()
	second, err := TryLock(home, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	second.Release()
}

// age makes the lock look as if its holder took it d ago.
func age(t *testing.T, home string, d time.Duration) {
	t.Helper()
	past := time.Now().Add(-d)
	if err := os.Chtimes(LockPath(home), past, past); err != nil {
		t.Fatal(err)
	}
}

func TestLockLeftByADeadProcessIsTakenOverAfterTwoMinutes(t *testing.T) {
	home := t.TempDir()
	if _, err := TryLock(home, time.Now()); err != nil {
		t.Fatal(err)
	}
	age(t, home, LockStale-10*time.Second)
	if _, err := TryLock(home, time.Now()); !errors.Is(err, ErrBusy) {
		t.Fatalf("a fresh lock was taken: %v", err)
	}
	age(t, home, LockStale+time.Second)
	taken, err := TryLock(home, time.Now())
	if err != nil {
		t.Fatalf("a stale lock was kept: %v", err)
	}
	taken.Release()
}

func TestAReleasedLockOfATakenOverHolderLeavesTheNewOnesAlone(t *testing.T) {
	home := t.TempDir()
	old, _ := TryLock(home, time.Now())
	age(t, home, LockStale+time.Second)
	fresh, err := TryLock(home, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	old.Release()
	if _, err := TryLock(home, time.Now()); !errors.Is(err, ErrBusy) {
		t.Fatalf("the old holder's release removed the new lock: %v", err)
	}
	fresh.Release()
}

func TestRunDoesNotSwapWhileAnotherUpdateHoldsTheLock(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Home = t.TempDir()
	held, err := TryLock(f.opts.Home, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), f.opts)
	if !errors.Is(err, ErrBusy) || res.Updated {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
	if len(f.rel.fetched) != 0 {
		t.Fatalf("it fetched while busy: %v", f.rel.fetched)
	}
	held.Release()
	if res, err := Run(context.Background(), f.opts); err != nil || !res.Updated {
		t.Fatalf("after the release: %+v, %v", res, err)
	}
	if _, err := os.Stat(LockPath(f.opts.Home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock stays after a run: %v", err)
	}
}

func TestRunDoesNotSwapAgainWhenAnotherUpdateAlreadyInstalledTheRelease(t *testing.T) {
	// The caller's Current is its process's version: the file may be newer already, swapped by another process.
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Home = t.TempDir()
	if err := os.WriteFile(f.exe, []byte("mima 0.2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), f.opts)
	if err != nil || res.Updated {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if _, err := os.Stat(f.exe + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the same release was swapped in again: %v", err)
	}
}

// A holder that works longer than LockStale keeps its lock: it touches it while it runs.
func TestAHolderThatRunsLongerThanTheStaleDelayKeepsItsLock(t *testing.T) {
	defer func(was time.Duration) { lockRefresh = was }(lockRefresh)
	lockRefresh = 5 * time.Millisecond
	home := t.TempDir()
	held, err := TryLock(home, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// The clock jumped (a laptop that slept), or the work took long: its last touch looks older than LockStale.
	age(t, home, LockStale+time.Minute)
	deadline := time.Now().Add(10 * time.Second)
	for {
		info, err := os.Stat(LockPath(home))
		if err == nil && time.Since(info.ModTime()) < LockStale {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the holder never touched its lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := TryLock(home, time.Now()); !errors.Is(err, ErrBusy) {
		t.Fatalf("a lock whose holder is alive was taken: %v", err)
	}
	held.Release()
	if _, err := os.Stat(LockPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock stays after its release: %v", err)
	}
	// And once released, nothing touches the file again.
	time.Sleep(30 * time.Millisecond)
	if _, err := os.Stat(LockPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a released lock came back: %v", err)
	}
}

// A backup that can't be removed (on Windows, a daemon still runs from it) is found before the download, and said.
func TestRunSaysWhenTheBackupCannotBeRemovedBeforeDownloading(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Home = t.TempDir()
	// A folder with a file in it can't be removed as a file: it stands for a backup that is in use.
	if err := os.MkdirAll(filepath.Join(f.exe+".bak", "held"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), f.opts)
	if !errors.Is(err, ErrBackupInUse) || res.Updated {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	for _, fetched := range f.rel.fetched {
		if strings.Contains(fetched, "/download/") {
			t.Fatalf("it downloaded before finding the backup in use: %v", f.rel.fetched)
		}
	}
	if got := content(t, f.exe); got != "mima 0.1.6" {
		t.Fatalf("exe = %q", got)
	}
}

func TestRunRemovesAnOldBackupBeforeDownloadingAndUpdates(t *testing.T) {
	f := setup(t, "linux", "mima 0.2.0", nil)
	f.opts.Home = t.TempDir()
	if err := os.WriteFile(f.exe+".bak", []byte("mima 0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res, err := Run(context.Background(), f.opts); err != nil || !res.Updated {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if got := content(t, f.exe+".bak"); got != "mima 0.1.6" {
		t.Fatalf("backup = %q", got)
	}
}
