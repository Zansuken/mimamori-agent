//go:build windows

package tty

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	setConsoleMode    = kernel32.NewProc("SetConsoleMode")
	flushConsoleInput = kernel32.NewProc("FlushConsoleInputBuffer")
	screenBufferInfo  = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

const (
	enableProcessedInput       = 0x0001
	enableLineInput            = 0x0002
	enableEchoInput            = 0x0004
	enableVirtualTerminalInput = 0x0200

	enableProcessedOutput   = 0x0001
	enableVirtualTerminal   = 0x0004
	disableNewlineAutoReset = 0x0008
)

// Open opens the console. It fails where there is none.
func Open() (*Terminal, error) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	var mode uint32
	if err := syscall.GetConsoleMode(syscall.Handle(in.Fd()), &mode); err != nil {
		_ = in.Close()
		return nil, err
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	return &Terminal{in: in, out: out}, nil
}

func setMode(handle syscall.Handle, mode uint32) error {
	if ok, _, err := setConsoleMode.Call(uintptr(handle), uintptr(mode)); ok == 0 {
		return err
	}
	return nil
}

// Raw gives each key as it is typed, unechoed, Ctrl+C included, with arrows and colours as escape sequences. It fails
// on a console too old for those: the question is then asked as plain text. The returned function puts it back.
func (t *Terminal) Raw() (func(), error) {
	in, out := syscall.Handle(t.in.Fd()), syscall.Handle(t.out.Fd())
	var inBefore, outBefore uint32
	if err := syscall.GetConsoleMode(in, &inBefore); err != nil {
		return nil, err
	}
	if err := syscall.GetConsoleMode(out, &outBefore); err != nil {
		return nil, err
	}
	raw := inBefore&^(enableProcessedInput|enableLineInput|enableEchoInput) | enableVirtualTerminalInput
	if err := setMode(in, raw); err != nil {
		return nil, err
	}
	if err := setMode(out, outBefore|enableProcessedOutput|enableVirtualTerminal|disableNewlineAutoReset); err != nil {
		_ = setMode(in, inBefore)
		return nil, err
	}
	return func() {
		_ = setMode(out, outBefore)
		_ = setMode(in, inBefore)
	}, nil
}

// Flush throws away what was typed and not read yet.
func (t *Terminal) Flush() {
	_, _, _ = flushConsoleInput.Call(t.in.Fd())
}

type coord struct{ x, y int16 }

type bufferInfo struct {
	size       coord
	cursor     coord
	attributes uint16
	window     struct{ left, top, right, bottom int16 }
	maximum    coord
}

// Size is the window's, in characters.
func (t *Terminal) Size() (cols, rows int, err error) {
	var info bufferInfo
	if ok, _, err := screenBufferInfo.Call(t.out.Fd(), uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, 0, err
	}
	return int(info.window.right-info.window.left) + 1, int(info.window.bottom-info.window.top) + 1, nil
}
