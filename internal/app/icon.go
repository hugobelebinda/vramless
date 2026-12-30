//go:build windows

package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmSetIcon = 0x0080 // WM_SETICON
	iconBig   = 1      // ICON_BIG: the title bar
	iconSmall = 0      // ICON_SMALL: the taskbar and Alt-Tab

	// iconVersion is what CreateIconFromResourceEx expects; it accepts the
	// icon's PNG bytes.
	iconVersion = 0x00030000
)

var (
	user32                     = windows.NewLazySystemDLL("user32.dll")
	procSendMessageW           = user32.NewProc("SendMessageW")
	procCreateIconFromResource = user32.NewProc("CreateIconFromResourceEx")
)

// setWindowIcon puts the app's icon in the title bar and the taskbar.
func setWindowIcon(hwnd windows.Handle) {
	big, small := createIcons()
	if big != 0 {
		_, _, _ = procSendMessageW.Call(uintptr(hwnd), wmSetIcon, iconBig, big)
	}
	if small != 0 {
		_, _, _ = procSendMessageW.Call(uintptr(hwnd), wmSetIcon, iconSmall, small)
	}
	// The window keeps the icons; they are not destroyed.
}

// createIcons makes the title bar icon (32 px) and the taskbar icon
// (16 px) from the embedded PNG.
func createIcons() (big, small uintptr) {
	return createIconFromResourceEx(32, 0), createIconFromResourceEx(16, 0)
}

// createIconFromResourceEx makes one icon of the given size from the
// embedded PNG bytes. Windows' own way to a small size skips dots, and leaves
// jagged edges: it gets the picture in the size it needs. edge is how many of the
// picture's dots are left out on each side.
func createIconFromResourceEx(size, edge int) uintptr {
	data, err := shrink(windowIcon, size, edge)
	if err != nil {
		data = windowIcon
	}
	h, _, _ := procCreateIconFromResource.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1,           // an icon, not a cursor
		iconVersion, // 0x00030000
		uintptr(size),
		uintptr(size),
		0, // LR_DEFAULTCOLOR
	)
	return h
}

// shrink draws a square PNG smaller, without edge dots on each side: each dot is
// the mean of those it covers.
func shrink(data []byte, size, edge int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the icon: %w", err)
	}
	b := src.Bounds().Inset(edge)
	if size <= 0 || size >= b.Dx() {
		return data, nil
	}
	step := float64(b.Dx()) / float64(size)
	// How much of the dot n lies between from and to.
	share := func(n int, from, to float64) float64 {
		return min(to, float64(n+1)) - max(from, float64(n))
	}
	out := image.NewRGBA64(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var sum [4]float64
			top, left := float64(y)*step, float64(x)*step
			for sy := int(top); float64(sy) < top+step && sy < b.Dy(); sy++ {
				for sx := int(left); float64(sx) < left+step && sx < b.Dx(); sx++ {
					part := share(sy, top, top+step) * share(sx, left, left+step)
					r, g, bl, a := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA() // each times its opacity: the edge stays clean
					for i, v := range [4]uint32{r, g, bl, a} {
						sum[i] += part * float64(v)
					}
				}
			}
			at := func(i int) uint16 { return uint16(sum[i]/(step*step) + 0.5) }
			out.SetRGBA64(x, y, color.RGBA64{R: at(0), G: at(1), B: at(2), A: at(3)})
		}
	}
	var small bytes.Buffer
	if err := png.Encode(&small, out); err != nil {
		return nil, fmt.Errorf("the icon: %w", err)
	}
	return small.Bytes(), nil
}
