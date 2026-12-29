package app

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// ownConsole gives opencode a console of its own that nobody sees. Without a
// terminal (the Start menu) Windows would open a window for it and for every
// command of the agent, and in a terminal Ctrl-C would end it before the app does.
func ownConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
