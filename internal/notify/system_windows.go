//go:build windows

package notify

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// hideWindow keeps cmd from opening a console window. The gateway has given up its
// console, and Windows opens a new one for a console program started without one.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// registerAppID registers an AppUserModelID at key, under HKEY_CURRENT_USER, with
// Vramless's name and the icon at that path. It needs no administrator.
func registerAppID(key, icon string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue("DisplayName", "Vramless"); err != nil {
		return err
	}
	return k.SetStringValue("IconUri", icon)
}
