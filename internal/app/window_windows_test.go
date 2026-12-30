//go:build windows

package app

import (
	"bytes"
	"image/png"
	"testing"

	"golang.org/x/sys/windows"
)

// The window is never larger than the screen, whose title bar the person then
// couldn't reach, and as large to the eye on a screen with small dots.
func TestPlaceWindow(t *testing.T) {
	for _, c := range []struct {
		name  string
		work  windows.Rect
		dpi   int32
		at    windows.Rect
		least point
	}{
		{"room for all of it", windows.Rect{Right: 1920, Bottom: 1040}, 96, windows.Rect{Left: 240, Top: 70, Right: 1680, Bottom: 970}, point{1000, 680}},
		{"a small laptop", windows.Rect{Right: 1366, Bottom: 720}, 96, windows.Rect{Right: 1366, Bottom: 720}, point{1000, 680}},
		{"a very small screen", windows.Rect{Right: 800, Bottom: 560}, 96, windows.Rect{Right: 800, Bottom: 560}, point{800, 560}},
		{"small dots", windows.Rect{Right: 3840, Bottom: 2080}, 192, windows.Rect{Left: 480, Top: 140, Right: 3360, Bottom: 1940}, point{2000, 1360}},
		{"a taskbar on the left, and no answer", windows.Rect{Left: 60, Right: 1980, Bottom: 1080}, 0, windows.Rect{Left: 300, Top: 90, Right: 1740, Bottom: 990}, point{1000, 680}},
	} {
		if at, least := placeWindow(c.work, c.dpi); at != c.at || least != c.least {
			t.Errorf("%s: %+v at least %+v, want %+v at least %+v", c.name, at, least, c.at, c.least)
		}
	}
}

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

// A small icon is the mean of the large one: its corners are clear, and its
// middle is whole.
func TestShrink(t *testing.T) {
	for _, size := range []int{16, 20, 24, 32} {
		data, err := shrink(windowIcon, size, trayIconEdge)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil || img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Fatalf("%d: %v %v", size, img.Bounds(), err)
		}
		_, _, _, corner := img.At(0, 0).RGBA()
		if _, _, _, middle := img.At(size/2, size/2).RGBA(); corner > 0xA000 || middle < 0xFF00 {
			t.Errorf("%d: opacity %x in the corner, %x in the middle", size, corner, middle)
		}
	}
}
