//go:build darwin || linux

// Command vramless-window draws the desktop app's window on macOS (WKWebView)
// and Linux (WebKitGTK), without CGO. `vramless app` starts it with --pipe and
// tells it what to show (internal/app/window). Opened by itself, as macOS does
// with Vramless.app, it starts `vramless app` and gets the page from it.
//
// It is a program of its own so that the CLI stays static on Linux, and so that
// macOS shows Vramless's name and icon.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// Each system's file has these. All but post belong to the main thread, and
// they are called in this order: start, prepare, then post or loop.
//
//	start() error                   makes the application; no window yet
//	prepare(visible bool)           makes the window, and starts what a page needs (macOS)
//	post(f func())                  runs f on the main thread, from any goroutine
//	loop()                          runs until quit, or until the person closes the window
//	show(url string)                opens the window at url, in front
//	alert(text string)              a dialog with one button; returns when it is closed
//	pickFolder(title string) string the folder dialog; "" when cancelled
//	quit()                          ends loop
//	toFront()                       brings the window to the front
//	setTray(text string)            shows the tray icon, or changes what it says; the menu's choices go to chosen

// tray makes this program the tray icon's (D74), with no window: it is set
// before start.
var tray bool

// chosen tells the app what was clicked. main sets it.
var chosen = func(do string) {}

func init() {
	runtime.LockOSThread() // the window belongs to the main thread
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	tray = len(args) == 1 && args[0] == "--tray"
	if err := start(); err != nil {
		return err
	}
	if tray {
		conn := window.NewConn(os.Stdin, os.Stdout)
		chosen = func(do string) { _ = conn.Send(window.Message{Do: do}) } // it fails when the app has ended, and so does this program
		go follow(conn, "")
		loop()
		return nil
	}
	if len(args) == 1 && args[0] == "--pipe" {
		go follow(window.NewConn(os.Stdin, os.Stdout), "")
		prepare(false)
		loop()
		return nil
	}
	go func() { // macOS checks a new version's program before it runs, which can take a while
		conn, err := launch()
		if err != nil {
			post(func() { alert(err.Error()); quit() })
			return
		}
		follow(conn, "Vramless didn't start. The reason is in ~/.vramless/app.log.")
	}()
	prepare(true)
	loop()
	return nil
}

// follow does what the app says until the app ends. silent is what to say when
// the app ended without a page or a reason.
func follow(conn *window.Conn, silent string) {
	for {
		m, err := conn.Receive()
		if err != nil {
			if silent == "" {
				// The window goes with the app, also when the main thread is too
				// busy with the page to get to what is posted.
				time.AfterFunc(2*time.Second, func() { os.Exit(0) })
			}
			post(func() {
				if silent != "" {
					alert(silent)
				}
				quit()
			})
			return
		}
		switch {
		case m.Open != "":
			silent = ""
			post(func() { show(m.Open) })
		case m.Pick != "":
			post(func() {
				folder := pickFolder(m.Pick)
				_ = conn.Send(window.Message{Folder: &folder}) // the app ended: nobody asks any more
			})
		case m.Front:
			post(toFront)
		case m.Tray != "":
			post(func() { setTray(m.Tray) })
		case m.Error != "":
			silent = ""
			post(func() { alert(m.Error); quit() })
		}
	}
}

// findCLI returns the CLI in the bundle, which a downloaded Vramless.app has
// (packaging/macos), or the one whose path `vramless app` left there.
func findCLI(resources string) (string, error) {
	own := filepath.Join(resources, "bin", "vramless")
	if _, err := os.Stat(own); err == nil {
		return own, nil
	}
	data, err := os.ReadFile(filepath.Join(resources, "cli"))
	if err != nil {
		return "", errors.New("This copy of Vramless is incomplete. Download it again from vramless.com.") //nolint:staticcheck,revive // ST1005: a dialog's text
	}
	return strings.TrimSpace(string(data)), nil
}

// launch starts the CLI.
func launch() (*window.Conn, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find this program: %w", err)
	}
	cli, err := findCLI(filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources"))
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(cli, "app", "--background", "--window-pipe") //nolint:noctx // it lives as long as the window
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("start Vramless: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("start Vramless: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("Vramless isn't at %s any more. Install it again, then run `vramless app` in a terminal once.", cli) //nolint:staticcheck,revive // ST1005: a dialog's text
	}
	return window.NewConn(io.Reader(out), in), nil
}
