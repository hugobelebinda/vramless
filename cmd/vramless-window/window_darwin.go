//go:build darwin

package main

import (
	_ "embed"
	"fmt"
	"os"
	"runtime"
	"structs"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/momoElbn/vramless/internal/app/window"
)

const (
	cocoa  = "/System/Library/Frameworks/Cocoa.framework/Cocoa"
	webkit = "/System/Library/Frameworks/WebKit.framework/WebKit"

	// NSEventModifierFlag bits, for the menu's key equivalents.
	modCommand = 1 << 20
	modOption  = 1 << 19
	modControl = 1 << 18

	titleBar = 32 // its height, at most
)

// NSPoint, NSSize and NSRect as ObjC lays them out: float64 fields, C layout.
type NSPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type NSSize struct {
	_             structs.HostLayout
	Width, Height float64
}

type NSRect struct {
	_      structs.HostLayout
	Origin NSPoint
	Size   NSSize
}

// One window per process, so globals for the native objects are fine.
var (
	app      objc.ID // NSApplication
	delegate objc.ID // alloc'd once and never released, so it outlives the process
	win      objc.ID
	logo     objc.ID // what the window shows until its page is drawn
	view     objc.ID // the WKWebView; 0 until it is made

	shown  bool   // the window is on the screen
	asked  bool   // it should be, once there is a view
	wanted string // the page to open once there is a view
	warmed bool   // a folder dialog was made

	sels map[string]objc.SEL // every selector, registered once in start()

	postMu   sync.Mutex
	postList []func()
)

func start() error {
	if err := load(cocoa); err != nil {
		return err
	}
	registerSelectors()

	app = objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
	policy := 0 // regular: Dock icon and menu bar
	if tray {
		policy = 1 // accessory: neither
	}
	app.Send(sel("setActivationPolicy:"), policy)
	// Dark whatever the system's setting is, the dialogs too.
	app.Send(sel("setAppearance:"), objc.ID(objc.GetClass("NSAppearance")).Send(sel("appearanceNamed:"), nsString("NSAppearanceNameDarkAqua")))

	// The methods below are the process's only native callbacks: purego
	// can make about 2000, so post() reuses vramlessRun: instead of making a
	// callback per post.
	class, err := objc.RegisterClass("VramlessDelegate", objc.GetClass("NSObject"), delegateProtocols(), nil, []objc.MethodDef{
		{Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"), Fn: closeEndsApp},
		{Cmd: sel("applicationDidResignActive:"), Fn: wentAway},
		{Cmd: sel("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: openedAgain},
		{Cmd: sel("vramlessRun:"), Fn: runPosted},
		{Cmd: sel("vramlessOpen:"), Fn: trayOpen},
		{Cmd: sel("vramlessOff:"), Fn: trayOff},
	})
	if err != nil {
		return fmt.Errorf("make the delegate class: %w", err)
	}
	delegate = objc.ID(class).Send(sel("alloc")).Send(sel("init"))
	app.Send(sel("setDelegate:"), delegate)
	buildMenuBar()
	return nil
}

func load(lib string) error {
	if _, err := purego.Dlopen(lib, purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return fmt.Errorf("load %s: %w", lib, err)
	}
	return nil
}

func delegateProtocols() []*objc.Protocol {
	var protocols []*objc.Protocol
	if p := objc.GetProtocol("NSApplicationDelegate"); p != nil {
		protocols = append(protocols, p)
	}
	return protocols
}

func closeEndsApp(_ objc.ID, _ objc.SEL, _ objc.ID) bool { return true }

// openedAgain runs when the person opens Vramless while it runs. The tray icon's
// program counts as Vramless too, so macOS asks it when there is no window.
func openedAgain(_ objc.ID, _ objc.SEL, _ objc.ID, _ bool) bool {
	if tray {
		chosen(window.DoOpen)
		return false
	}
	return true
}

func trayOpen(_ objc.ID, _ objc.SEL, _ objc.ID) { chosen(window.DoOpen) }
func trayOff(_ objc.ID, _ objc.SEL, _ objc.ID)  { chosen(window.DoOff) }

// wentAway runs when the person goes to another app, as signing in to AWS in
// the browser does. The folder dialog is made ready then: it stops the main
// thread for about a second, and in front of the person macOS shows its spinning
// cursor for that. Someone who comes right back gets it the next time.
func wentAway(_ objc.ID, _ objc.SEL, _ objc.ID) {
	if win == 0 || warmed {
		return
	}
	time.AfterFunc(time.Second, func() {
		post(func() {
			if !warmed && !objc.Send[bool](app, sel("isActive")) {
				warmPanel()
			}
		})
	})
}

// sel is a selector registered in start(): RegisterName takes the global ObjC
// lock, so the results are cached instead of registered per call.
func sel(name string) objc.SEL { return sels[name] }

func allocInit(name string) objc.ID {
	return objc.ID(objc.GetClass(name)).Send(sel("alloc")).Send(sel("init"))
}

// nsString makes an NSString for arguments that want an object. Go strings
// passed straight to Send are copied for the call, which is what the char*
// arguments take.
func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(sel("alloc")).Send(sel("initWithUTF8String:"), s)
}

func registerSelectors() {
	names := []string{
		// NSApplication
		"sharedApplication", "setActivationPolicy:", "setDelegate:", "setMainMenu:",
		"setWindowsMenu:", "activateIgnoringOtherApps:", "isActive", "run", "terminate:",
		// NSObject, NSAutoreleasePool
		"alloc", "init", "drain",
		// waking the main thread, and the delegate's own methods
		"performSelectorOnMainThread:withObject:waitUntilDone:",
		"applicationShouldTerminateAfterLastWindowClosed:", "applicationDidResignActive:", "vramlessRun:",
		"applicationShouldHandleReopen:hasVisibleWindows:", "vramlessOpen:", "vramlessOff:",
		// the menu bar's icon
		"systemStatusBar", "statusItemWithLength:", "retain", "button", "setImage:", "setSize:",
		"setToolTip:", "setMenu:", "setTarget:", "dataWithBytes:length:", "initWithData:", "deminiaturize:",
		// NSWindow
		"initWithContentRect:styleMask:backing:defer:", "setReleasedWhenClosed:",
		"setTitle:", "setContentMinSize:", "setAppearance:", "setBackgroundColor:",
		"setTitlebarAppearsTransparent:", "setTabbingMode:", "center",
		"setFrameAutosaveName:", "setContentView:", "makeKeyAndOrderFront:",
		"makeFirstResponder:", "contentView",
		// NSView, NSImageView
		"bounds", "setFrame:", "setAutoresizingMask:", "addSubview:", "setHidden:",
		// NSScreen
		"mainScreen", "visibleFrame",
		// NSAppearance, NSColor
		"appearanceNamed:", "blackColor",
		// NSMenu, NSMenuItem
		"setSubmenu:", "addItem:", "separatorItem", "setAction:",
		"setKeyEquivalent:", "setKeyEquivalentModifierMask:",
		// NSString
		"initWithUTF8String:", "UTF8String",
		// WebKit
		"setWebsiteDataStore:", "nonPersistentDataStore",
		"initWithFrame:configuration:", "setUnderPageBackgroundColor:",
		"setValue:forKey:", "numberWithBool:", "loadRequest:", "loadHTMLString:baseURL:",
		// NSURL, NSURLRequest
		"URLWithString:", "requestWithURL:",
		// NSAlert, NSOpenPanel
		"setMessageText:", "setInformativeText:", "runModal", "openPanel",
		"setCanChooseFiles:", "setCanChooseDirectories:", "setCanCreateDirectories:",
		"setAllowsMultipleSelection:", "setMessage:", "setPrompt:",
		// NSOpenPanel's URL, then NSURL's path
		"URL", "path",
	}
	sels = make(map[string]objc.SEL, len(names))
	for _, name := range names {
		sels[name] = objc.RegisterName(name)
	}
}

type item struct {
	title  string
	action string // Objective-C action; empty means a separator
	key    string // key equivalent; empty means none
	mod    uintptr
}

// The menus the app needs. Items have no target, so their actions go to the
// first responder; without the Edit menu, Cmd+C and friends do nothing in a
// web view.
var menuTable = []struct {
	title   string
	windows bool // this menu becomes the app's Windows menu
	items   []item
}{
	{title: "Vramless", items: []item{
		{"Hide Vramless", "hide:", "h", modCommand},
		{"Hide Others", "hideOtherApplications:", "h", modCommand | modOption},
		{action: ""}, // separator
		{"Show All", "unhideAllApplications:", "", 0},
		{action: ""}, // separator
		{"Quit Vramless", "terminate:", "q", modCommand},
	}},
	{title: "Edit", items: []item{
		{"Undo", "undo:", "z", modCommand},
		{"Redo", "redo:", "Z", modCommand},
		{action: ""}, // separator
		{"Cut", "cut:", "x", modCommand},
		{"Copy", "copy:", "c", modCommand},
		{"Paste", "paste:", "v", modCommand},
		{"Select All", "selectAll:", "a", modCommand},
	}},
	{title: "Window", windows: true, items: []item{
		{"Close", "performClose:", "w", modCommand},
		{"Minimize", "performMiniaturize:", "m", modCommand},
		{"Zoom", "performZoom:", "", 0},
		{"Enter Full Screen", "toggleFullScreen:", "f", modCommand | modControl},
	}},
}

func buildMenuBar() {
	bar := allocInit("NSMenu")
	for _, m := range menuTable {
		sub := allocInit("NSMenu")
		sub.Send(sel("setTitle:"), nsString(m.title))
		entry := allocInit("NSMenuItem")
		entry.Send(sel("setSubmenu:"), sub)
		bar.Send(sel("addItem:"), entry)
		for _, it := range m.items {
			if it.action == "" {
				sub.Send(sel("addItem:"), objc.ID(objc.GetClass("NSMenuItem")).Send(sel("separatorItem")))
				continue
			}
			i := allocInit("NSMenuItem")
			i.Send(sel("setTitle:"), nsString(it.title))
			i.Send(sel("setAction:"), sel(it.action))
			if it.key != "" {
				i.Send(sel("setKeyEquivalent:"), nsString(it.key))
				i.Send(sel("setKeyEquivalentModifierMask:"), it.mod)
			}
			sub.Send(sel("addItem:"), i)
		}
		if m.windows {
			app.Send(sel("setWindowsMenu:"), sub)
		}
	}
	app.Send(sel("setMainMenu:"), bar)
}

// post queues f for the main thread, from any goroutine. The queue is a slice
// guarded by a mutex; the one vramlessRun: callback, made in start(), wakes
// the main thread and runs everything queued.
func post(f func()) {
	runtime.LockOSThread() // the pool below belongs to this thread
	defer runtime.UnlockOSThread()
	pool := allocInit("NSAutoreleasePool")
	postMu.Lock()
	postList = append(postList, f)
	postMu.Unlock()
	delegate.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel("vramlessRun:"), objc.ID(0), false)
	pool.Send(sel("drain"))
}

// runPosted is the delegate's one callback. It runs on the main thread and
// runs everything post() has queued.
func runPosted(_ objc.ID, _ objc.SEL, _ objc.ID) {
	postMu.Lock()
	list := postList
	postList = nil
	postMu.Unlock()
	for _, f := range list {
		f()
	}
}

func loop() {
	app.Send(sel("run"))
}

func quit() {
	app.Send(sel("terminate:"), objc.ID(0)) // exits the process with status 0
	os.Exit(0)                              // a dialog that is still open can refuse to terminate
}

// loading is the page until the app sends its own: the logo on black, where the
// window itself has it already.
//
//go:embed loading.html
var loading string

// prepare has the window made once loop runs, and shows it when its view is ready.
// Starting WebKit stops the main thread, several times and for longer on a computer
// that just started. With the window on the screen the person would get the spinning
// cursor for that, or a full screen that stutters. Before it, the icon in the Dock
// bounces, as it does for every app.
func prepare(visible bool) {
	post(func() {
		asked = asked || visible
		if win == 0 {
			makeWindow()
		}
		go func() {
			if err := load(webkit); err != nil {
				post(func() { alert(err.Error()); quit() })
				return
			}
			post(makeView)
		}()
	})
}

// front puts the window on the screen, or has makeView do it when it is done.
func front() {
	asked = true
	if view == 0 {
		return
	}
	shown = true
	win.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	win.Send(sel("makeFirstResponder:"), view) // what the person types goes to the page
	app.Send(sel("activateIgnoringOtherApps:"), true)
}

func show(url string) {
	if win == 0 { // the app was faster than loop
		makeWindow()
	}
	wanted = url
	openWanted()
	if !shown { // or the person may be in another app by now
		front()
	}
}

// openWanted opens the app's page, once there is one and a view for it.
func openWanted() {
	if wanted == "" || view == 0 {
		return
	}
	// Never log the url: it holds a key.
	request := objc.ID(objc.GetClass("NSURLRequest")).Send(sel("requestWithURL:"),
		objc.ID(objc.GetClass("NSURL")).Send(sel("URLWithString:"), nsString(wanted)))
	wanted = ""
	view.Send(sel("loadRequest:"), request)
	// The page covers the logo, but not while the window grows.
	time.AfterFunc(3*time.Second, func() { post(func() { logo.Send(sel("setHidden:"), true) }) })
}

func toFront() {
	if win == 0 {
		return
	}
	win.Send(sel("deminiaturize:"), objc.ID(0))
	front()
}

var trayMenu, trayText objc.ID // the menu, and the line that says who is connected

func setTray(text string) {
	if trayText != 0 {
		trayText.Send(sel("setTitle:"), nsString(text))
		return
	}
	item := objc.ID(objc.GetClass("NSStatusBar")).Send(sel("systemStatusBar")).Send(sel("statusItemWithLength:"), float64(-1)) // as wide as it needs
	item.Send(sel("retain"))
	button := item.Send(sel("button"))
	button.Send(sel("setImage:"), icon(18))
	button.Send(sel("setToolTip:"), nsString("Vramless"))

	trayMenu = allocInit("NSMenu")
	add := func(title, action string) objc.ID {
		i := allocInit("NSMenuItem")
		i.Send(sel("setTitle:"), nsString(title))
		if action != "" { // without one macOS shows it grey
			i.Send(sel("setAction:"), sel(action))
			i.Send(sel("setTarget:"), delegate)
		}
		trayMenu.Send(sel("addItem:"), i)
		return i
	}
	add(window.TrayTitle, "")
	trayText = add(text, "")
	trayMenu.Send(sel("addItem:"), objc.ID(objc.GetClass("NSMenuItem")).Send(sel("separatorItem")))
	add(window.TrayOpen, "vramlessOpen:")
	add(window.TrayOff, "vramlessOff:")
	item.Send(sel("setMenu:"), trayMenu)
}

func makeWindow() {
	rect := NSRect{Size: NSSize{Width: 1440, Height: 900}}
	// A MacBook's screen can be smaller, less the menu bar and the Dock.
	if screen := objc.ID(objc.GetClass("NSScreen")).Send(sel("mainScreen")); screen != 0 {
		free := objc.Send[NSRect](screen, sel("visibleFrame")).Size
		rect.Size.Width = min(rect.Size.Width, free.Width)
		rect.Size.Height = min(rect.Size.Height, free.Height-titleBar)
	}
	w := objc.ID(objc.GetClass("NSWindow")).Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"),
		rect, 1|2|4|8, 2, false) // titled|closable|miniaturizable|resizable, buffered, no defer
	w.Send(sel("setReleasedWhenClosed:"), false)
	w.Send(sel("setTitle:"), nsString("Vramless"))
	w.Send(sel("setContentMinSize:"), NSSize{Width: 1000, Height: 680})
	black := objc.ID(objc.GetClass("NSColor")).Send(sel("blackColor"))
	w.Send(sel("setBackgroundColor:"), black)
	w.Send(sel("setTitlebarAppearsTransparent:"), true)
	w.Send(sel("setTabbingMode:"), 2) // disallowed: no tabs
	w.Send(sel("center"))
	w.Send(sel("setFrameAutosaveName:"), nsString("Vramless")) // after center: size and place are remembered

	const side = 72 // as in loading.html
	content := w.Send(sel("contentView"))
	size := objc.Send[NSRect](content, sel("bounds")).Size
	logo = allocInit("NSImageView")
	logo.Send(sel("setImage:"), icon(side))
	logo.Send(sel("setFrame:"), NSRect{Origin: NSPoint{X: (size.Width - side) / 2, Y: (size.Height - side) / 2}, Size: NSSize{Width: side, Height: side}})
	logo.Send(sel("setAutoresizingMask:"), 1|4|8|32) // its margins: it stays in the middle
	content.Send(sel("addSubview:"), logo)
	win = w
}

// makeView makes the web view, over the logo, and then shows the window. Its steps
// are posted one by one, so that the app still answers macOS between them.
func makeView() {
	config := allocInit("WKWebViewConfiguration")
	config.Send(sel("setWebsiteDataStore:"), objc.ID(objc.GetClass("WKWebsiteDataStore")).Send(sel("nonPersistentDataStore")))
	post(func() {
		content := win.Send(sel("contentView"))
		v := objc.ID(objc.GetClass("WKWebView")).Send(sel("alloc")).Send(sel("initWithFrame:configuration:"),
			objc.Send[NSRect](content, sel("bounds")), config)
		// Black from the first frame, so the window never flashes white.
		v.Send(sel("setUnderPageBackgroundColor:"), objc.ID(objc.GetClass("NSColor")).Send(sel("blackColor")))
		v.Send(sel("setValue:forKey:"), objc.ID(objc.GetClass("NSNumber")).Send(sel("numberWithBool:"), false), nsString("drawsBackground"))
		v.Send(sel("setAutoresizingMask:"), 2|16) // as wide and as high as the window
		post(func() {
			v.Send(sel("setFrame:"), objc.Send[NSRect](content, sel("bounds")))
			content.Send(sel("addSubview:"), v)
			view = v
			post(func() {
				if wanted == "" {
					v.Send(sel("loadHTMLString:baseURL:"), nsString(loading), objc.ID(0))
				}
				openWanted()
				if asked {
					post(front)
				}
			})
		})
	})
}

// icon is Vramless's logo, that many points high and wide.
func icon(side float64) objc.ID {
	data := objc.ID(objc.GetClass("NSData")).Send(sel("dataWithBytes:length:"), unsafe.Pointer(&window.Icon[0]), uint(len(window.Icon)))
	image := objc.ID(objc.GetClass("NSImage")).Send(sel("alloc")).Send(sel("initWithData:"), data)
	image.Send(sel("setSize:"), NSSize{Width: side, Height: side})
	return image
}

func alert(text string) {
	a := allocInit("NSAlert")
	a.Send(sel("setMessageText:"), nsString("Vramless"))
	a.Send(sel("setInformativeText:"), nsString(text))
	app.Send(sel("activateIgnoringOtherApps:"), true)
	a.Send(sel("runModal"))
}

// warmPanel makes a folder dialog that is never shown. macOS draws the dialog in
// a program of its own, and the first one of a process waits for it to start.
func warmPanel() {
	warmed = true
	objc.ID(objc.GetClass("NSOpenPanel")).Send(sel("openPanel"))
}

func pickFolder(title string) string {
	warmed = true
	panel := objc.ID(objc.GetClass("NSOpenPanel")).Send(sel("openPanel"))
	panel.Send(sel("setCanChooseFiles:"), false)
	panel.Send(sel("setCanChooseDirectories:"), true)
	panel.Send(sel("setCanCreateDirectories:"), true)
	panel.Send(sel("setAllowsMultipleSelection:"), false)
	panel.Send(sel("setMessage:"), nsString(title))
	panel.Send(sel("setPrompt:"), nsString("Add"))
	if objc.Send[int](panel, sel("runModal")) != 1 { // not OK
		return ""
	}
	path := panel.Send(sel("URL")).Send(sel("path"))
	return objc.Send[string](path, sel("UTF8String"))
}
