//go:build !linux

package platform

import "os"

func TerminalSize(*os.File) (int, int) { return 0, 0 }
