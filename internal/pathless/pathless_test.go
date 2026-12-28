package pathless

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

const secret = "/home/someone/data/links.json"

func TestBareStripsEveryPathCarryingError(t *testing.T) {
	denied := syscall.EACCES
	cases := map[string]error{
		"path":      &fs.PathError{Op: "open", Path: secret, Err: denied},
		"link":      &os.LinkError{Op: "rename", Old: secret + ".tmp", New: secret, Err: denied},
		"exec":      &exec.Error{Name: secret, Err: exec.ErrNotFound},
		"url":       &url.Error{Op: "Get", URL: "file://" + secret, Err: denied},
		"net":       &net.OpError{Op: "listen", Net: "unix", Addr: &net.UnixAddr{Name: secret, Net: "unix"}, Err: denied},
		"wrapped":   fmt.Errorf("saving: %w", &fs.PathError{Op: "open", Path: secret, Err: denied}),
		"joined":    errors.Join(errors.New("first"), &os.LinkError{Op: "rename", Old: secret, New: secret, Err: denied}),
		"url+inner": &url.Error{Op: "Get", URL: "http://x", Err: &fs.PathError{Op: "open", Path: secret, Err: denied}},
	}
	for name, err := range cases {
		got := Bare(err)
		if strings.Contains(got.Error(), "someone") || strings.Contains(got.Error(), "links.json") {
			t.Errorf("%s: a path is left: %q", name, got)
		}
		if got.Error() == "" {
			t.Errorf("%s: no reason left", name)
		}
	}
}

func TestBareKeepsTheReasonAndTheChain(t *testing.T) {
	err := fmt.Errorf("saving: %w", &fs.PathError{Op: "open", Path: secret, Err: syscall.EACCES})
	got := Bare(err)
	if !strings.Contains(got.Error(), "saving: ") || !strings.Contains(got.Error(), syscall.EACCES.Error()) {
		t.Errorf("reason lost: %q", got)
	}
	if !errors.Is(got, syscall.EACCES) {
		t.Error("the chain is cut")
	}
	if Bare(nil) != nil {
		t.Error("nil is not nil")
	}
	plain := errors.New("plain")
	if Bare(plain) != plain {
		t.Error("an error with no path is returned as it is")
	}
}
