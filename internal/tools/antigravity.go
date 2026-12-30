package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/momoElbn/vramless/internal/private"
)

// Antigravity's command line program, agy, belongs to the person too. It is
// installed the way Google's own installer does it: the installer names the
// server of the releases, whose manifest names the download and its checksum.
// The program then sets up the person's PATH and keeps itself up to date
// (docs/decisions.md, D76).

const antigravityInstaller = "https://antigravity.google/cli/install.sh"

// AntigravityDir is where Google's installer puts agy, under the person's home.
func AntigravityDir(home string) string {
	if runtime.GOOS != "windows" {
		return filepath.Join(home, ".local", "bin")
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		local = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(local, "agy", "bin")
}

// InstallAntigravity installs agy into dir. run starts it once it is there; tmp
// holds the download until then. progress is as for Install.
func InstallAntigravity(ctx context.Context, tmp, dir string, progress func(done, total int64), run func(ctx context.Context, program string, args ...string) error) error {
	platform, err := antigravityPlatform(runtime.GOOS, runtime.GOARCH, isMusl())
	if err != nil {
		return err
	}
	return installAntigravity(ctx, antigravityInstaller, platform, tmp, dir, progress, run)
}

var antigravityBase = regexp.MustCompile(`(?m)^DOWNLOAD_BASE_URL="(https?://[A-Za-z0-9.:-]+)"\s*$`)

func installAntigravity(ctx context.Context, installer, platform, tmp, dir string, progress func(done, total int64), run func(ctx context.Context, program string, args ...string) error) error {
	script, err := fetch(ctx, installer)
	if err != nil {
		return fmt.Errorf("download Antigravity: %w", err)
	}
	from := antigravityBase.FindSubmatch(script)
	if from == nil {
		return errors.New("Google's installer for Antigravity changed: install it from antigravity.google, then connect again") //nolint:staticcheck,revive // ST1005: a name
	}
	data, err := fetch(ctx, string(from[1])+"/manifests/"+platform+".json")
	if err != nil {
		return fmt.Errorf("download Antigravity: %w", err)
	}
	var manifest struct{ URL, SHA512 string }
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("read Antigravity's manifest: %w", err)
	}
	// Everything comes over the connection the installer came by: TLS, outside the tests.
	of, _ := url.Parse(installer)
	for _, address := range []string{string(from[1]), manifest.URL} {
		if u, err := url.Parse(address); err != nil || u.Scheme != of.Scheme || u.Host == "" {
			return errors.New("Google's server gave no download for Antigravity") //nolint:staticcheck,revive // ST1005: a name
		}
	}
	if len(manifest.SHA512) != 128 {
		return errors.New("Google's server gave no checksum for Antigravity, so it wasn't installed") //nolint:staticcheck,revive // ST1005: a name
	}

	if err := private.MkdirAll(tmp); err != nil {
		return err
	}
	work, err := os.MkdirTemp(tmp, ".agy-*")
	if err != nil {
		return fmt.Errorf("install Antigravity: %w", err)
	}
	defer os.RemoveAll(work)
	program := filepath.Join(work, "agy")
	packed := strings.HasSuffix(manifest.URL, ".tar.gz")
	download := program
	if packed {
		download = filepath.Join(work, "archive")
	}
	if err := Download(ctx, manifest.URL, strings.ToLower(manifest.SHA512), download, progress); err != nil {
		return fmt.Errorf("download Antigravity: %w", err)
	}
	if packed {
		if err := untar(download, "antigravity", program); err != nil {
			return fmt.Errorf("unpack Antigravity: %w", err)
		}
	} else if err := os.Chmod(program, 0o700); err != nil { //nolint:gosec // G302: a program
		return fmt.Errorf("install Antigravity: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: the person's own folder of programs
		return fmt.Errorf("install Antigravity: %w", err)
	}
	path := Path(dir, "agy")
	if err := move(program, path); err != nil {
		return fmt.Errorf("install Antigravity: %w", err)
	}
	// It adds itself to the person's PATH. That it couldn't is no reason to stop,
	// as in Google's installer: the app knows where it is.
	_ = run(ctx, path, "install")
	return nil
}

// move puts a file elsewhere, also on another disk.
func move(from, to string) error {
	if os.Rename(from, to) == nil {
		return nil
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	next := to + ".new"
	_ = os.Remove(next) // of a try that was cut off
	if err := writeProgram(next, in); err != nil {
		_ = os.Remove(next)
		return err
	}
	return os.Rename(next, to)
}

// antigravityPlatform is Google's name for a system.
func antigravityPlatform(goos, goarch string, musl bool) (string, error) {
	known := goos == "darwin" || goos == "linux" || goos == "windows"
	if !known || (goarch != "amd64" && goarch != "arm64") {
		return "", fmt.Errorf("there is no Antigravity for %s/%s", goos, goarch)
	}
	if goos == "linux" && musl {
		return "", errors.New("Antigravity needs a Linux with glibc") //nolint:staticcheck,revive // ST1005: a name
	}
	return goos + "_" + goarch, nil
}
