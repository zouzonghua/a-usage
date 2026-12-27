package platform

import (
	"path/filepath"
	"runtime"
)

// ApplicationSupportRoot preserves the existing OS-specific data locations.
// macOS's native frontend and Linux's CLI both use UUID profile directories.
func ApplicationSupportRoot(home, xdgDataHome string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "CodexUsage")
	}
	if !filepath.IsAbs(xdgDataHome) {
		xdgDataHome = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(xdgDataHome, "CodexUsage")
}
