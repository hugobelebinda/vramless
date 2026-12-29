//go:build !windows

package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// testPipe is one end of a pair of pipes.
type testPipe struct {
	r io.Reader
	w io.WriteCloser
}

func (p testPipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p testPipe) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p testPipe) Close() error                { return p.w.Close() }

// pipePair is the app's end (what WindowOptions.Pipe takes) and the
// window's end (the test's): the app's writes the window reads, and the
// window's writes the app reads.
func pipePair() (appEnd, windowEnd io.ReadWriteCloser) {
	ar, aw := io.Pipe() // the window writes, the app reads
	wr, ww := io.Pipe() // the app writes, the window reads
	return testPipe{r: ar, w: ww}, testPipe{r: wr, w: aw}
}

const testURL = "http://127.0.0.1:8080/?key=one-time"

// TestOpenPipeSendsPageAndReturnsWhenWindowEnds: the page goes to the
// window, and Open returns nil when the window ends.
func TestOpenPipeSendsPageAndReturnsWhenWindowEnds(t *testing.T) {
	appEnd, windowEnd := pipePair()
	w := NewWindow(WindowOptions{Pipe: appEnd})

	go func() {
		m, err := window.NewConn(windowEnd, windowEnd).Receive()
		if err != nil {
			t.Errorf("the window got no page: %v", err)
			return
		}
		if m.Open != testURL {
			t.Errorf("the window got %q, want the page", m.Open)
		}
		_ = windowEnd.Close() // the person closes the window: the app sees the end
	}()

	if err := w.Open(context.Background(), testURL); err != nil {
		t.Errorf("Open = %v, want nil", err)
	}
}

// TestOpenPipeCtxDone: when ctx is done, Open ends the conversation and
// returns ctx.Err(); the window side sees the end.
func TestOpenPipeCtxDone(t *testing.T) {
	appEnd, windowEnd := pipePair()
	w := NewWindow(WindowOptions{Pipe: appEnd})
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		if _, err := window.NewConn(windowEnd, windowEnd).Receive(); err != nil {
			t.Errorf("the window got no page: %v", err)
		}
		cancel()
	}()

	if err := w.Open(ctx, testURL); !errors.Is(err, context.Canceled) {
		t.Errorf("Open = %v, want context.Canceled", err)
	}
	// The window side sees the end: the app closed the pipe's write side,
	// so its reads end with io.EOF, which ReadAll reports as no error.
	if _, err := io.ReadAll(windowEnd); err != nil {
		t.Errorf("the window side did not see the end: %v", err)
	}
}

// TestPickFolderPipe: the folder dialog's answer comes back, "" when the
// person cancelled, and an error when the window ends before it answers.
func TestPickFolderPipe(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  func(windowEnd io.ReadWriteCloser)
		want    string
		wantErr bool
	}{
		{
			"folder",
			func(windowEnd io.ReadWriteCloser) {
				folder := "/home/person/projects"
				_ = window.NewConn(windowEnd, windowEnd).Send(window.Message{Folder: &folder})
			},
			"/home/person/projects", false,
		},
		{
			"cancelled",
			func(windowEnd io.ReadWriteCloser) {
				folder := ""
				_ = window.NewConn(windowEnd, windowEnd).Send(window.Message{Folder: &folder})
			},
			"", false,
		},
		{
			"window ends while waiting",
			func(windowEnd io.ReadWriteCloser) { _ = windowEnd.Close() },
			"", true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			appEnd, windowEnd := pipePair()
			w := NewWindow(WindowOptions{Pipe: appEnd})

			go func() {
				c := window.NewConn(windowEnd, windowEnd)
				m, err := c.Receive()
				if err != nil {
					t.Errorf("the window got no pick: %v", err)
					return
				}
				if m.Pick != "Add a project" {
					t.Errorf("the window got %q, want the dialog's title", m.Pick)
				}
				tc.answer(windowEnd)
			}()

			folder, err := w.PickFolder(context.Background())
			if tc.wantErr {
				if err == nil {
					t.Error("PickFolder accepted a window that ended")
				}
				return
			}
			if err != nil {
				t.Errorf("PickFolder: %v", err)
			}
			if folder != tc.want {
				t.Errorf("PickFolder = %q, want %q", folder, tc.want)
			}
		})
	}
}

// TestPickFolderLateAnswer: an answer that arrives after the call gave up
// (ctx done) must not reach the next call.
func TestPickFolderLateAnswer(t *testing.T) {
	appEnd, windowEnd := pipePair()
	w := NewWindow(WindowOptions{Pipe: appEnd})
	c := window.NewConn(windowEnd, windowEnd)

	release := make(chan struct{})
	go func() {
		if _, err := c.Receive(); err != nil { // the first pick
			return
		}
		<-release // the first call gave up; now the answer comes too late
		late := "/late"
		_ = c.Send(window.Message{Folder: &late})
		if _, err := c.Receive(); err != nil { // the second pick
			return
		}
		second := "/second"
		_ = c.Send(window.Message{Folder: &second})
	}()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := w.PickFolder(ctx)
		errCh <- err
	}()
	cancel() // the call gives up while the window has not answered yet
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Errorf("PickFolder = %v, want context.Canceled", err)
	}
	close(release)

	// The late answer was dropped; the next call gets its own answer.
	folder, err := w.PickFolder(context.Background())
	if err != nil || folder != "/second" {
		t.Errorf("PickFolder = %q, %v, want \"/second\"", folder, err)
	}
}

// TestPickFolderNoWindow: with no window open, PickFolder says so.
func TestPickFolderNoWindow(t *testing.T) {
	w := NewWindow(WindowOptions{})
	if _, err := w.PickFolder(context.Background()); err == nil {
		t.Error("PickFolder accepted no window")
	}
}

// TestFailPipe: the error goes to the window as a dialog, and Fail
// returns once the window ended.
func TestFailPipe(t *testing.T) {
	appEnd, windowEnd := pipePair()
	w := NewWindow(WindowOptions{Pipe: appEnd})
	const text = "Vramless didn't start. The reason is in ~/.vramless/app.log."

	got := make(chan string, 1)
	go func() {
		m, err := window.NewConn(windowEnd, windowEnd).Receive()
		if err != nil {
			return
		}
		got <- m.Error
		_ = windowEnd.Close() // the person closes the dialog: the window ends
	}()

	w.Fail(text)
	select {
	case e := <-got:
		if e != text {
			t.Errorf("the window got %q, want the error", e)
		}
	default:
		t.Error("Fail did not send the error to the window")
	}
}

// TestFailNoPipe: without a pipe, Fail does nothing and does not hang.
func TestFailNoPipe(t *testing.T) {
	w := NewWindow(WindowOptions{})
	w.Fail("nothing happens")
}

// windowProgram returns this test binary as the window program: it runs
// in the given helper mode, and the page it is shown goes to the file
// VRAMLESS_HELPER_OUT names.
func windowProgram(t *testing.T, mode string) (program, out string) {
	t.Helper()
	program = helperBinary(t)
	out = filepath.Join(t.TempDir(), "page")
	t.Setenv(helperEnv, mode)
	t.Setenv("VRAMLESS_HELPER_OUT", out)
	return program, out
}

// TestOpenProgramSendsPage: the window program is started with --pipe,
// gets the page, and Open returns nil when it ends.
func TestOpenProgramSendsPage(t *testing.T) {
	program, out := windowProgram(t, "window-once")
	w := NewWindow(WindowOptions{})
	if err := w.openProgram(context.Background(), program, window.Message{Open: testURL}); err != nil {
		t.Fatalf("openProgram = %v, want nil", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the window did not record the page: %v", err)
	}
	if string(data) != testURL {
		t.Errorf("the window was shown %q, want the page", data)
	}
}

// TestOpenProgramStderrError: a window that fails writes its reason on
// stderr; Open's error is that text, for the person.
func TestOpenProgramStderrError(t *testing.T) {
	program, _ := windowProgram(t, "window-fail")
	w := NewWindow(WindowOptions{})
	err := w.openProgram(context.Background(), program, window.Message{Open: testURL})
	if err == nil {
		t.Fatal("openProgram accepted a window that failed")
	}
	if want := "the window could not start: WebKitGTK is missing"; err.Error() != want {
		t.Errorf("openProgram = %v, want %q", err, want)
	}
}

// A helper of the window that is still there, with the window's standard error,
// doesn't keep the app from ending.
func TestOpenProgramHelperStays(t *testing.T) {
	program := filepath.Join(t.TempDir(), "window")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nsleep 20 >/dev/null </dev/null &\n"), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	start := time.Now()
	if err := NewWindow(WindowOptions{}).openProgram(t.Context(), program, window.Message{Open: testURL}); err != nil {
		t.Errorf("openProgram = %v, want nil", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("openProgram took %s: it waited for the helper", d)
	}
}

// TestOpenProgramCtxDone: when ctx is done, the window's stdin closes and
// it ends; Open returns ctx.Err().
func TestOpenProgramCtxDone(t *testing.T) {
	program, _ := windowProgram(t, "window")
	exited := filepath.Join(t.TempDir(), "ended")
	t.Setenv("VRAMLESS_HELPER_EXITED", exited)
	w := NewWindow(WindowOptions{})

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := w.openProgram(ctx, program, window.Message{Open: testURL}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("openProgram = %v, want context.DeadlineExceeded", err)
	}
	// The window saw the end of its stdin and ended.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(exited); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Error("the window did not end when its stdin closed")
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPickFolderProcess: the folder dialog works end to end with the
// window program: the answer comes back, or "" when it was cancelled.
func TestPickFolderProcess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
		want   string
	}{
		{"folder", false, "/picked"},
		{"cancelled", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program, out := windowProgram(t, "window")
			if tc.cancel {
				t.Setenv("VRAMLESS_HELPER_CANCEL", "1")
			}
			w := NewWindow(WindowOptions{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			openErr := make(chan error, 1)
			go func() { openErr <- w.openProgram(ctx, program, window.Message{Open: testURL}) }()

			// Wait until the window has the page.
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(out); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the window never got the page")
				}
				time.Sleep(10 * time.Millisecond)
			}

			folder, err := w.PickFolder(context.Background())
			if err != nil {
				t.Errorf("PickFolder: %v", err)
			}
			if folder != tc.want {
				t.Errorf("PickFolder = %q, want %q", folder, tc.want)
			}
			cancel()
			if err := <-openErr; !errors.Is(err, context.Canceled) {
				t.Errorf("openProgram = %v, want context.Canceled", err)
			}
		})
	}
}
