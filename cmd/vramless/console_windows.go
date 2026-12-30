//go:build windows

package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideConsole closes the console window that Task Scheduler opens for a program
// run at logon: the gateway has a log file, not a terminal. The window is there for
// a moment, and nothing is lost: a program that is the only one attached to a
// console takes it with it when it leaves.
func hideConsole() {
	_, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
}

// hideChild keeps a program this one starts without a console from opening a
// window of its own.
func hideChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// showError shows an error to a person who has no terminal: they started the
// app from the Start menu.
func showError(text string) {
	message, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	title, err := windows.UTF16PtrFromString("Vramless")
	if err != nil {
		return
	}
	_, _ = windows.MessageBox(0, message, title, windows.MB_OK|windows.MB_ICONERROR)
}
