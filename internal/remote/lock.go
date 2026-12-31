package remote

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// patience is how long a book that another process holds is waited for. It holds
// it for a read or a write, so this only ends when something is wrong there.
const patience = 5 * time.Second

var errHeld = errors.New("another Vramless is using it")

// hold makes path this shelf's alone, among all the processes that ask, until
// release. The system lets go of it when a process ends, however it ends. The
// file itself is empty and stays.
func hold(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for until := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		err := lock(f)
		if err == nil {
			return func() { _ = f.Close() }, nil // which unlocks it
		}
		if !errors.Is(err, errHeld) || time.Now().After(until) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
	}
}
