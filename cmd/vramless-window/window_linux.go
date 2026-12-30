//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/momoElbn/vramless/internal/app/window"
)

// noWebkit is the one message for a system that lacks GTK or WebKitGTK.
const noWebkit = `the desktop app needs WebKitGTK, which this system doesn't have. Install it, then try again:
  Debian, Ubuntu   sudo apt install libwebkit2gtk-4.1-0
  Fedora           sudo dnf install webkit2gtk4.1
  Arch             sudo pacman -S webkit2gtk-4.1`

const rtldMode = purego.RTLD_NOW | purego.RTLD_GLOBAL

type (
	gValue  [3]uint64  // a GValue is 24 bytes
	gdkRGBA [4]float64 // red, green, blue, alpha
)

// One window per process, so globals for the native objects are fine.
var (
	gtk, webkit, glib, gobject uintptr
	win, view                  uintptr

	idleCB, destroyCB uintptr // made once in start; purego allows ~2000 callbacks per process

	setenv func(name, value string, overwrite int32) int32

	gSetPrgname        func(name string)
	gIdleAdd           func(callback, data uintptr) uint32
	gFree              func(p *byte)
	gObjectSetProperty func(obj uintptr, name string, value *gValue)
	gObjectUnref       func(obj uintptr)
	gValueInit         func(v *gValue, gtype uint64) uintptr
	gValueSetBoolean   func(v *gValue, value int32)
	gSignalConnectData func(instance uintptr, signal string, callback, data, destroyData uintptr, flags int32) uint64

	gtkInitCheck                func(argc, argv uintptr) int32
	gtkMain                     func()
	gtkWindowSetDefaultIconName func(name string)
	gtkSettingsGetDefault       func() uintptr
	gtkWindowNew                func(kind int32) uintptr
	gtkWindowSetTitle           func(w uintptr, title string)
	gtkWindowSetDefaultSize     func(w uintptr, width, height int32)
	gtkWindowSetPosition        func(w uintptr, pos int32)
	gtkWindowPresent            func(w uintptr)
	gtkWindowSetTransientFor    func(w, parent uintptr)
	gtkWindowSetModal           func(w uintptr, modal int32)
	gtkWidgetSetSizeRequest     func(widget uintptr, width, height int32)
	gtkWidgetShowAll            func(widget uintptr)
	gtkWidgetGrabFocus          func(widget uintptr)
	gtkWidgetSetMarginStart     func(widget uintptr, margin int32)
	gtkWidgetSetMarginEnd       func(widget uintptr, margin int32)
	gtkWidgetSetMarginTop       func(widget uintptr, margin int32)
	gtkWidgetSetMarginBottom    func(widget uintptr, margin int32)
	gtkWidgetDestroy            func(widget uintptr)
	gtkContainerAdd             func(box, child uintptr)
	gtkDialogNew                func() uintptr
	gtkDialogAddButton          func(d uintptr, text string, response int32)
	gtkDialogGetContentArea     func(d uintptr) uintptr
	gtkDialogRun                func(d uintptr) int32
	gtkLabelNew                 func(text string) uintptr
	gtkLabelSetLineWrap         func(l uintptr, wrap int32)
	gtkLabelSetMaxWidthChars    func(l uintptr, n int32) uint32
	gtkLabelSetSelectable       func(l uintptr, selectable int32)
	gtkFileChooserNativeNew     func(title string, parent uintptr, action int32, accept, cancel string) uintptr
	gtkNativeDialogRun          func(d uintptr) int32
	gtkFileChooserGetFilename   func(c uintptr) *byte

	webkitWebContextNewEphemeral                  func() uintptr
	webkitWebViewNewWithContext                   func(ctx uintptr) uintptr
	webkitWebViewGetSettings                      func(v uintptr) uintptr
	webkitSettingsSetJavascriptCanAccessClipboard func(s uintptr, enabled int32)
	webkitSettingsSetEnableDeveloperExtras        func(s uintptr, enabled int32)
	webkitWebViewSetBackgroundColor               func(v uintptr, colour *gdkRGBA)
	webkitWebViewLoadURI                          func(v uintptr, uri string)
)

type libFunc struct {
	fp   any
	name string
}

// register fills every function pointer in one table, so the list per library
// stays easy to read. A missing symbol panics here, in start(), before any
// window exists.
func register(handle uintptr, fs []libFunc) {
	for _, f := range fs {
		purego.RegisterLibFunc(f.fp, handle, f.name)
	}
}

func start() error {
	if _, err := os.Stat("/proc/driver/nvidia"); err == nil && os.Getenv("WEBKIT_DISABLE_DMABUF_RENDERER") == "" {
		// NVIDIA's driver can leave WebKitGTK's window blank without this.
		// purego runs without the C library's environment, so set it through libc.
		libc, err := purego.Dlopen("libc.so.6", rtldMode)
		if err != nil {
			return fmt.Errorf("open libc.so.6: %w", err)
		}
		purego.RegisterLibFunc(&setenv, libc, "setenv")
		setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1", 1)
	}

	var err error
	if gtk, err = purego.Dlopen("libgtk-3.so.0", rtldMode); err != nil {
		return errors.New(noWebkit)
	}
	if tray {
		if indicator, err = openIndicator(); err != nil {
			return err
		}
	} else if webkit, err = purego.Dlopen("libwebkit2gtk-4.1.so.0", rtldMode); err != nil {
		if webkit, err = purego.Dlopen("libwebkit2gtk-4.0.so.37", rtldMode); err != nil {
			return errors.New(noWebkit)
		}
	}
	if glib, err = purego.Dlopen("libglib-2.0.so.0", rtldMode); err != nil {
		return fmt.Errorf("open libglib-2.0.so.0: %w", err)
	}
	if gobject, err = purego.Dlopen("libgobject-2.0.so.0", rtldMode); err != nil {
		return fmt.Errorf("open libgobject-2.0.so.0: %w", err)
	}

	register(glib, []libFunc{
		{&gSetPrgname, "g_set_prgname"},
		{&gIdleAdd, "g_idle_add"},
		{&gFree, "g_free"},
	})
	register(gobject, []libFunc{
		{&gObjectSetProperty, "g_object_set_property"},
		{&gObjectUnref, "g_object_unref"},
		{&gValueInit, "g_value_init"},
		{&gValueSetBoolean, "g_value_set_boolean"},
		{&gSignalConnectData, "g_signal_connect_data"},
	})
	register(gtk, []libFunc{
		{&gtkInitCheck, "gtk_init_check"},
		{&gtkMain, "gtk_main"},
		{&gtkWindowSetDefaultIconName, "gtk_window_set_default_icon_name"},
		{&gtkSettingsGetDefault, "gtk_settings_get_default"},
		{&gtkWindowNew, "gtk_window_new"},
		{&gtkWindowSetTitle, "gtk_window_set_title"},
		{&gtkWindowSetDefaultSize, "gtk_window_set_default_size"},
		{&gtkWindowSetPosition, "gtk_window_set_position"},
		{&gtkWindowPresent, "gtk_window_present"},
		{&gtkWindowSetTransientFor, "gtk_window_set_transient_for"},
		{&gtkWindowSetModal, "gtk_window_set_modal"},
		{&gtkWidgetSetSizeRequest, "gtk_widget_set_size_request"},
		{&gtkWidgetShowAll, "gtk_widget_show_all"},
		{&gtkWidgetGrabFocus, "gtk_widget_grab_focus"},
		{&gtkWidgetSetMarginStart, "gtk_widget_set_margin_start"},
		{&gtkWidgetSetMarginEnd, "gtk_widget_set_margin_end"},
		{&gtkWidgetSetMarginTop, "gtk_widget_set_margin_top"},
		{&gtkWidgetSetMarginBottom, "gtk_widget_set_margin_bottom"},
		{&gtkWidgetDestroy, "gtk_widget_destroy"},
		{&gtkContainerAdd, "gtk_container_add"},
		{&gtkDialogNew, "gtk_dialog_new"},
		{&gtkDialogAddButton, "gtk_dialog_add_button"},
		{&gtkDialogGetContentArea, "gtk_dialog_get_content_area"},
		{&gtkDialogRun, "gtk_dialog_run"},
		{&gtkLabelNew, "gtk_label_new"},
		{&gtkLabelSetLineWrap, "gtk_label_set_line_wrap"},
		{&gtkLabelSetMaxWidthChars, "gtk_label_set_max_width_chars"},
		{&gtkLabelSetSelectable, "gtk_label_set_selectable"},
		{&gtkFileChooserNativeNew, "gtk_file_chooser_native_new"},
		{&gtkNativeDialogRun, "gtk_native_dialog_run"},
		{&gtkFileChooserGetFilename, "gtk_file_chooser_get_filename"},
		{&gtkMenuNew, "gtk_menu_new"},
		{&gtkMenuItemNewWithLabel, "gtk_menu_item_new_with_label"},
		{&gtkMenuItemSetLabel, "gtk_menu_item_set_label"},
		{&gtkSeparatorMenuItemNew, "gtk_separator_menu_item_new"},
		{&gtkMenuShellAppend, "gtk_menu_shell_append"},
		{&gtkWidgetSetSensitive, "gtk_widget_set_sensitive"},
	})
	if tray {
		register(indicator, []libFunc{
			{&appIndicatorNew, "app_indicator_new"},
			{&appIndicatorSetStatus, "app_indicator_set_status"},
			{&appIndicatorSetTitle, "app_indicator_set_title"},
			{&appIndicatorSetMenu, "app_indicator_set_menu"},
		})
		trayCB = purego.NewCallback(trayChosen)
	} else {
		registerWebkit()
	}

	gSetPrgname("vramless") // the desktop matches the window to vramless.desktop by this name
	if gtkInitCheck(0, 0) == 0 {
		return errors.New("the desktop app needs a graphical session: no display was found")
	}
	gtkWindowSetDefaultIconName("vramless")

	settings := gtkSettingsGetDefault()
	var yes gValue
	gValueInit(&yes, 5<<2) // G_TYPE_BOOLEAN
	gValueSetBoolean(&yes, 1)
	gObjectSetProperty(settings, "gtk-application-prefer-dark-theme", &yes)

	idleCB = purego.NewCallback(runPosted)
	destroyCB = purego.NewCallback(windowDestroyed)
	return nil
}

func registerWebkit() {
	register(webkit, []libFunc{
		{&webkitWebContextNewEphemeral, "webkit_web_context_new_ephemeral"},
		{&webkitWebViewNewWithContext, "webkit_web_view_new_with_context"},
		{&webkitWebViewGetSettings, "webkit_web_view_get_settings"},
		{&webkitSettingsSetJavascriptCanAccessClipboard, "webkit_settings_set_javascript_can_access_clipboard"},
		{&webkitSettingsSetEnableDeveloperExtras, "webkit_settings_set_enable_developer_extras"},
		{&webkitWebViewSetBackgroundColor, "webkit_web_view_set_background_color"},
		{&webkitWebViewLoadURI, "webkit_web_view_load_uri"},
	})
}

// openIndicator loads the library that puts an icon in a Linux desktop's tray.
func openIndicator() (uintptr, error) {
	for _, name := range []string{"libayatana-appindicator3.so.1", "libappindicator3.so.1"} {
		if lib, err := purego.Dlopen(name, rtldMode); err == nil {
			return lib, nil
		}
	}
	return 0, errors.New("this system has no library for tray icons (libayatana-appindicator3)")
}

var (
	indicator, trayCB, trayIcon, trayText uintptr

	gtkMenuNew              func() uintptr
	gtkMenuItemNewWithLabel func(text string) uintptr
	gtkMenuItemSetLabel     func(item uintptr, text string)
	gtkSeparatorMenuItemNew func() uintptr
	gtkMenuShellAppend      func(menu, item uintptr)
	gtkWidgetSetSensitive   func(widget uintptr, on int32)

	appIndicatorNew       func(id, icon string, category int32) uintptr
	appIndicatorSetStatus func(i uintptr, status int32)
	appIndicatorSetTitle  func(i uintptr, title string)
	appIndicatorSetMenu   func(i, menu uintptr)
)

// The menu's items, as the callback gets them.
const (
	trayOpen = 1
	trayOff  = 2
)

func trayChosen(_, what uintptr) uintptr {
	if what == trayOff {
		chosen(window.DoOff)
	} else {
		chosen(window.DoOpen)
	}
	return 0
}

func setTray(text string) {
	if trayIcon != 0 {
		gtkMenuItemSetLabel(trayText, text)
		return
	}
	menu := gtkMenuNew()
	add := func(title string, what uintptr) uintptr {
		i := gtkMenuItemNewWithLabel(title)
		if what == 0 {
			gtkWidgetSetSensitive(i, 0)
		} else {
			gSignalConnectData(i, "activate", trayCB, what, 0, 0)
		}
		gtkMenuShellAppend(menu, i)
		return i
	}
	add(window.TrayTitle, 0)
	trayText = add(text, 0)
	gtkMenuShellAppend(menu, gtkSeparatorMenuItemNew())
	add(window.TrayOpen, trayOpen)
	add(window.TrayOff, trayOff)
	gtkWidgetShowAll(menu)
	trayIcon = appIndicatorNew("vramless", "vramless", 0) // the icon that the app's desktop entry has
	appIndicatorSetTitle(trayIcon, "Vramless")
	appIndicatorSetMenu(trayIcon, menu)
	appIndicatorSetStatus(trayIcon, 1) // active
}

func toFront() {
	if win != 0 {
		gtkWindowPresent(win)
	}
}

var (
	postMu   sync.Mutex
	postList []func()
)

// post queues f for the main thread. g_idle_add is safe from any thread, and
// the one idle callback made in start() runs everything queued, so no new
// native callback is made per post.
func post(f func()) {
	postMu.Lock()
	postList = append(postList, f)
	postMu.Unlock()
	gIdleAdd(idleCB, 0)
}

func runPosted(uintptr) uintptr {
	postMu.Lock()
	list := postList
	postList = nil
	postMu.Unlock()
	for _, f := range list {
		f()
	}
	return 0 // G_SOURCE_REMOVE: run once
}

func prepare(bool) {}

func loop() {
	gtkMain()
}

func windowDestroyed(uintptr, uintptr) uintptr {
	quit()
	return 0
}

// quit ends the program and not the loop: a dialog that is still open runs a
// loop of its own, which would hold this one.
func quit() { os.Exit(0) }

func show(url string) {
	if win != 0 {
		webkitWebViewLoadURI(view, url)
		gtkWindowPresent(win)
		return
	}
	win = gtkWindowNew(0)
	gtkWindowSetTitle(win, "Vramless")
	gtkWindowSetDefaultSize(win, 1440, 900)
	gtkWidgetSetSizeRequest(win, 1000, 680)
	gtkWindowSetPosition(win, 1) // centre

	ctx := webkitWebContextNewEphemeral()
	view = webkitWebViewNewWithContext(ctx)
	settings := webkitWebViewGetSettings(view)
	webkitSettingsSetJavascriptCanAccessClipboard(settings, 1)
	webkitSettingsSetEnableDeveloperExtras(settings, 0)
	webkitWebViewSetBackgroundColor(view, &gdkRGBA{0, 0, 0, 1}) // black, not white, before the page is drawn
	gtkContainerAdd(win, view)
	gSignalConnectData(win, "destroy", destroyCB, 0, 0, 0)
	webkitWebViewLoadURI(view, url)
	gtkWidgetShowAll(win)
	gtkWidgetGrabFocus(view)
	gtkWindowPresent(win)
}

func alert(text string) {
	d := gtkDialogNew()
	gtkWindowSetTitle(d, "Vramless")
	gtkWindowSetPosition(d, 1) // centre
	if win != 0 {
		gtkWindowSetTransientFor(d, win)
		gtkWindowSetModal(d, 1)
	}
	gtkDialogAddButton(d, "OK", -5)
	label := gtkLabelNew(text)
	gtkLabelSetLineWrap(label, 1)
	gtkLabelSetMaxWidthChars(label, 60)
	gtkLabelSetSelectable(label, 1)
	gtkWidgetSetMarginStart(label, 20)
	gtkWidgetSetMarginEnd(label, 20)
	gtkWidgetSetMarginTop(label, 20)
	gtkWidgetSetMarginBottom(label, 20)
	gtkContainerAdd(gtkDialogGetContentArea(d), label)
	gtkWidgetShowAll(d)
	gtkDialogRun(d)
	gtkWidgetDestroy(d)
}

func pickFolder(title string) string {
	d := gtkFileChooserNativeNew(title, win, 2, "Add", "Cancel") // 2: choose a folder
	out := ""
	if gtkNativeDialogRun(d) == -3 { // GTK_RESPONSE_ACCEPT
		if p := gtkFileChooserGetFilename(d); p != nil {
			out = cString(p)
			gFree(p)
		}
	}
	gObjectUnref(d)
	return out
}

// cString reads a NUL-terminated C string, one byte at a time. unsafe.Add
// steps over the pointer instead of doing uintptr arithmetic, so go vet
// sees no unsafe.Pointer built from a bare number.
func cString(p *byte) string {
	b := make([]byte, 0, 64)
	for {
		c := *p
		if c == 0 {
			return string(b)
		}
		b = append(b, c)
		p = (*byte)(unsafe.Add(unsafe.Pointer(p), 1))
	}
}
