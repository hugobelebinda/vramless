//go:build !windows

package notify

import "os/exec"

func hideWindow(*exec.Cmd) {}

// registerAppID is only reached on Windows.
func registerAppID(string, string) error { return ErrUnavailable }
