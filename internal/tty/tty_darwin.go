//go:build darwin

package tty

// macOS's values, the same on amd64 and arm64.
const (
	getAttributes         = 0x40487413 // TIOCGETA
	setAttributes         = 0x80487414 // TIOCSETA
	setAttributesFlushing = 0x80487416 // TIOCSETAF
	getWindowSize         = 0x40087468 // TIOCGWINSZ

	flagICRNL  = 0x100
	flagIXON   = 0x200
	flagECHO   = 0x8
	flagISIG   = 0x80
	flagICANON = 0x100
	flagIEXTEN = 0x400

	indexVMIN  = 16
	indexVTIME = 17
)
