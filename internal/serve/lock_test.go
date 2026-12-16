package serve

import (
	"errors"
	"testing"
)

func TestOneDaemonAtATime(t *testing.T) {
	home := t.TempDir()
	release, err := Lock(home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(home); !errors.Is(err, ErrRunning) {
		t.Fatalf("second lock: %v", err)
	}
	release()
	again, err := Lock(home)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again()
}
