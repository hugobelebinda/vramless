package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// listening are the ports of this computer that a program listens on and that
// 127.0.0.1 reaches, from the lowest. The system's own, below 1024, are left out.
var listening = func(ctx context.Context) ([]string, error) {
	if runtime.GOOS == "linux" {
		var text strings.Builder
		for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			data, err := os.ReadFile(name)
			if err != nil && name == "/proc/net/tcp" {
				return nil, fmt.Errorf("app: ports: %w", err)
			}
			text.Write(data)
		}
		return procPorts(text.String()), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/netstat", "-an", "-p", "tcp")
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "netstat.exe"), "-an") //nolint:gosec // G204: the system's own program
	}
	ownConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("app: ports: %w", err)
	}
	return netstatPorts(string(out)), nil
}

// procPorts reads Linux's /proc/net/tcp and tcp6: addresses in hex, state 0A.
func procPorts(text string) []string {
	var ports []int
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		host, port, ok := strings.Cut(f[1], ":")
		// 127.x.x.x, ::1, and every address of either kind
		here := strings.Trim(host, "0") == "" || len(host) == 8 && strings.HasSuffix(host, "7F") || host == "00000000000000000000000001000000"
		if n, err := strconv.ParseUint(port, 16, 16); ok && here && err == nil {
			ports = append(ports, int(n))
		}
	}
	return sortedPorts(ports)
}

// netstatPorts reads what netstat prints on Windows, in any language, and on
// macOS: a line that listens has no port at the other end.
func netstatPorts(text string) []string {
	var ports []int
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		var local, other string
		switch {
		case len(f) >= 6 && strings.HasPrefix(f[0], "tcp"): // macOS: tcp4 0 0 127.0.0.1.8080 *.* LISTEN
			local, other = f[3], f[4]
		case len(f) >= 4 && f[0] == "TCP": // Windows: TCP 127.0.0.1:8080 0.0.0.0:0 LISTENING
			local, other = f[1], f[2]
		}
		at := strings.LastIndexAny(local, ":.")
		if at < 0 || other != "*.*" && !strings.HasSuffix(other, ":0") {
			continue
		}
		if !slices.Contains([]string{"127.0.0.1", "0.0.0.0", "*", "[::]", "[::1]", "::1"}, local[:at]) {
			continue
		}
		if n, err := strconv.Atoi(local[at+1:]); err == nil {
			ports = append(ports, n)
		}
	}
	return sortedPorts(ports)
}

func sortedPorts(ports []int) []string {
	slices.Sort(ports)
	var out []string
	for _, n := range slices.Compact(ports) {
		if n >= 1024 {
			out = append(out, strconv.Itoa(n))
		}
	}
	return out
}
