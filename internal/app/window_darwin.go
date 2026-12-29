//go:build darwin

package app

import (
	"fmt"
	"path/filepath"

	"github.com/momoElbn/vramless/internal/notify"
)

// prepare installs the bundle macOS runs the window from, in the
// person's Applications folder, and returns its executable: the window
// program.
func (w *Window) prepare() (string, error) {
	icon, err := notify.MacIcon()
	if err != nil {
		return "", fmt.Errorf("the app's icon: %w", err)
	}
	return installBundle(filepath.Join(w.o.Home, "Applications"), w.o.Program, w.o.CLI, icon)
}
