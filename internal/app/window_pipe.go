//go:build !windows

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// Window is the desktop app's window: a native window of its own, never a
// browser (D41). A program draws it, vramless-window (D43).
type Window struct {
	o    WindowOptions
	mu   sync.Mutex
	talk *conversation // nil until there is a window
}

type conversation struct {
	conn *window.Conn
	done chan struct{} // closed when the window ends

	picking sync.Mutex // one folder dialog at a time
	mu      sync.Mutex
	answer  chan string // where the next folder goes
	late    int         // the answers nobody waits for any more
}

func (w *Window) begin(r io.Reader, wr io.Writer) *conversation {
	c := &conversation{conn: window.NewConn(r, wr), done: make(chan struct{})}
	w.mu.Lock()
	w.talk = c
	w.mu.Unlock()
	go c.receive()
	return c
}

// current is the conversation, begun over Pipe when the window started the
// app; nil when there is no window.
func (w *Window) current() *conversation {
	w.mu.Lock()
	c := w.talk
	w.mu.Unlock()
	if c == nil && w.o.Pipe != nil {
		c = w.begin(w.o.Pipe, w.o.Pipe)
	}
	return c
}

// receive hands out the folders until the window ends.
func (c *conversation) receive() {
	defer close(c.done)
	for {
		m, err := c.conn.Receive()
		if err != nil {
			return
		}
		if m.Folder == nil {
			continue
		}
		c.mu.Lock()
		switch {
		case c.late > 0:
			c.late--
		case c.answer != nil:
			c.answer <- *m.Folder // it has room for one
			c.answer = nil
		}
		c.mu.Unlock()
	}
}

// Open shows the window at url and returns when the person closes it (nil),
// or when ctx is done (ctx.Err()).
func (w *Window) Open(ctx context.Context, url string) error {
	if w.o.Pipe == nil {
		program, err := w.prepare()
		if err != nil {
			return err
		}
		return w.openProgram(ctx, program, window.Message{Open: url})
	}
	c := w.current()
	if err := c.conn.Send(window.Message{Open: url}); err != nil {
		return err
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		_ = w.o.Pipe.Close()
		return ctx.Err()
	}
}

// openProgram starts vramless-window, tells it what to show, and waits for its
// end.
func (w *Window) openProgram(ctx context.Context, program string, m window.Message) error {
	cmd := exec.Command(program, "--pipe") //nolint:noctx // ctx ends it gently below
	in, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("start the window: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("start the window: %w", err)
	}
	var said tail
	cmd.Stderr = &said
	// WebKit's helper programs have the same standard error, and can outlive the
	// window for a moment: its own end is what counts.
	cmd.WaitDelay = time.Second
	// A Ctrl-C in the terminal is for the app, which then ends the window.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the window: %w", err)
	}
	c := w.begin(out, in)
	_ = c.conn.Send(m) // it fails when the program has ended, and its end says why

	select {
	case <-c.done:
	case <-ctx.Done():
		_ = in.Close() // tells the window to end
		kill := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		defer kill.Stop()
		<-c.done
	}
	if err = cmd.Wait(); errors.Is(err, exec.ErrWaitDelay) {
		err = nil // the window ended well, and a helper is still there
	}
	switch text := strings.TrimSpace(said.String()); {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == nil:
		return nil
	case text != "":
		return errors.New(text) // written for the person: which package is missing
	default:
		return fmt.Errorf("the window ended: %w", err)
	}
}

// tail keeps the last 4 KB of what is written to it.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	t.data = t.data[max(0, len(t.data)-4096):]
	return len(p), nil
}

func (t *tail) String() string { return string(t.data) }

// PickFolder opens the folder dialog over the window and returns the folder,
// or "" when the person cancelled.
func (w *Window) PickFolder(ctx context.Context) (string, error) {
	c := w.current()
	if c == nil {
		return "", errors.New("the window isn't open")
	}
	c.picking.Lock()
	defer c.picking.Unlock()
	answer := make(chan string, 1)
	c.mu.Lock()
	c.answer = answer
	c.mu.Unlock()
	if err := c.conn.Send(window.Message{Pick: "Add a project"}); err != nil {
		return "", err
	}
	select {
	case folder := <-answer:
		return folder, nil
	case <-c.done:
		return "", errors.New("the window ended before a folder was chosen")
	case <-ctx.Done():
		c.mu.Lock()
		if c.answer != nil { // the dialog is still open: its answer is for nobody
			c.answer = nil
			c.late++
		}
		c.mu.Unlock()
		return "", ctx.Err()
	}
}

// Fail shows text in a dialog and returns once the person has closed it. The
// person who opened the app without a terminal has no other place to read it.
func (w *Window) Fail(text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if w.o.Pipe == nil {
		if w.o.Program != "" {
			_ = w.openProgram(ctx, w.o.Program, window.Message{Error: text}) // the log has the error too
		}
		return
	}
	c := w.current()
	if c.conn.Send(window.Message{Error: text}) != nil {
		return // the window is gone
	}
	select {
	case <-c.done:
	case <-ctx.Done():
	}
}
