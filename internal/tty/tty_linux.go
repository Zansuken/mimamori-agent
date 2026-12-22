//go:build linux

package tty

// The kernel's generic values, the same on amd64 and arm64.
const (
	getAttributes         = 0x5401 // TCGETS
	setAttributes         = 0x5402 // TCSETS
	setAttributesFlushing = 0x5404 // TCSETSF
	getWindowSize         = 0x5413 // TIOCGWINSZ

	flagICRNL  = 0x100
	flagIXON   = 0x400
	flagISIG   = 0x1
	flagICANON = 0x2
	flagECHO   = 0x8
	flagIEXTEN = 0x8000

	indexVTIME = 5
	indexVMIN  = 6
)
