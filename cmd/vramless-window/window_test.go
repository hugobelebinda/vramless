//go:build darwin || linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// asProgram makes this test binary run as vramless-window.
const asProgram = "VRAMLESS_WINDOW_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(asProgram) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// TestWindowShowsAPage opens a real window, so it needs a screen: CI runs it on
// macOS, and on Linux with a virtual one.
//
//	VRAMLESS_WINDOW_TEST=1 go test ./cmd/vramless-window
func TestWindowShowsAPage(t *testing.T) {
	if os.Getenv("VRAMLESS_WINDOW_TEST") == "" {
		t.Skip("set VRAMLESS_WINDOW_TEST=1 to open a window")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// The page says what the interface needs from the engine.
	seen := make(chan string, 1)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "yes", HttpOnly: true, SameSite: http.SameSiteStrictMode}) //nolint:gosec // G124: http on 127.0.0.1, as the app
			fmt.Fprint(w, `<body><script>
				fetch("/seen?secure=" + isSecureContext + "&wide=" + (innerWidth >= 1000) + "&clipboard=" + !!navigator.clipboard)
			</script>`)
		case "/seen":
			cookie, _ := r.Cookie("session")
			seen <- fmt.Sprintf("%s cookie=%t site=%s", r.URL.RawQuery, cookie != nil, r.Header.Get("Sec-Fetch-Site"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer page.Close()

	cmd := exec.CommandContext(t.Context(), program, "--pipe")
	cmd.Env = append(os.Environ(), asProgram+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second // WebKit's helpers have it too, and may outlive the window
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill() }()

	if err := window.NewConn(bytes.NewReader(nil), in).Send(window.Message{Open: page.URL + "/"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seen:
		if want := "secure=true&wide=true&clipboard=true cookie=true site=same-origin"; got != want {
			t.Errorf("the page reports %q, want %q", got, want)
		}
	case err := <-ended:
		t.Fatalf("the window ended by itself: %v\n%s", err, stderr.String())
	case <-time.After(60 * time.Second):
		t.Fatalf("the page was not opened\n%s", stderr.String())
	}

	// The end of the app closes the window.
	_ = in.Close()
	select {
	case err := <-ended:
		if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
			t.Errorf("the window ended with %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Error("the window stayed open after the app ended")
		_ = cmd.Process.Signal(syscall.SIGQUIT) // Go then says what it was doing
		_ = <-ended
		t.Log(stderr.String())
	}
}
