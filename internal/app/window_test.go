package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestRunStopsOpencodeWhenOpenFails: when the window cannot open, Run
// still stops the server and opencode, and ends with Open's error.
func TestRunStopsOpencodeWhenOpenFails(t *testing.T) {
	dir := t.TempDir()

	openErr := errors.New("the window did not open")
	err := Run(context.Background(), runOptions(t, dir, func(string) error { return openErr }))
	if !errors.Is(err, openErr) {
		t.Errorf("Run = %v, want Open's error", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "exited")); err != nil {
		t.Error("opencode was still running after Run returned")
	}
}
