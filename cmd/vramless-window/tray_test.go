//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// clickTray makes this program choose both items of its own menu, a moment after
// it is there: clickItem is each system's.
const clickTray = "VRAMLESS_TRAY_HELPER"

func init() {
	if os.Getenv(clickTray) != "" {
		go func() {
			time.Sleep(4 * time.Second)
			post(func() { clickItem(window.TrayOpen) })
			post(func() { clickItem(window.TrayOff) })
		}()
	}
}

// TestTray shows the real icon, says who is connected twice, and chooses from
// its menu.
func TestTray(t *testing.T) {
	if os.Getenv("VRAMLESS_WINDOW_TEST") == "" {
		t.Skip("set VRAMLESS_WINDOW_TEST=1 to show the icon")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), program, "--tray")
	cmd.Env = append(os.Environ(), asProgram+"=1", clickTray+"=1")
	var said strings.Builder
	cmd.Stderr = &said
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	conn := window.NewConn(out, in)
	for _, text := range []string{"No computer is connected", "laptop is connected"} {
		if err := conn.Send(window.Message{Tray: text}); err != nil {
			t.Fatal(err)
		}
	}
	if shot := os.Getenv("VRAMLESS_TRAY_SHOT"); shot != "" && runtime.GOOS == "darwin" {
		time.Sleep(2 * time.Second)
		if out, err := exec.CommandContext(t.Context(), "screencapture", "-x", shot).CombinedOutput(); err != nil { //nolint:gosec // G702: the path CI gives
			t.Logf("no picture: %v %s", err, out)
		}
	}
	for _, want := range []string{window.DoOpen, window.DoOff} {
		m, err := conn.Receive()
		if err != nil || m.Do != want {
			t.Fatalf("it said %+v %v, want %q\n%s", m, err, want, said.String())
		}
	}
	_ = in.Close() // the app ended
	if err := cmd.Wait(); err != nil {
		t.Errorf("the icon's end: %v\n%s", err, said.String())
	}
}
