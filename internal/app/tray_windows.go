//go:build windows

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/momoElbn/vramless/internal/app/window"
)

var (
	procRegisterClass      = user32.NewProc("RegisterClassExW")
	procCreateWindow       = user32.NewProc("CreateWindowExW")
	procDefWindowProc      = user32.NewProc("DefWindowProcW")
	procDestroyWindow      = user32.NewProc("DestroyWindow")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procPostMessage        = user32.NewProc("PostMessageW")
	procGetMessage         = user32.NewProc("GetMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessage    = user32.NewProc("DispatchMessageW")
	procRegisterMessage    = user32.NewProc("RegisterWindowMessageW")
	procSetTimer           = user32.NewProc("SetTimer")
	procCreatePopupMenu    = user32.NewProc("CreatePopupMenu")
	procAppendMenu         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu     = user32.NewProc("TrackPopupMenuEx")
	procDestroyMenu        = user32.NewProc("DestroyMenu")
	procDestroyIcon        = user32.NewProc("DestroyIcon")
	procMetricsForDpi      = user32.NewProc("GetSystemMetricsForDpi")
	procSetThreadDpi       = user32.NewProc("SetThreadDpiAwarenessContext")
	procFindWindow         = user32.NewProc("FindWindowW")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procAllowSetForeground = user32.NewProc("AllowSetForegroundWindow")
	procShellNotifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandle    = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	trayWindowProc         = sync.OnceValue(func() uintptr { return windows.NewCallback(trayProc) }) // a process has few callbacks
	trayClass              = sync.OnceValue(registerTrayClass)
	trays                  sync.Map // window handle -> *trayIcon
	trayMade               = sync.OnceValue(func() uint32 {
		name, _ := windows.UTF16PtrFromString("TaskbarCreated")
		id, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(name)))
		return uint32(id)
	})
)

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmCancelMode  = 0x001F
	wmContextMenu = 0x007B
	wmTimer       = 0x0113
	wmTray        = 0x8001 // WM_APP+1: something happened to the icon
	wmTrayText    = 0x8002 // another text
	ninSelect     = 0x0400 // a click, in the icon's fourth version
	ninKeySelect  = 0x0401

	trayOpen = 1 // the menu's items
	trayOff  = 2
)

// notifyIconData is Windows' NOTIFYICONDATAW.
type notifyIconData struct {
	size     uint32
	hwnd     windows.Handle
	id       uint32
	flags    uint32
	callback uint32
	icon     uintptr
	tip      [128]uint16
	state    uint32
	mask     uint32
	info     [256]uint16
	version  uint32
	title    [64]uint16
	infoFlag uint32
	guid     windows.GUID
	balloon  uintptr
}

// trayIcon is one icon. Its thread alone uses it, but for text.
type trayIcon struct {
	hwnd uintptr
	icon uintptr
	menu TrayMenu
	on   bool // the taskbar has it

	mu   sync.Mutex
	text string
}

func registerTrayClass() error {
	type wndClassEx struct {
		size, style         uint32
		proc                uintptr
		clsExtra, wndExtra  int32
		instance            uintptr
		icon, cursor, brush uintptr
		menuName, class     *uint16
		iconSmall           uintptr
	}
	instance, _, _ := procGetModuleHandle.Call(0)
	name, _ := windows.UTF16PtrFromString("VramlessTray")
	c := wndClassEx{proc: trayWindowProc(), instance: instance, class: name}
	c.size = uint32(unsafe.Sizeof(c))
	if ok, _, err := procRegisterClass.Call(uintptr(unsafe.Pointer(&c))); ok == 0 {
		return fmt.Errorf("the tray's window class: %w", err)
	}
	return nil
}

// Tray shows the icon next to the clock until ctx is done.
func (w *Window) Tray(ctx context.Context, m TrayMenu) error {
	runtime.LockOSThread() // a window belongs to its thread
	defer runtime.UnlockOSThread()
	setAppUserModelID()
	darkMenus()
	// In the screen's own dots: or Windows says that the screen isn't scaled, and
	// enlarges the icon and the menu itself, which blurs them.
	const perMonitor = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, -4
	if procSetThreadDpi.Find() == nil {
		was, _, _ := procSetThreadDpi.Call(perMonitor)
		defer func() { _, _, _ = procSetThreadDpi.Call(was) }()
	}
	if err := trayClass(); err != nil {
		return err
	}
	t := &trayIcon{menu: m}
	select {
	case t.text = <-m.Text:
	case <-ctx.Done():
		return nil
	}
	t.icon = createIconFromResourceEx(traySide(), trayIconEdge)
	defer func() { _, _, _ = procDestroyIcon.Call(t.icon) }()

	class, _ := windows.UTF16PtrFromString("VramlessTray")
	title, _ := windows.UTF16PtrFromString("Vramless")
	instance, _, _ := procGetModuleHandle.Call(0)
	// A window that is never shown, and not a message-only one: those don't hear
	// that the taskbar was made again.
	hwnd, _, err := procCreateWindow.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("the tray's window: %w", err)
	}
	t.hwnd = hwnd
	trays.Store(hwnd, t)
	defer trays.Delete(hwnd)
	t.add()
	_, _, _ = procSetTimer.Call(hwnd, 1, 5000, 0) // for a taskbar that isn't there yet

	over := make(chan struct{})
	defer close(over)
	go func() {
		for {
			select {
			case text := <-m.Text:
				t.mu.Lock()
				t.text = text
				t.mu.Unlock()
				_, _, _ = procPostMessage.Call(hwnd, wmTrayText, 0, 0)
			case <-ctx.Done():
				_, _, _ = procPostMessage.Call(hwnd, wmCancelMode, 0, 0) // an open menu
				_, _, _ = procPostMessage.Call(hwnd, wmClose, 0, 0)
				return
			case <-over:
				return
			}
		}
	}()

	var msg struct {
		hwnd    uintptr
		message uint32
		wParam  uintptr
		lParam  uintptr
		time    uint32
		at      point
		private uint32
	}
	for {
		switch r, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0); int32(r) { //nolint:gosec // G115: a BOOL
		case 0:
			if ctx.Err() == nil {
				return errors.New("the tray icon ended")
			}
			return nil
		case -1:
			return fmt.Errorf("the tray icon: %w", err)
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// trayIconEdge is what the icon's picture has around the logo: next to the clock
// it needs all the dots there are.
const trayIconEdge = 14

// traySide is the size of an icon next to the clock: 16 dots, or more on a screen
// that is scaled.
func traySide() int {
	const smallIcon = 49 // SM_CXSMICON
	class, _ := windows.UTF16PtrFromString("Shell_TrayWnd")
	side := uintptr(0)
	if bar, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), 0); bar != 0 && procMetricsForDpi.Find() == nil {
		dpi, _, _ := procGetDpiForWindow.Call(bar)
		side, _, _ = procMetricsForDpi.Call(smallIcon, dpi)
	}
	if side == 0 {
		side, _, _ = procGetSystemMetrics.Call(smallIcon)
	}
	return int(max(side, 16))
}

// trayProc handles the messages of the icons' windows.
func trayProc(hwnd, message, wParam, lParam uintptr) uintptr {
	v, ok := trays.Load(hwnd)
	if !ok { // it is being made
		r, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
		return r
	}
	t := v.(*trayIcon)       //nolint:forcetypeassert // nothing else is stored
	switch uint32(message) { //nolint:gosec // G115: a UINT
	case wmTray:
		switch lParam & 0xFFFF {
		case ninSelect, ninKeySelect:
			t.choose(trayOpen)
		case wmContextMenu:
			t.choose(t.ask(int32(int16(wParam)), int32(int16(wParam>>16)))) //nolint:gosec // G115: two signed halves
		}
	case wmTrayText:
		t.notify(1) // NIM_MODIFY
	case wmTimer:
		if !t.on {
			t.add()
		}
	case trayMade(): // Explorer started again, without the icons
		t.add()
	case wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
	case wmDestroy:
		t.notify(2) // NIM_DELETE
		_, _, _ = procPostQuitMessage.Call(0)
	default:
		r, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
		return r
	}
	return 0
}

func (t *trayIcon) add() {
	if t.on = t.notify(0); t.on { // NIM_ADD
		t.notify(4) // NIM_SETVERSION: clicks as the messages above
	}
}

func (t *trayIcon) notify(what uintptr) bool {
	d := notifyIconData{hwnd: windows.Handle(t.hwnd), id: 1, flags: 1 | 2 | 4 | 0x80, callback: wmTray, icon: t.icon, version: 4} // message, icon, tip, shown
	d.size = uint32(unsafe.Sizeof(d))
	t.mu.Lock()
	tip, _ := windows.UTF16FromString("Vramless: " + t.text)
	t.mu.Unlock()
	copy(d.tip[:len(d.tip)-1], tip)
	ok, _, _ := procShellNotifyIcon.Call(what, uintptr(unsafe.Pointer(&d)))
	return ok != 0
}

// ask shows the menu and returns the item that was chosen, or 0.
func (t *trayIcon) ask(x, y int32) uintptr {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return 0
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()
	const grayed, separator = 0x1, 0x800
	t.mu.Lock()
	text := t.text
	t.mu.Unlock()
	for _, i := range []struct {
		flags, id uintptr
		text      string
	}{{grayed, 0, window.TrayTitle}, {grayed, 0, text}, {separator, 0, ""}, {0, trayOpen, window.TrayOpen}, {0, trayOff, window.TrayOff}} {
		s, _ := windows.UTF16PtrFromString(i.text)
		_, _, _ = procAppendMenu.Call(menu, i.flags, i.id, uintptr(unsafe.Pointer(s)))
	}
	_, _, _ = procSetForegroundWindow.Call(t.hwnd) // or a click elsewhere doesn't close it
	const rightButton, bottom, answer = 0x2, 0x20, 0x100
	chosen, _, _ := procTrackPopupMenu.Call(menu, rightButton|bottom|answer, uintptr(x), uintptr(y), t.hwnd, 0) //nolint:gosec // G115: a place on the screen; the call takes it as it is
	return chosen
}

func (t *trayIcon) choose(what uintptr) {
	switch what {
	case trayOpen:
		// The person clicked here, and the window can be another process's.
		_, _, _ = procAllowSetForeground.Call(0xFFFFFFFF) // ASFW_ANY
		go t.menu.Open()
	case trayOff:
		go t.menu.Off()
	}
}

// DesktopEnv is this program's environment, for one that shows something on the
// screen.
func DesktopEnv(context.Context) []string { return os.Environ() }

// darkMenus makes this process's menus dark, as the app is. Windows has no
// documented way for menus: without this one they are light.
func darkMenus() {
	lib, err := windows.LoadLibraryEx("uxtheme.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return
	}
	const setPreferredAppMode, forceDark = 135, 2
	if proc, err := windows.GetProcAddressByOrdinal(lib, setPreferredAppMode); err == nil {
		_, _, _ = syscall.SyscallN(proc, forceDark)
	}
}
