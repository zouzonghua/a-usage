//go:build linux || darwin

package platform

import (
	"os"
	"syscall"
	"unsafe"
)

// TerminalSize returns zero for non-TTY outputs.
func TerminalSize(f *os.File) (rows, cols int) {
	var size struct{ row, col, x, y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	if errno != 0 {
		return 0, 0
	}
	return int(size.row), int(size.col)
}
