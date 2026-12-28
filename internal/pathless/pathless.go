// Package pathless takes the paths out of the errors the system returns, before `mima serve` logs one: an *os.PathError
// names a file, an *os.LinkError two, an *exec.Error a program, a *url.Error an address and a *net.OpError a socket.
// The log says what could not be done and why, never where (MIM-218).
package pathless

import (
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

type bare struct {
	msg string
	err error
}

func (b *bare) Error() string { return b.msg }
func (b *bare) Unwrap() error { return b.err }

// Bare is err without the paths in its message; err itself when it holds none. errors.Is and errors.As still see the
// whole chain.
func Bare(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	out := replace(err, msg)
	if out == msg {
		return err
	}
	return &bare{out, err}
}

// replace swaps the message of each error of the tree that names a path, from the outermost, for its reason.
func replace(err error, msg string) string {
	if err == nil {
		return msg
	}
	if reason, ok := reasonOf(err); ok {
		if full := err.Error(); full != "" {
			msg = strings.ReplaceAll(msg, full, reason)
		}
		return msg
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() error }:
		return replace(wrapped.Unwrap(), msg)
	case interface{ Unwrap() []error }:
		for _, one := range wrapped.Unwrap() {
			msg = replace(one, msg)
		}
	}
	return msg
}

// reasonOf is what an error that names a path says without it.
func reasonOf(err error) (string, bool) {
	var inner error
	prefix := ""
	switch e := err.(type) {
	case *fs.PathError:
		inner, prefix = e.Err, e.Op+": "
	case *os.LinkError:
		inner, prefix = e.Err, e.Op+": "
	case *exec.Error:
		inner, prefix = e.Err, "run: "
	case *url.Error:
		inner, prefix = e.Err, strings.ToLower(e.Op)+": "
	case *net.OpError:
		inner, prefix = e.Err, e.Op+": "
	default:
		return "", false
	}
	if inner == nil {
		return strings.TrimSuffix(prefix, ": "), true
	}
	return prefix + Bare(inner).Error(), true
}
