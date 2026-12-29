//go:build !windows && !darwin && !linux

package app

import "errors"

// prepare: this system has no desktop app of its own.
func (w *Window) prepare() (string, error) {
	return "", errors.New("the desktop app isn't available on this system")
}
