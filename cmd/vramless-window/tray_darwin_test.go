//go:build darwin

package main

import "github.com/ebitengine/purego/objc"

func clickItem(title string) {
	at := objc.Send[int](trayMenu, objc.RegisterName("indexOfItemWithTitle:"), nsString(title))
	trayMenu.Send(objc.RegisterName("performActionForItemAtIndex:"), at)
}
