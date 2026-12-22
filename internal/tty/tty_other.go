//go:build !linux && !darwin && !windows

package tty

import "errors"

var errUnsupported = errors.New("no terminal support on this system")

// Open fails: the machine is linked through the browser instead.
func Open() (*Terminal, error) { return nil, errUnsupported }

// Raw is never reached: Open fails.
func (t *Terminal) Raw() (func(), error) { return nil, errUnsupported }

// Flush is never reached: Open fails.
func (t *Terminal) Flush() {}

// Size is never reached: Open fails.
func (t *Terminal) Size() (cols, rows int, err error) { return 0, 0, errUnsupported }
