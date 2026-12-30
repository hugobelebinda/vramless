package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"testing"

	"github.com/momoElbn/vramless/internal/app/window"
)

// helperEnv names what this test binary does when it runs as a helper
// process, the standard pattern for a test that must start a real process:
// a fake opencode for the tests that start one.
const helperEnv = "VRAMLESS_APP_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		helperMain(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// helperMain is the fake opencode and the fake window. "serve" writes the
// password it was started with to VRAMLESS_HELPER_OUT, prints a URL on
// 127.0.0.1 like opencode does, and ends when its stdin closes, marking
// that in VRAMLESS_HELPER_EXITED. "exit" dies at once with lines on
// stderr. The "window" modes are vramless-window's stand-in for the tests
// that start one (window_pipe_test.go).
func helperMain(mode string) {
	switch mode {
	case "serve":
		pass := os.Getenv("OPENCODE_SERVER_PASSWORD")
		if out := os.Getenv("VRAMLESS_HELPER_OUT"); out != "" {
			if err := os.WriteFile(out, []byte(pass), 0o600); err != nil { //nolint:gosec // G703: a path of the test that started it
				fmt.Fprintln(os.Stderr, "helper:", err)
				os.Exit(1)
			}
		}
		ln, err := new(net.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(os.Stderr, "helper:", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stdout, `{"url":"http://%s"}`+"\n", ln.Addr().String())
		go func() { _ = http.Serve(ln, http.NotFoundHandler()) }() //nolint:gosec // G114: the test's own process, which ends soon
		// opencode exits when its stdin closes.
		_, _ = io.Copy(io.Discard, os.Stdin)
		if f := os.Getenv("VRAMLESS_HELPER_EXITED"); f != "" {
			_ = os.WriteFile(f, []byte("exited"), 0o600) //nolint:gosec // G703: as above
		}
		_ = ln.Close()
	case "exit":
		fmt.Fprintln(os.Stderr, "boom line 1")
		fmt.Fprintln(os.Stderr, "boom line 2")
		os.Exit(3)
	case "window":
		windowHelper(false)
	case "window-once":
		windowHelper(true)
	case "window-fail":
		fmt.Fprintln(os.Stderr, "the window could not start: WebKitGTK is missing")
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "helper: unknown mode", mode)
		os.Exit(2)
	}
}

// windowHelper is the fake window: it answers the app's page and folder
// dialog, and ends when its stdin ends (the app closed the window). Once
// makes it end at once after its first message, so Open sees the window
// close. The page it was shown goes to VRAMLESS_HELPER_OUT; picking
// answers "/picked", or "" with VRAMLESS_HELPER_CANCEL set.
func windowHelper(once bool) {
	conn := window.NewConn(os.Stdin, os.Stdout)
	for {
		m, err := conn.Receive()
		if err != nil {
			if f := os.Getenv("VRAMLESS_HELPER_EXITED"); f != "" {
				_ = os.WriteFile(f, []byte("ended"), 0o600) //nolint:gosec // G703: a path of the test that started it
			}
			return
		}
		switch {
		case m.Open != "":
			if out := os.Getenv("VRAMLESS_HELPER_OUT"); out != "" {
				_ = os.WriteFile(out, []byte(m.Open), 0o600) //nolint:gosec // G703: as above
			}
		case m.Pick != "":
			folder := "/picked"
			if os.Getenv("VRAMLESS_HELPER_CANCEL") != "" {
				folder = ""
			}
			_ = conn.Send(window.Message{Folder: &folder})
		}
		if once {
			return
		}
	}
}
