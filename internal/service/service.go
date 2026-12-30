// Package service installs the gateway as a user service: a launchd agent on
// macOS, a systemd user unit on Linux (PLAN.md, Phase 8) and a Scheduled Task on
// Windows (Phase 11C). The service file holds no secrets: the gateway reads the
// API key from SSM.
package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/private"
)

// Spec is the gateway service of one stack.
type Spec struct {
	Stack string
	// Executable is the vramless binary, run as `vramless serve`.
	Executable string
	// Env is the service's whole set of extra variables, such as AWS_PROFILE.
	// Never a secret: the service file is readable.
	Env map[string]string
	// LogPath gets the gateway's output.
	LogPath string
}

// RunFunc runs a program and returns its combined output; Exec in the binary.
type RunFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// Exec runs the program with os/exec.
func Exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Manager installs services for one user.
type Manager struct {
	GOOS string // runtime.GOOS
	Home string
	// ConfigHome is $XDG_CONFIG_HOME, where Vramless put the systemd unit up to
	// v0.5.8; empty means ~/.config.
	ConfigHome string
	UID        int
	// User is the Windows account, DOMAIN\name, that the task runs as.
	User string
	// WSL says that this Linux runs inside Windows.
	WSL bool
	// SystemdDir exists while systemd runs the system; empty means
	// /run/systemd/system.
	SystemdDir string
	Run        RunFunc
}

// ErrUnsupported is returned on systems without launchd, systemd or Task Scheduler.
var ErrUnsupported = errors.New("the gateway runs as a user service on macOS, Linux and Windows only")

// Supported reports whether this system can run the service.
func (m Manager) Supported() bool {
	return m.GOOS == "darwin" || m.GOOS == "linux" || m.GOOS == "windows"
}

// Name is the service's name: a launchd label, a systemd unit or a task.
func (m Manager) Name(stack string) string {
	if m.GOOS == "windows" {
		return windowsTaskName(stack)
	}
	if m.GOOS == "darwin" {
		return "com.vramless.gateway." + stack
	}
	return "vramless-gateway-" + stack + ".service"
}

// Path is where the service file goes: on Windows, the task's definition.
func (m Manager) Path(stack string) string {
	if m.GOOS == "windows" {
		return m.windowsFile(stack, "gateway-task.xml")
	}
	if m.GOOS == "darwin" {
		return filepath.Join(m.Home, "Library", "LaunchAgents", m.Name(stack)+".plist")
	}
	// Not in $XDG_CONFIG_HOME: systemd looks in its own, and a shell profile
	// that sets the variable doesn't change that one. Where systemd doesn't
	// look here, Install enables the unit by its path.
	return filepath.Join(m.Home, ".config", "systemd", "user", m.Name(stack))
}

// earlierPath is the unit that Vramless up to v0.5.8 left in $XDG_CONFIG_HOME;
// empty when there is none.
func (m Manager) earlierPath(stack string) string {
	if m.GOOS != "linux" || m.ConfigHome == "" {
		return ""
	}
	path := filepath.Join(m.ConfigHome, "systemd", "user", m.Name(stack))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() { // a link is systemd's, to the unit at Path
		return ""
	}
	if now, err := os.Stat(m.Path(stack)); err == nil && os.SameFile(info, now) {
		return ""
	}
	return path
}

// Installed reports whether the stack's service file exists.
func (m Manager) Installed(stack string) bool {
	if !m.Supported() {
		return false
	}
	_, err := os.Stat(m.Path(stack))
	return err == nil || m.earlierPath(stack) != ""
}

// Running reports whether the service runs now.
func (m Manager) Running(ctx context.Context, stack string) bool {
	switch m.GOOS {
	case "darwin":
		out, err := m.Run(ctx, "launchctl", "print", m.target(stack))
		return err == nil && bytes.Contains(out, []byte("state = running"))
	case "linux":
		_, err := m.Run(ctx, "systemctl", "--user", "is-active", "--quiet", m.Name(stack))
		return err == nil
	case "windows":
		return m.runningWindows(ctx, stack)
	}
	return false
}

func (m Manager) domain() string             { return "gui/" + strconv.Itoa(m.UID) }
func (m Manager) target(stack string) string { return m.domain() + "/" + m.Name(stack) }

// Render returns the service file.
func (m Manager) Render(s Spec) ([]byte, error) {
	if !m.Supported() {
		return nil, ErrUnsupported
	}
	for _, v := range append([]string{s.Executable, s.LogPath}, slices.Collect(maps.Values(s.Env))...) {
		if strings.ContainsAny(v, "\n\r\x00") {
			return nil, fmt.Errorf("service: %q holds a line break", v)
		}
	}
	switch m.GOOS {
	case "darwin":
		return m.plist(s), nil
	case "windows":
		return m.windowsTask(s)
	}
	return unit(s), nil
}

func (m Manager) plist(s Spec) []byte {
	esc := func(v string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(v)) // a bytes.Buffer never fails
		return b.String()
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by ` + "`vramless up`; `vramless down`" + ` removes it. -->
<plist version="1.0">
<dict>
`)
	fmt.Fprintf(&b, "  <key>Label</key>\n  <string>%s</string>\n", esc(m.Name(s.Stack)))
	fmt.Fprintf(&b, "  <key>ProgramArguments</key>\n  <array>\n    <string>%s</string>\n    <string>serve</string>\n  </array>\n", esc(s.Executable))
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		fmt.Fprintf(&b, "    <key>%s</key>\n    <string>%s</string>\n", esc(k), esc(s.Env[k]))
	}
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	// Restarted when it fails, not when it is stopped.
	b.WriteString("  <key>KeepAlive</key>\n  <dict>\n    <key>SuccessfulExit</key>\n    <false/>\n  </dict>\n")
	fmt.Fprintf(&b, "  <key>StandardOutPath</key>\n  <string>%s</string>\n", esc(s.LogPath))
	fmt.Fprintf(&b, "  <key>StandardErrorPath</key>\n  <string>%s</string>\n", esc(s.LogPath))
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// quote writes v as one quoted word of a systemd unit.
func quote(v string) string {
	v = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(v)
	return `"` + v + `"`
}

func unit(s Spec) []byte {
	var b bytes.Buffer
	b.WriteString("# Written by `vramless up`; `vramless down` removes it.\n")
	fmt.Fprintf(&b, "[Unit]\nDescription=Vramless gateway of stack %s\n\n[Service]\n", s.Stack)
	// systemd expands $VARIABLES in a command's arguments, not in the program's
	// path, where a doubled $ stays doubled.
	fmt.Fprintf(&b, "ExecStart=%s serve\n", quote(s.Executable))
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		fmt.Fprintf(&b, "Environment=%s\n", quote(k+"="+s.Env[k]))
	}
	b.WriteString("Restart=on-failure\nRestartSec=5\n")
	log := strings.ReplaceAll(s.LogPath, "%", "%%")
	fmt.Fprintf(&b, "StandardOutput=append:%s\nStandardError=append:%s\n", log, log)
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return b.Bytes()
}

// Install writes the service file and (re)starts the service, so that it runs
// the current binary with the current settings.
func (m Manager) Install(ctx context.Context, s Spec) error {
	data, err := m.Render(s)
	if err != nil {
		return err
	}
	path := m.Path(s.Stack)
	for _, dir := range []string{filepath.Dir(path), filepath.Dir(s.LogPath)} {
		if err := private.MkdirAll(dir); err != nil {
			return fmt.Errorf("service: %w", err)
		}
	}
	// Created first, so the log is private whoever writes it.
	log, err := os.OpenFile(s.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if err := log.Close(); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if m.GOOS == "windows" {
		return m.installWindows(ctx, s, data)
	}
	earlier := m.Installed(s.Stack)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if m.GOOS == "darwin" {
		_, _ = m.Run(ctx, "launchctl", "bootout", m.target(s.Stack)) // not loaded is fine
		// bootout returns before the old service is gone, and bootstrap
		// fails until it is.
		var err error
		for attempt := range 10 {
			if err = m.run(ctx, "launchctl", "bootstrap", m.domain(), path); err == nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 100 * time.Millisecond):
			}
		}
		return err
	}
	return m.installLinux(ctx, s.Stack, earlier)
}

// installLinux enables and (re)starts the unit at Path. earlier says that the
// stack had a unit before this one was written.
func (m Manager) installLinux(ctx context.Context, stack string, earlier bool) error {
	path, name := m.Path(stack), m.Name(stack)
	err := m.systemctl(ctx, "daemon-reload")
	if !earlier && (errors.Is(err, errNoSystemd) || errors.Is(err, errNoSession)) {
		// Nothing was installed. A unit file left here would make `vramless
		// down` try to stop a service that never ran.
		return errors.Join(err, os.Remove(path))
	}
	if err != nil {
		return err
	}
	if old := m.earlierPath(stack); old != "" {
		// Its links would be in the way of the new unit's.
		if err := m.systemctl(ctx, "disable", name); err != nil && !errors.Is(err, errUnknownUnit) {
			return err
		}
		if err := os.Remove(old); err != nil {
			return fmt.Errorf("service: %w", err)
		}
	}
	// By name where systemd finds the unit: by path, it refuses a file that it
	// also sees under another path, as when ~/.config is a link. Elsewhere by
	// path, which links the unit to where systemd looks.
	err = m.systemctl(ctx, "enable", name)
	if errors.Is(err, errUnknownUnit) {
		err = m.systemctl(ctx, "enable", path)
	}
	if err != nil {
		return err
	}
	return m.systemctl(ctx, "restart", name)
}

// Remove stops the service and deletes its file, so that it doesn't start
// again at the next login. A service that isn't installed is fine.
func (m Manager) Remove(ctx context.Context, stack string) error {
	if !m.Installed(stack) {
		return nil
	}
	if m.GOOS == "windows" {
		return m.removeWindows(ctx, stack)
	}
	if m.GOOS == "linux" {
		return m.removeLinux(ctx, stack)
	}
	_, _ = m.Run(ctx, "launchctl", "bootout", m.target(stack)) // not loaded is fine
	return m.removeFile(stack)
}

func (m Manager) removeLinux(ctx context.Context, stack string) error {
	err := m.systemctl(ctx, "disable", "--now", m.Name(stack))
	if errors.Is(err, errNoSystemd) {
		return m.removeFile(stack) // nothing can be running
	}
	if errors.Is(err, errUnknownUnit) {
		// systemd can't find the unit's file any more, and may still run it.
		err = nil
		if m.Running(ctx, stack) {
			err = m.systemctl(ctx, "stop", m.Name(stack))
		}
	}
	if err != nil {
		return err
	}
	if err := m.removeFile(stack); err != nil {
		return err
	}
	return m.systemctl(ctx, "daemon-reload")
}

func (m Manager) removeFile(stack string) error {
	paths := []string{m.Path(stack)}
	if old := m.earlierPath(stack); old != "" {
		paths = append(paths, old)
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("service: %w", err)
		}
	}
	return nil
}

var (
	errNoSystemd   = errors.New("the gateway runs as a systemd user service, and systemd isn't running on this system")
	errNoSession   = errors.New("this shell has no systemd user session (su and sudo don't start one): log in on the desktop or over SSH and run it again")
	errUnknownUnit = errors.New("systemd doesn't know the unit")
)

// systemctl runs `systemctl --user`, and says what is missing when there is no
// systemd user session to talk to.
func (m Manager) systemctl(ctx context.Context, args ...string) error {
	err := m.run(ctx, "systemctl", append([]string{"--user"}, args...)...)
	if err == nil {
		return nil
	}
	text := err.Error()
	// "Failed to connect to bus", or "to user scope bus" from a newer systemd.
	noBus := strings.Contains(text, "Failed to connect to") && strings.Contains(text, "bus")
	switch {
	// systemctl fails the same way without a session and without systemd.
	case (noBus || errors.Is(err, exec.ErrNotFound)) && !m.booted():
		if m.WSL {
			return fmt.Errorf("%w: put `systemd=true` under `[boot]` in /etc/wsl.conf, run `wsl --shutdown` in Windows and open this terminal again (%w)", errNoSystemd, err)
		}
		return fmt.Errorf("%w (%w)", errNoSystemd, err)
	case noBus:
		return fmt.Errorf("%w (%w)", errNoSession, err)
	case strings.Contains(text, "does not exist"):
		return fmt.Errorf("%w: %w", errUnknownUnit, err)
	}
	return err
}

// booted reports whether systemd runs this system, as sd_booted(3) does.
func (m Manager) booted() bool {
	dir := m.SystemdDir
	if dir == "" {
		dir = "/run/systemd/system"
	}
	_, err := os.Stat(dir)
	return err == nil
}

func (m Manager) run(ctx context.Context, name string, args ...string) error {
	out, err := m.Run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
