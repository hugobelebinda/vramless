//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

func init() {
	if mode := os.Getenv("VRAMLESS_PANEL_HELPER"); mode == "open" {
		openHelper()
		os.Exit(0)
	} else if mode != "" {
		panelHelper(mode)
		os.Exit(0)
	}
}

// panelHelper opens the folder dialog twice, cancels it as soon as it is up, and
// prints how long that took.
func panelHelper(mode string) {
	if err := start(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	cancel := func() {
		if panel := app.Send(objc.RegisterName("modalWindow")); panel != 0 {
			panel.Send(objc.RegisterName("cancel:"), objc.ID(0))
		}
	}
	go func() {
		for range time.Tick(10 * time.Millisecond) {
			post(cancel)
		}
	}()
	post(func() {
		if mode == "warm" {
			began := time.Now()
			warmPanel()
			fmt.Printf("warming %v\n", time.Since(began).Round(time.Millisecond))
		}
	})
	time.AfterFunc(3*time.Second, func() {
		post(func() {
			for range 2 {
				began := time.Now()
				folder := pickFolder("Add a project")
				fmt.Printf("dialog %v, folder %q\n", time.Since(began).Round(time.Millisecond), folder)
			}
			os.Exit(0)
		})
	})
	loop()
}

// openHelper opens the window as Vramless.app does: the logo first, and the window
// when the app's page, asked a second later, is in it. It puts it in full screen at
// once, prints how long the main thread was busy at most from the moment the window was
// there, then goes to another app and prints what that made ready.
func openHelper() {
	if err := start(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	began := time.Now()
	time.AfterFunc(time.Second, func() { post(func() { show("about:blank") }) })
	go func() {
		for on := make(chan bool); ; time.Sleep(5 * time.Millisecond) {
			post(func() { on <- shown })
			if <-on {
				break
			}
		}
		fmt.Printf("the window came after %d ms\n", time.Since(began).Milliseconds())
		time.AfterFunc(300*time.Millisecond, func() {
			post(func() { win.Send(objc.RegisterName("toggleFullScreen:"), objc.ID(0)) })
		})
		var longest time.Duration
		for began := time.Now(); time.Since(began) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
			sent, ran := time.Now(), make(chan struct{})
			post(func() { close(ran) })
			<-ran
			longest = max(longest, time.Since(sent))
		}
		post(func() {
			const fullScreen = 1 << 14
			fmt.Printf("full screen %t, page %t\n", objc.Send[uint](win, objc.RegisterName("styleMask"))&fullScreen != 0,
				objc.Send[float64](view, sel("estimatedProgress")) == 1)
			fmt.Printf("busy %d ms, dialog ready %t\n", longest.Milliseconds(), warmed)
			app.Send(objc.RegisterName("hide:"), objc.ID(0)) // the app behind it is the active one now
		})
		time.Sleep(4 * time.Second)
		post(func() {
			fmt.Printf("away, dialog ready %t\n", warmed)
			os.Exit(0)
		})
	}()
	prepare(true)
	loop()
}

// TestOpeningStaysFree: from the moment there is a window its main thread is free,
// or macOS shows its spinning cursor. The folder dialog, which stops it, is made
// once the person is in another app.
func TestOpeningStaysFree(t *testing.T) {
	if os.Getenv("VRAMLESS_WINDOW_TEST") == "" {
		t.Skip("set VRAMLESS_WINDOW_TEST=1 to open a window")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), program)
	cmd.Env = append(os.Environ(), "VRAMLESS_PANEL_HELPER=open")
	cmd.WaitDelay = time.Second // WebKit's helpers may outlive it
	stop := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
	out, err := cmd.CombinedOutput()
	stop.Stop()
	t.Logf("%v\n%s", err, out)
	var busy int
	if i := strings.Index(string(out), "busy "); i < 0 {
		t.Error("it didn't say how long the main thread was busy")
	} else if _, err := fmt.Sscanf(string(out[i:]), "busy %d ms", &busy); err != nil || busy > 500 {
		t.Errorf("the main thread was busy for %d ms after opening, %v", busy, err)
	}
	if !strings.Contains(string(out), "full screen true, page true") {
		t.Error("the window isn't in full screen, or has no page")
	}
	if !strings.Contains(string(out), ", dialog ready false") {
		t.Error("opening the window made a folder dialog")
	}
	if !strings.Contains(string(out), "away, dialog ready true") {
		t.Error("going to another app didn't make the folder dialog ready")
	}
}

// TestFolderDialog opens the real dialog, with and without warmPanel. Its log
// says how long each took.
func TestFolderDialog(t *testing.T) {
	if os.Getenv("VRAMLESS_WINDOW_TEST") == "" {
		t.Skip("set VRAMLESS_WINDOW_TEST=1 to open a dialog")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"cold", "warm"} {
		cmd := exec.CommandContext(t.Context(), program)
		cmd.Env = append(os.Environ(), "VRAMLESS_PANEL_HELPER="+mode)
		cmd.WaitDelay = time.Second
		stop := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
		out, err := cmd.CombinedOutput()
		stop.Stop()
		t.Logf("%s: %v\n%s", mode, err, out)
		if strings.Count(string(out), `folder ""`) != 2 {
			t.Errorf("%s: the dialog didn't open and close twice", mode)
		}
	}
}
