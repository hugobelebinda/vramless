//go:build windows

package app

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmSetIcon = 0x0080 // WM_SETICON
	iconBig   = 1      // ICON_BIG: the title bar
	iconSmall = 0      // ICON_SMALL: the taskbar and Alt-Tab

	// iconVersion is what CreateIconFromResourceEx expects; it accepts the
	// icon's PNG bytes.
	iconVersion = 0x00030000
)

var (
	user32                     = windows.NewLazySystemDLL("user32.dll")
	procSendMessageW           = user32.NewProc("SendMessageW")
	procCreateIconFromResource = user32.NewProc("CreateIconFromResourceEx")
)

// setWindowIcon puts the app's icon in the title bar and the taskbar.
func setWindowIcon(hwnd windows.Handle) {
	big, small := createIcons()
	if big != 0 {
		_, _, _ = procSendMessageW.Call(uintptr(hwnd), wmSetIcon, iconBig, big)
	}
	if small != 0 {
		_, _, _ = procSendMessageW.Call(uintptr(hwnd), wmSetIcon, iconSmall, small)
	}
	// The window keeps the icons; they are not destroyed.
}

// createIcons makes the title bar icon (32 px) and the taskbar icon
// (16 px) from the embedded PNG.
func createIcons() (big, small uintptr) {
	return createIconFromResourceEx(32), createIconFromResourceEx(16)
}

// createIconFromResourceEx makes one icon of the given size from the
// embedded PNG bytes.
func createIconFromResourceEx(size int) uintptr {
	h, _, _ := procCreateIconFromResource.Call(
		uintptr(unsafe.Pointer(&windowIcon[0])),
		uintptr(len(windowIcon)),
		1,           // an icon, not a cursor
		iconVersion, // 0x00030000
		uintptr(size),
		uintptr(size),
		0, // LR_DEFAULTCOLOR
	)
	return h
}
