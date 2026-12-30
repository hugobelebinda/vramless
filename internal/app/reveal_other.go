//go:build !windows

package app

import (
	"os/exec"
	"path/filepath"
	"runtime"
)

// revealCommand opens the Finder at a file, or the desktop's file manager at its folder.
func revealCommand(path string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		return exec.Command("/usr/bin/open", "-R", path) //nolint:noctx // macOS's own program, which outlives the request
	}
	return exec.Command("xdg-open", filepath.Dir(path)) //nolint:gosec,noctx // G204: as above
}
