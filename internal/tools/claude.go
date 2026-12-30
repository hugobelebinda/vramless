package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/momoElbn/vramless/internal/private"
)

// Claude Code isn't a Tool: it belongs to the person, not to Vramless. It is
// installed the way Anthropic's own installer does it (https://claude.ai/install.sh):
// the stable release from Anthropic's server, checked against that release's
// manifest, which then installs itself for the person and keeps itself up to
// date (docs/decisions.md, D72).

const claudeReleases = "https://downloads.claude.ai/claude-code-releases"

// ClaudeDir is where Claude Code puts its command, under the person's home.
func ClaudeDir(home string) string { return filepath.Join(home, ".local", "bin") }

// InstallClaude installs Claude Code. run starts the downloaded program with its
// arguments; tmp holds the download until then. progress is as for Install.
func InstallClaude(ctx context.Context, tmp string, progress func(done, total int64), run func(ctx context.Context, program string, args ...string) error) error {
	platform, err := claudePlatform(runtime.GOOS, runtime.GOARCH, isMusl())
	if err != nil {
		return err
	}
	return installClaude(ctx, claudeReleases, platform, tmp, progress, run)
}

var claudeVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

func installClaude(ctx context.Context, from, platform, tmp string, progress func(done, total int64), run func(ctx context.Context, program string, args ...string) error) error {
	v, err := fetch(ctx, from+"/stable")
	if err != nil {
		return fmt.Errorf("download Claude Code: %w", err)
	}
	version := strings.TrimSpace(string(v))
	if !claudeVersion.MatchString(version) {
		return errors.New("Anthropic's server didn't name a version of Claude Code: it may not be available in your country") //nolint:staticcheck,revive // ST1005: a name
	}
	data, err := fetch(ctx, from+"/"+version+"/manifest.json")
	if err != nil {
		return fmt.Errorf("download Claude Code: %w", err)
	}
	var manifest struct {
		Platforms map[string]struct{ Checksum string } `json:"platforms"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("read Claude Code's manifest: %w", err)
	}
	sum := manifest.Platforms[platform].Checksum
	if len(sum) != 64 {
		return fmt.Errorf("there is no Claude Code for %s", platform)
	}
	if err := private.MkdirAll(tmp); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(tmp, ".claude-*")
	if err != nil {
		return fmt.Errorf("install Claude Code: %w", err)
	}
	defer os.RemoveAll(dir)
	name := "claude"
	if strings.HasPrefix(platform, "win32-") {
		name += ".exe"
	}
	program := filepath.Join(dir, name)
	if err := Download(ctx, from+"/"+version+"/"+platform+"/"+name, sum, program, progress); err != nil {
		return fmt.Errorf("download Claude Code: %w", err)
	}
	if err := os.Chmod(program, 0o700); err != nil { //nolint:gosec // G302: a program
		return fmt.Errorf("install Claude Code: %w", err)
	}
	if err := run(ctx, program, "install", "stable"); err != nil {
		return fmt.Errorf("install Claude Code: %w", err)
	}
	return nil
}

// claudePlatform is Anthropic's name for a system.
func claudePlatform(goos, goarch string, musl bool) (string, error) {
	system := map[string]string{"darwin": "darwin", "linux": "linux", "windows": "win32"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if system == "" || arch == "" {
		return "", fmt.Errorf("there is no Claude Code for %s/%s", goos, goarch)
	}
	if goos == "linux" && musl {
		return system + "-" + arch + "-musl", nil
	}
	return system + "-" + arch, nil
}

// isMusl says that this Linux has musl for its C library, as Alpine does.
func isMusl() bool {
	found, _ := filepath.Glob("/lib/libc.musl-*.so.1")
	return len(found) > 0
}

// fetch gets a small file.
func fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
