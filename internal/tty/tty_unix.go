//go:build linux || darwin

package tty

import (
	"os"
	"syscall"
	"unsafe"
)

// Open opens the controlling terminal. It fails where there is none, such as in a job with no terminal.
func Open() (*Terminal, error) {
	file, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	t := &Terminal{in: file, out: file}
	// A device that opens but has no terminal attributes is no terminal to ask in.
	if _, err := t.attributes(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return t, nil
}

func ioctl(fd, request uintptr, arg unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

func (t *Terminal) attributes() (syscall.Termios, error) {
	var state syscall.Termios
	err := ioctl(t.in.Fd(), getAttributes, unsafe.Pointer(&state))
	return state, err
}

// Raw gives each key as it is typed, unechoed, Ctrl+C included. The returned function puts the terminal back.
func (t *Terminal) Raw() (func(), error) {
	before, err := t.attributes()
	if err != nil {
		return nil, err
	}
	raw := before
	raw.Iflag &^= flagICRNL | flagIXON
	raw.Lflag &^= flagECHO | flagICANON | flagISIG | flagIEXTEN
	raw.Cc[indexVMIN] = 1
	raw.Cc[indexVTIME] = 0
	if err := ioctl(t.in.Fd(), setAttributes, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	return func() { _ = ioctl(t.in.Fd(), setAttributes, unsafe.Pointer(&before)) }, nil
}

// Flush throws away what was typed and not read yet.
func (t *Terminal) Flush() {
	state, err := t.attributes()
	if err != nil {
		return
	}
	_ = ioctl(t.in.Fd(), setAttributesFlushing, unsafe.Pointer(&state))
}

// Size is the window's, in characters.
func (t *Terminal) Size() (cols, rows int, err error) {
	var size struct{ rows, cols, x, y uint16 }
	if err := ioctl(t.out.Fd(), getWindowSize, unsafe.Pointer(&size)); err != nil {
		return 0, 0, err
	}
	return int(size.cols), int(size.rows), nil
}
