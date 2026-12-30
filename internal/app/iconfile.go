//go:build windows || linux

package app

import _ "embed"

// windowIcon is the app's icon: the 256 px PNG the Windows window and the
// Linux desktop entry both use. internal/notify embeds its own copy for
// its toasts and does not export it, so this is a copy of
// internal/notify/windows/vramless.png.
//
//go:embed window/vramless.png
var windowIcon []byte
