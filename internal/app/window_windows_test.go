//go:build windows

package app

import (
	"bytes"
	"image/png"
	"testing"
)

// TestWindowIconPNG checks the embedded icon: it must decode, so a broken
// copy fails the test and not the app at runtime.
func TestWindowIconPNG(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(windowIcon))
	if err != nil {
		t.Fatalf("the embedded icon does not decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 256 || b.Dy() != 256 {
		t.Errorf("the embedded icon is %dx%d, want 256x256", b.Dx(), b.Dy())
	}
}

// TestCreateIcons checks that an icon handle is made from the embedded
// PNG, at both sizes the window sends. No window is opened: the handles
// are only sent to one.
func TestCreateIcons(t *testing.T) {
	big, small := createIcons()
	if big == 0 {
		t.Error("the title bar icon (32 px) was not made")
	}
	if small == 0 {
		t.Error("the taskbar icon (16 px) was not made")
	}
}
