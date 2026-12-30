//go:build !windows

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/momoElbn/vramless/internal/app/window"
)

// Front brings the window to the front.
func (w *Window) Front() {
	w.mu.Lock()
	c := w.talk
	w.mu.Unlock()
	if c != nil {
		_ = c.conn.Send(window.Message{Front: true}) // it fails when the window has ended
	}
}

// Tray shows the icon in the menu bar or the tray until ctx is done. A
// vramless-window of its own draws it.
func (w *Window) Tray(ctx context.Context, m TrayMenu) error {
	if w.o.Program == "" {
		return errors.New("vramless-window isn't there to draw it")
	}
	program, err := w.prepare()
	if err != nil {
		return err
	}
	cmd := exec.Command(program, "--tray") //nolint:noctx // ctx ends it gently below
	cmd.Env = DesktopEnv(ctx)
	in, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("start the tray icon: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("start the tray icon: %w", err)
	}
	var said tail
	cmd.Stderr = &said
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the tray icon: %w", err)
	}
	conn := window.NewConn(out, in)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			msg, err := conn.Receive()
			if err != nil {
				return
			}
			switch msg.Do {
			case window.DoOpen:
				go m.Open()
			case window.DoOff:
				go m.Off()
			}
		}
	}()
	for {
		select {
		case text := <-m.Text:
			_ = conn.Send(window.Message{Tray: text}) // it fails when the program has ended
			continue
		case <-done:
		case <-ctx.Done():
			_ = in.Close() // tells it to end
			kill := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
			defer kill.Stop()
			<-done
		}
		break
	}
	err = cmd.Wait()
	switch text := strings.TrimSpace(said.String()); {
	case ctx.Err() != nil:
		return nil
	case text != "":
		return errors.New(text)
	case err != nil:
		return fmt.Errorf("the tray icon ended: %w", err)
	}
	return errors.New("the tray icon ended")
}

// DesktopEnv is this program's environment, for one that shows something on the
// screen. On Linux systemd starts `vramless host` before the desktop, and learns
// only later which screen it has.
func DesktopEnv(ctx context.Context) []string {
	env := os.Environ()
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return env
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
	if err != nil {
		return env
	}
	return append(env, screenOf(string(out))...)
}

// screenOf picks what names the screen out of systemd's variables.
func screenOf(shown string) []string {
	var out []string
	for line := range strings.Lines(shown) {
		line = strings.TrimSpace(line)
		switch name, _, _ := strings.Cut(line, "="); name {
		case "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE":
			out = append(out, line)
		}
	}
	return out
}
