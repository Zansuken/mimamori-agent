package serve

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/sandbox"
)

// A sandbox build (MIM-233, decision 0128) runs in a throwaway home, but `systemctl --user`, launchd and the Task
// Scheduler are the person's own: it never reaches them, whatever it is asked.

func inSandbox(t *testing.T) {
	t.Helper()
	before := sandboxed
	sandboxed = true
	t.Cleanup(func() { sandboxed = before })
}

func TestASandboxBuildNeverEnablesTheService(t *testing.T) {
	inSandbox(t)
	server, auths := runnerServer(t, http.StatusCreated, `{"token":"mimr_secret"}`)
	for _, goos := range []string{"linux", "darwin", "windows"} {
		r := &ran{}
		opts, _ := enableOptions(t, server.URL, r)
		opts.Service.GOOS = goos
		if err := Enable(context.Background(), opts); !errors.Is(err, sandbox.ErrNoService) {
			t.Fatalf("%s: enable answered %v", goos, err)
		}
		if err := Disable(context.Background(), opts); !errors.Is(err, sandbox.ErrNoService) {
			t.Fatalf("%s: disable answered %v", goos, err)
		}
		if len(r.calls) > 0 {
			t.Fatalf("%s: the service manager was called: %v", goos, r.calls)
		}
		if opts.Service.Installed() {
			t.Fatalf("%s: a service definition was written", goos)
		}
		// Not even a new runner token: the one the sandbox wrote stays the machine's.
		if creds, _ := credentials.Load(opts.Home); creds.RunnerToken != "" {
			t.Fatalf("%s: a runner token was asked for", goos)
		}
	}
	if len(*auths) > 0 {
		t.Fatalf("the server was asked for a runner token %d times", len(*auths))
	}
}

func TestASandboxBuildNeverCallsTheServiceManager(t *testing.T) {
	inSandbox(t)
	for _, goos := range []string{"linux", "darwin", "windows"} {
		r := &ran{}
		s := service(t, goos, r, nil)
		if err := s.Install(context.Background()); !errors.Is(err, sandbox.ErrNoService) {
			t.Fatalf("%s: install answered %v", goos, err)
		}
		// Even a definition left there by hand is not acted on.
		if path := s.Path(); path != "" {
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, []byte("x"), 0o600)
		}
		if err := s.Uninstall(context.Background()); !errors.Is(err, sandbox.ErrNoService) {
			t.Fatalf("%s: uninstall answered %v", goos, err)
		}
		err := s.Resume(context.Background(), func() bool { return false }, func(context.Context, time.Duration) bool { return true })
		if !errors.Is(err, sandbox.ErrNoService) {
			t.Fatalf("%s: resume answered %v", goos, err)
		}
		if len(r.calls) > 0 {
			t.Fatalf("%s: the service manager was called: %v", goos, r.calls)
		}
	}
}

func TestOnlyASandboxBuildIsSandboxed(t *testing.T) {
	if sandboxed != sandbox.On {
		t.Fatalf("sandboxed is %v in a build where sandbox.On is %v", sandboxed, sandbox.On)
	}
}
