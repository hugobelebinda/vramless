//go:build windows

package app

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

// openWindow shows the window on the calling goroutine and returns when
// the person closes it (nil), or when ctx is done (ctx.Err()).
func openWindow(ctx context.Context, profileDir, url string) error {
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
	setDarkTitleBar(hwnd)
	setWindowIcon(hwnd)

	// The window opens at 1440x900 and never shrinks below 1000x680.
	wv.SetSize(1000, 680, webview2.HintMin)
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
type Window struct{ o WindowOptions }

// Open shows the window at url and returns when the person closes it (nil),
// or when ctx is done (ctx.Err()).
func (w *Window) Open(ctx context.Context, url string) error {
	return openWindow(ctx, w.o.ProfileDir, url)
}

// PickFolder opens Windows' folder dialog and returns the folder, or "" when
// the person cancelled.
func (w *Window) PickFolder(ctx context.Context) (string, error) { return pickFolder(ctx) }

// Fail does nothing: the command shows Windows' own dialog.
func (w *Window) Fail(string) {}

var (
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
