//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// ownConsole keeps the terminal's Ctrl-C away from opencode: the app ends it.
func ownConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
