package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// revealCommand opens Explorer at a file. Explorer reads its command line in
// its own way, so it is written out; no path has a quotation mark on Windows.
func revealCommand(path string) *exec.Cmd {
	explorer := filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
	cmd := exec.Command(explorer) //nolint:gosec,noctx // G204: Windows' own program, which outlives the request
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + explorer + `" /select,"` + path + `"`}
	return cmd
}
