//go:build linux

package app

import (
	"log/slog"
	"os"
	"path/filepath"
)

// prepare installs the desktop entry that puts Vramless in the
// application menu, and returns the window program: vramless-window
// itself. A failed entry install does not stop the window.
func (w *Window) prepare() (string, error) {
	dataHome := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(dataHome) {
		dataHome = filepath.Join(w.o.Home, ".local", "share")
	}
	if err := installDesktopEntry(filepath.Clean(dataHome), w.o.CLI, windowIcon); err != nil {
		slog.Warn("the desktop entry was not installed", "error", err)
	}
	return w.o.Program, nil
}
