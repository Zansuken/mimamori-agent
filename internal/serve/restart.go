package serve

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/sandbox"
)

// ErrReplaced is Run's answer when mima's binary was replaced (an update) and no turn runs: the daemon must start again
// on the new one (MIM-91, decision 0074).
var ErrReplaced = errors.New("mima was updated")

const (
	resumeTries = 5
	// resumeGone bounds the wait for the old daemon to end, in looks one second apart.
	resumeGone = 30
)

// Replaced tells, each time it is asked, whether another file than now stands at exe. An update renames the old binary
// aside and puts a new file in its place (update.Swap); between the two, and once the old one is put back, it says no.
// It never opens the file: on Windows that could make the swap itself fail.
func Replaced(exe string) func() bool {
	first, err := os.Stat(exe)
	if err != nil {
		return func() bool { return false }
	}
	return func() bool {
		now, err := os.Stat(exe)
		return err == nil && (!now.ModTime().Equal(first.ModTime()) || now.Size() != first.Size())
	}
}

// Resume starts the service again after its daemon ended for an update, on Windows only: systemd and launchd do it by
// themselves after an exit in error, the Task Scheduler does not. It runs in a process of its own. running says whether
// a daemon holds the lock: the task is asked to run only once the old one is gone, and again if no new one shows up,
// because a request made while the task's last run winds down is ignored.
func (s Service) Resume(ctx context.Context, running func() bool, sleep func(context.Context, time.Duration) bool) error {
	if sandboxed {
		return sandbox.ErrNoService
	}
	for look := 0; running(); look++ {
		if look == resumeGone {
			return errors.New("the old daemon is still running")
		}
		if !sleep(ctx, time.Second) {
			return ctx.Err()
		}
	}
	for range resumeTries {
		s.try(ctx, "schtasks", "/Run", "/TN", taskName)
		if !sleep(ctx, 3*time.Second) {
			return ctx.Err()
		}
		if running() {
			return nil
		}
	}
	return errors.New("the service did not start again")
}
