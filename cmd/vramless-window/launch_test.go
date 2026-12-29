//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A downloaded bundle has the CLI inside; the one `vramless app` makes has the
// CLI's path; and a bundle with neither says so.
func TestFindCLI(t *testing.T) {
	dir := t.TempDir()
	if cli, err := findCLI(dir); err == nil {
		t.Errorf("an empty bundle gave %q", cli)
	}
	if err := os.WriteFile(filepath.Join(dir, "cli"), []byte("/opt/homebrew/bin/vramless\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli, err := findCLI(dir); err != nil || cli != "/opt/homebrew/bin/vramless" {
		t.Errorf("the path: %q, %v", cli, err)
	}
	own := filepath.Join(dir, "bin", "vramless")
	if err := os.MkdirAll(filepath.Dir(own), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli, err := findCLI(dir); err != nil || cli != own {
		t.Errorf("the bundle's own: %q, %v", cli, err)
	}
}
