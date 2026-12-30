//go:build !windows

package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// shellEnvTimeout is how long the login shell may take; the tests make it
// short.
var shellEnvTimeout = 5 * time.Second

// shellEnvScript prints the environment NUL-separated between the two marks,
// so that mergeShellEnv can tell it from the noise of the shell's setup.
const shellEnvScript = `printf '\nVRAMLESS_ENV_BEGIN\n'; /usr/bin/env -0; printf '\nVRAMLESS_ENV_END\n'`

// loadShellEnv adds what the person's login shell sets to this process's
// environment. A program started from the Dock or an applications menu has
// none of it: no PATH of Homebrew, where opencode and gh are,
// no AWS_PROFILE and so on. Values are never logged: the environment may hold
// secrets; a failure is one line without any of them.
func loadShellEnv(ctx context.Context) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	tctx, cancel := context.WithTimeout(ctx, shellEnvTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(tctx, shell, "-ilc", shellEnvScript) //nolint:gosec // G702: the person's own shell
	cmd.Stdout = &out
	cmd.Stdin = nil  // empty: the shell must not wait for anything
	cmd.Stderr = nil // thrown away: the setup's noise is not for anyone
	// An interactive shell without a terminal must not stop itself: a new
	// session, without a controlling terminal to send it signals.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second                            // ends soon after the shell is killed
	cmd.Env = append(os.Environ(), "VRAMLESS_SHELL_ENV=1") // the setup can tell
	err := cmd.Run()
	// What it printed counts, even when the shell itself ended badly.
	updates := mergeShellEnv(os.Environ(), out.Bytes())
	if len(updates) == 0 && err != nil {
		slog.Warn("the login shell's environment didn't load; the app goes on with this process's own", "error", err.Error())
	}
	for name, value := range updates {
		_ = os.Setenv(name, value)
	}
	extendPATH()
}

// extendPATH adds the folders where Homebrew and opencode's own installer put
// their programs, when they exist: a shell's setup doesn't always name them.
func extendPATH() {
	candidates := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".opencode", "bin"),
			filepath.Join(home, ".bun", "bin"))
	}
	inPath := map[string]bool{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		inPath[dir] = true
	}
	var add []string
	for _, dir := range candidates {
		if inPath[dir] {
			continue
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		inPath[dir] = true
		add = append(add, dir)
	}
	if len(add) == 0 {
		return
	}
	current := os.Getenv("PATH")
	if current != "" {
		current += string(os.PathListSeparator)
	}
	_ = os.Setenv("PATH", current+strings.Join(add, string(os.PathListSeparator)))
}
