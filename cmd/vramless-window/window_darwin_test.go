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
	if mode := os.Getenv("VRAMLESS_PANEL_HELPER"); mode != "" {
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
