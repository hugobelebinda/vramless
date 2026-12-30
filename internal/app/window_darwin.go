//go:build darwin

package app

import (
	_ "embed"
	"strings"
)

// macIcon is the app's icon, drawn from the logo by packaging/icon.py.
//
//go:embed window/Vramless.icns
var macIcon []byte

// prepare installs the bundle macOS runs the window from and returns its
// executable: the window program. A window that comes in a bundle of its own
// needs none.
func (w *Window) prepare() (string, error) {
	if strings.HasSuffix(w.o.Program, ".app/Contents/MacOS/Vramless") {
		return w.o.Program, nil
	}
	return installBundle(bundleDir(w.o.Home, "/Applications"), w.o.Program, w.o.CLI, macIcon)
}
