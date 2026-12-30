//go:build windows

package app

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

// openWindow shows the window on the calling goroutine and returns when
// the person closes it (nil), or when ctx is done (ctx.Err()).
func (w *Window) openWindow(ctx context.Context, profileDir, url string) error {
	if err := ctx.Err(); err != nil {
		return err // the app is already ending: nothing to show
	}
	// The window and its message loop belong to one OS thread: keep this
	// goroutine locked to its thread for as long as the window lives.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Before the window is made, so the taskbar groups the window under
	// Vramless and not under the program that started the app.
	setAppUserModelID()

	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  profileDir, // the app's own profile, never a browser's
		WindowOptions: webview2.WindowOptions{
			Title:  "Vramless",
			Width:  1440,
			Height: 900,
			Center: true,
		},
		Debug: false, // no context menu, no developer tools
	})
	if wv == nil {
		return fmt.Errorf("app: the window did not open: WebView2 is missing; install it from https://developer.microsoft.com/microsoft-edge/webview2/")
	}

	hwnd := windows.Handle(uintptr(wv.Window()))
	w.hwnd.Store(uintptr(hwnd))
	defer w.hwnd.Store(0)
	setDarkTitleBar(hwnd)
	setWindowIcon(hwnd)

	// The window opens at 1440x900 and never shrinks below 1000x680, on a
	// screen that has the room.
	at, least := freeScreen(hwnd)
	wv.SetSize(int(least.X), int(least.Y), webview2.HintMin)
	_, _, _ = procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(at.Left), uintptr(at.Top), //nolint:gosec // G115: a place on the screen; the call takes it as it is
		uintptr(at.Right-at.Left), uintptr(at.Bottom-at.Top), swpNoZOrder|swpNoActivate) //nolint:gosec // G115: as above
	// Only the app's own page is ever shown: the server's
	// Content-Security-Policy blocks anything else, so no navigation
	// guard is needed.
	wv.Navigate(url)

	// The message loop ends when the person closes the window: closing
	// destroys the window, which ends the loop. A goroutine ends the loop
	// when ctx is done instead. It must not outlive the window, and must
	// never dispatch to a destroyed one: running guards the dispatch.
	closed := make(chan struct{})
	var mu sync.Mutex
	running, endedByCtx := true, false
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			if running {
				endedByCtx = true
				wv.Dispatch(wv.Terminate)
			}
			mu.Unlock()
		case <-closed:
			// The person closed the window: the loop ended by itself.
		}
	}()

	wv.Run() // ends when the window closes, or Terminate posts WM_QUIT

	mu.Lock()
	running = false
	byCtx := endedByCtx
	mu.Unlock()
	close(closed) // the goroutine ends with the window: no leak
	wv.Destroy()

	if byCtx {
		return ctx.Err()
	}
	return nil
}

// Window is the desktop app's window: a native window of its own, drawn by
// WebView2 in this process, never a browser (D41).
type Window struct {
	o    WindowOptions
	hwnd atomic.Uintptr // 0 while there is no window
}

// Open shows the window at url and returns when the person closes it (nil),
// or when ctx is done (ctx.Err()).
func (w *Window) Open(ctx context.Context, url string) error {
	return w.openWindow(ctx, w.o.ProfileDir, url)
}

// Front brings the window to the front.
func (w *Window) Front() {
	hwnd := w.hwnd.Load()
	if hwnd == 0 {
		return
	}
	if small, _, _ := procIsIconic.Call(hwnd); small != 0 {
		_, _, _ = procShowWindow.Call(hwnd, 9) // SW_RESTORE
	}
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}

// PickFolder opens Windows' folder dialog and returns the folder, or "" when
// the person cancelled.
func (w *Window) PickFolder(ctx context.Context) (string, error) { return pickFolder(ctx) }

// Fail does nothing: the command shows Windows' own dialog.
func (w *Window) Fail(string) {}

var (
	procIsIconic            = user32.NewProc("IsIconic")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")

	procSetWindowPos      = user32.NewProc("SetWindowPos")
	procMonitorFromWindow = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo    = user32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow   = user32.NewProc("GetDpiForWindow")

	dwmapi                = windows.NewLazySystemDLL("dwmapi.dll")
	shell32               = windows.NewLazySystemDLL("shell32.dll")
	procDwmSetWindowAttr  = dwmapi.NewProc("DwmSetWindowAttribute")
	procSetAppUserModelID = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
)

const (
	// darkModeAttr asks for the dark title bar
	// (DWMWA_USE_IMMERSIVE_DARK_MODE) and captionAttr the caption colour
	// (DWMWA_CAPTION_COLOR, a COLORREF). Older builds do not have them.
	darkModeAttr = 20
	captionAttr  = 35
)

const (
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
	primary       = 1 // MONITOR_DEFAULTTOPRIMARY
)

type point struct{ X, Y int32 }

// monitorInfo is Windows' MONITORINFO.
type monitorInfo struct {
	size    uint32
	monitor windows.Rect
	work    windows.Rect // without the taskbar
	flags   uint32
}

// freeScreen returns the window's place on its screen, and its least size.
func freeScreen(hwnd windows.Handle) (windows.Rect, point) {
	info := monitorInfo{work: windows.Rect{Right: 1440, Bottom: 900}}
	info.size = uint32(unsafe.Sizeof(info))
	monitor, _, _ := procMonitorFromWindow.Call(uintptr(hwnd), primary)
	_, _, _ = procGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(hwnd))
	return placeWindow(info.work, int32(dpi)) //nolint:gosec // G115: 96 to 480
}

// placeWindow centers a window of 1440x900 in work, as large as fits there. The
// sizes are for a screen of 96 dots an inch: Windows counts in the screen's own.
func placeWindow(work windows.Rect, dpi int32) (at windows.Rect, least point) {
	if dpi == 0 {
		dpi = 96
	}
	wide, high := work.Right-work.Left, work.Bottom-work.Top
	w, h := min(1440*dpi/96, wide), min(900*dpi/96, high)
	at.Left, at.Top = work.Left+(wide-w)/2, work.Top+(high-h)/2
	at.Right, at.Bottom = at.Left+w, at.Top+h
	return at, point{min(1000*dpi/96, wide), min(680*dpi/96, high)}
}

// setAppUserModelID names this process for Windows, so the taskbar shows
// Vramless and not another program. It must run before the window is
// made. A failure is not fatal: the window still opens, grouped under
// whatever Windows knew before.
func setAppUserModelID() {
	id, err := windows.UTF16PtrFromString("Vramless.App")
	if err != nil {
		return
	}
	_, _, _ = procSetAppUserModelID.Call(uintptr(unsafe.Pointer(id)))
}

// setDarkTitleBar makes the title bar dark like the rest of the app:
// attribute 20 asks for dark mode, attribute 35 the caption colour
// (0: black). Failures are ignored: older builds do not have them.
func setDarkTitleBar(hwnd windows.Handle) {
	useDark := int32(1)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), darkModeAttr, uintptr(unsafe.Pointer(&useDark)), 4)
	caption := uint32(0)
	_, _, _ = procDwmSetWindowAttr.Call(uintptr(hwnd), captionAttr, uintptr(unsafe.Pointer(&caption)), 4)
}
