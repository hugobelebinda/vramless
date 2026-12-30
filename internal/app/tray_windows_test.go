//go:build windows

package app

import (
	"context"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestTrayIcon puts the real icon next to the clock for a moment, so it needs a
// desktop.
//
//	VRAMLESS_WINDOW_TEST=1 go test ./internal/app -run TestTrayIcon
func TestTrayIcon(t *testing.T) {
	if os.Getenv("VRAMLESS_WINDOW_TEST") == "" {
		t.Skip("set VRAMLESS_WINDOW_TEST=1 to show the icon")
	}
	ctx, cancel := context.WithCancel(t.Context())
	text, chosen := make(chan string, 1), make(chan string, 4)
	text <- "No computer is connected"
	ran := make(chan error, 1)
	go func() {
		ran <- NewWindow(WindowOptions{}).Tray(ctx, TrayMenu{Text: text, Open: func() { chosen <- "open" }, Off: func() { chosen <- "off" }})
	}()
	var icon *trayIcon
	soon(t, "the icon's window", func() bool {
		trays.Range(func(_, v any) bool { icon, _ = v.(*trayIcon); return false })
		return icon != nil
	})
	send := func(message, wParam, lParam uintptr) {
		if ok, _, err := procPostMessage.Call(icon.hwnd, message, wParam, lParam); ok == 0 {
			t.Fatal(err)
		}
	}
	text <- "laptop is connected"
	send(wmTray, 0, ninSelect|1<<16)
	select {
	case got := <-chosen:
		if got != "open" {
			t.Errorf("a click chose %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a click did nothing")
	}
	icon.mu.Lock()
	if icon.text != "laptop is connected" {
		t.Errorf("it says %q", icon.text)
	}
	icon.mu.Unlock()

	// The menu, chosen from with the keyboard: the last item is Turn off.
	send(wmTray, 200|200<<16, wmContextMenu|1<<16)
	menu, _ := windows.UTF16PtrFromString("#32768")
	soon(t, "the menu", func() bool { return findWindow(menu) != 0 })
	const keyDown, up, enter = 0x0100, 0x26, 0x0D
	send(keyDown, up, 0)
	send(keyDown, enter, 0)
	select {
	case got := <-chosen:
		if got != "off" {
			t.Errorf("the last item is %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Error("the menu did nothing")
	}

	// It goes with the app, also while its menu is open.
	send(wmTray, 200|200<<16, wmContextMenu|1<<16)
	soon(t, "the menu again", func() bool { return findWindow(menu) != 0 })
	cancel()
	select {
	case err := <-ran:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the icon stayed")
	}
	if len(chosen) != 0 {
		t.Errorf("closing chose %q", <-chosen)
	}
}

func findWindow(class *uint16) uintptr {
	h, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
	return h
}
