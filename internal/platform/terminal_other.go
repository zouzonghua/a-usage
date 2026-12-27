//go:build !linux && !darwin

package platform

import "os"

func TerminalSize(*os.File) (int, int) { return 0, 0 }
