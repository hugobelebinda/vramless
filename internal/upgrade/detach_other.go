//go:build !windows

package upgrade

import (
	"os/exec"
	"syscall"
)

func quiet(*exec.Cmd) {}

// apart lets the program outlive this one.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
