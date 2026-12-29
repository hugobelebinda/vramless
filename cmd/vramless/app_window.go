package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/momoElbn/vramless/internal/app"
)

// envWindowBinary points at the window program for builds laid out otherwise,
// as envAgentBinary does for the agent.
const envWindowBinary = "VRAMLESS_WINDOW_BINARY"

// windowProgram returns vramless-window, the program that draws the window on
// macOS and Linux: $VRAMLESS_WINDOW_BINARY when set, else vramless-window next
// to the CLI after following symlinks (as agentBinary does; Homebrew links
// vramless into its bin, so the link is followed first). In a whole Vramless.app
// it is the bundle's own program. On Windows the window is the CLI's own: "".
func (e cloudEnv) windowProgram() (string, error) {
	if e.goos == "windows" {
		return "", nil
	}
	var candidates []string
	if p := e.getenv(envWindowBinary); p != "" {
		candidates = []string{p}
	} else {
		exe, err := e.executable()
		if err != nil {
			return "", fmt.Errorf("find the vramless binary: %w", err)
		}
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		candidates = []string{filepath.Join(filepath.Dir(exe), "vramless-window")}
		if bundle, ok := strings.CutSuffix(filepath.ToSlash(exe), bundleCLI); ok {
			candidates = []string{filepath.FromSlash(bundle + "/Contents/MacOS/Vramless")}
		}
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("the app's window is missing (looked for %s): it comes with the release's archive, and \"make build\" makes it from source", candidates[0])
}

// appWindow makes the app's window before any step of runApp that can fail, so
// that the error can be shown through the window. program is "" when the
// window program is missing and the window runs already (--window-pipe), and
// on Windows the window is the CLI's own.
func appWindow(env cloudEnv, pipe bool) (*app.Window, error) {
	program, err := env.windowProgram()
	if err != nil && !pipe {
		return nil, err
	}
	home, err := env.home()
	if err != nil {
		return nil, fmt.Errorf("home directory: %w", err)
	}
	// The CLI's path as the window starts it again: the link Homebrew made,
	// not followed, stays when a new version replaces the old one.
	exe, err := env.executable()
	if err != nil {
		return nil, fmt.Errorf("find the vramless binary: %w", err)
	}
	cli, err := filepath.Abs(exe)
	if err != nil {
		return nil, fmt.Errorf("find the vramless binary: %w", err)
	}
	var p io.ReadWriteCloser
	if pipe {
		p = newWindowPipe()
	}
	return app.NewWindow(app.WindowOptions{
		ProfileDir: filepath.Join(home, ".vramless", "app-window"),
		Program:    program,
		CLI:        cli,
		Home:       home,
		Pipe:       p,
	}), nil
}

// newWindowPipe is the app's conversation with the window that started it;
// the tests replace it.
var newWindowPipe = func() io.ReadWriteCloser { return stdioPipe{} }

// stdioPipe is what --window-pipe gives the window: it reads the window's
// messages from os.Stdin and writes the app's to os.Stdout, the two ends the
// window program (Vramless.app on macOS) handed the command, and closes both
// when it ends. Nothing else may write to os.Stdout then: with --background
// everything else goes to the log file.
type stdioPipe struct{}

func (stdioPipe) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdioPipe) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

func (stdioPipe) Close() error {
	err := os.Stdin.Close()
	if errOut := os.Stdout.Close(); err == nil {
		err = errOut
	}
	return err
}
