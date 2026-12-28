package update

import (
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
