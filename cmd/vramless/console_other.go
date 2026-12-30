//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// hideConsole does nothing here: launchd and systemd don't open a window.
func hideConsole() {}

// hideChild lets a program this one starts finish when the terminal closes or
// gets a Ctrl-C.
func hideChild(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// showError does nothing here: only Windows starts the app without a terminal.
func showError(string) {}
