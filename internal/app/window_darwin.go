//go:build darwin

package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/momoElbn/vramless/internal/notify"
)

// prepare installs the bundle macOS runs the window from, in the
// person's Applications folder, and returns its executable: the window
// program. A window that comes in a bundle of its own needs none.
func (w *Window) prepare() (string, error) {
	if strings.HasSuffix(w.o.Program, ".app/Contents/MacOS/Vramless") {
		return w.o.Program, nil
	}
	icon, err := notify.MacIcon()
	if err != nil {
		return "", fmt.Errorf("the app's icon: %w", err)
	}
	return installBundle(filepath.Join(w.o.Home, "Applications"), w.o.Program, w.o.CLI, icon)
}
