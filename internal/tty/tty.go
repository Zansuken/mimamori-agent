// Package tty is the person's terminal itself, for `mima setup` (MIM-107): /dev/tty, or the Windows console, never the
// standard input, which is the piped install script's.
package tty

import (
	"os"
	"sync"
)

// Terminal is an open terminal: what is written to it shows, and Input gives what is typed.
type Terminal struct {
	in    *os.File
	out   *os.File
	once  sync.Once
	input chan []byte
}

// Write writes to the screen.
func (t *Terminal) Write(p []byte) (int, error) { return t.out.Write(p) }

// Input gives what is typed, as it comes, and is closed when the terminal is. Reading starts at the first call: call it
// after Raw, since a read already waiting keeps the mode it started in.
func (t *Terminal) Input() <-chan []byte {
	t.once.Do(func() {
		t.input = make(chan []byte, 64)
		go func() {
			defer close(t.input)
			buf := make([]byte, 256)
			for {
				n, err := t.in.Read(buf)
				if n > 0 {
					t.input <- append([]byte(nil), buf[:n]...)
				}
				if err != nil {
					return
				}
			}
		}()
	})
	return t.input
}
