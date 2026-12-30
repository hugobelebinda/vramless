//go:build !windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeShell is a SHELL for the tests: it prints noise and then runs the
// command it was given with sh, as a real shell does with -ilc. body is the
// script's own lines.
func fakeShell(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "shell")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	t.Setenv("SHELL", script)
}

// keepPATH restores the PATH the tests change: loadShellEnv merges the shell's
// one into this process.
func keepPATH(t *testing.T) {
	t.Helper()
	old := os.Getenv("PATH")
	t.Cleanup(func() { _ = os.Setenv("PATH", old) })
}

func TestLoadShellEnv(t *testing.T) {
	fakeShell(t, "echo 'noise from the setup'\nexport VRAMLESS_TEST_SHELL_VAR=hello\nexec sh -c \"$2\"\n")
	keepPATH(t)
	oldMark := os.Getenv("VRAMLESS_SHELL_ENV")
	t.Cleanup(func() {
		if oldMark == "" {
			_ = os.Unsetenv("VRAMLESS_SHELL_ENV")
		} else {
			_ = os.Setenv("VRAMLESS_SHELL_ENV", oldMark)
		}
		_ = os.Unsetenv("VRAMLESS_TEST_SHELL_VAR")
	})

	loadShellEnv(context.Background())

	if got := os.Getenv("VRAMLESS_TEST_SHELL_VAR"); got != "hello" {
		t.Errorf("VRAMLESS_TEST_SHELL_VAR = %q, want hello: the shell's variable was not merged", got)
	}
	if os.Getenv("PATH") == "" {
		t.Error("PATH is empty after loadShellEnv")
	}
	// VRAMLESS_SHELL_ENV tells the shell, but it is not merged into the
	// environment of this process.
	if got := os.Getenv("VRAMLESS_SHELL_ENV"); got != oldMark {
		t.Errorf("VRAMLESS_SHELL_ENV = %q, want %q: it was merged into the environment", got, oldMark)
	}
}

// A shell that hangs: the timeout ends loadShellEnv, and the folders that
// exist go into PATH.
func TestLoadShellEnvTimeout(t *testing.T) {
	fakeShell(t, "exec sleep 30\n")
	keepPATH(t)
	old := shellEnvTimeout
	shellEnvTimeout = 100 * time.Millisecond
	t.Cleanup(func() { shellEnvTimeout = old })

	done := make(chan struct{})
	go func() {
		defer close(done)
		loadShellEnv(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("loadShellEnv did not end when the shell hung")
	}
	if os.Getenv("PATH") == "" {
		t.Error("PATH is empty after the shell hung")
	}
}
