//go:build linux

package main

import "github.com/momoElbn/vramless/internal/app/window"

func clickItem(title string) {
	what := uintptr(trayOpen)
	if title == window.TrayOff {
		what = trayOff
	}
	trayChosen(0, what) // the desktop, which draws the menu, isn't there
}
