package app

import (
	"fmt"
)

// reveal shows a file in the system's file manager, which goes on by itself.
func reveal(path string) error {
	cmd := revealCommand(path)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open the folder: %w", err)
	}
	go func() { _ = cmd.Wait() }() // Explorer ends with 1 when all went well
	return nil
}
