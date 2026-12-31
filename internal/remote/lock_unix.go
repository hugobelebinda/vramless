//go:build !windows

package remote

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// lock takes f, or says errHeld at once.
func lock(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
		return errHeld
	}
	return err
}
