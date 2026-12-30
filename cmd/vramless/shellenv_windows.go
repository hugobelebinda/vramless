//go:build windows

package main

import "context"

// loadShellEnv does nothing on Windows: a program started from the Start menu
// already has the environment Windows gives it, and there is no login shell
// to ask.
func loadShellEnv(context.Context) {}
