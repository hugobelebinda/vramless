// Package upgrade puts a newer release in the place of the installed app: the
// bundle on macOS, and what the setup program made on Windows. Every other way
// to have Vramless (Homebrew's formula, a package of a Linux distribution, an
// archive, a build) has its own way to update (docs/decisions.md, D60).
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/tools"
)

// Releases is where the releases' files are.
const Releases = "https://github.com/momoElbn/vramless/releases/download"

// The installers of a release (packaging/).
const (
	macImage     = "Vramless-macOS.dmg"
	windowsSetup = "Vramless-Windows-x64-Setup.exe"
)

// macCLI is where the CLI is in Vramless.app.
const macCLI = "/Contents/Resources/bin/vramless"

// Installer replaces one installed app.
type Installer struct {
	goos string
	app  string // macOS: Vramless.app; Windows: the folder with vramless.exe
	from string // Releases; the tests' own
	run  func(ctx context.Context, name string, args ...string) (string, error)
}

// Find returns the installer for the app that exe, the running CLI, is part
// of; nil when an update isn't Vramless's own to install.
func Find(goos, exe string) *Installer {
	i := &Installer{goos: goos, from: Releases, run: run}
	switch goos {
	case "darwin":
		app, ok := strings.CutSuffix(filepath.ToSlash(exe), macCLI)
		if !ok || !strings.HasSuffix(app, ".app") {
			return nil
		}
		i.app = filepath.FromSlash(app)
	case "windows":
		i.app = filepath.Dir(exe)
		for _, f := range []string{"uninstall.exe", "vramless-app.exe"} { // the setup program was here
			if _, err := os.Stat(filepath.Join(i.app, f)); err != nil {
				return nil
			}
		}
	default:
		return nil
	}
	return i
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	quiet(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if i := strings.LastIndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
		return "", fmt.Errorf("%s: %w: %s", filepath.Base(name), err, text)
	}
	return string(out), nil
}

var tagRE = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// Install downloads the release tag's installer, checks it against the
// release's checksums, and puts the new version in the place of this one, which
// goes on running. When it fails, the installed app is as it was.
func (i *Installer) Install(ctx context.Context, tag string, progress func(done, total int64)) error {
	if !tagRE.MatchString(tag) {
		return fmt.Errorf("%q isn't a release", tag)
	}
	return i.install(ctx, tag, progress)
}

func (i *Installer) install(ctx context.Context, tag string, progress func(done, total int64)) error {
	name, work := macImage, filepath.Dir(i.app) // the same disk as the app, so that the last step is a rename
	if i.goos == "windows" {
		name, work = windowsSetup, ""
	}
	sum, err := i.checksum(ctx, tag, name)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(work, ".vramless-update-*")
	if err != nil {
		return fmt.Errorf("this account can't change %s: %w", work, err)
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, name)
	if err := tools.Download(ctx, i.from+"/"+tag+"/"+name, sum, file, progress); err != nil {
		return fmt.Errorf("download %s: %w", tag, err)
	}
	// From here on it isn't stopped halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if i.goos == "windows" {
		if _, err := i.run(ctx, file, "/S"); err != nil {
			return err
		}
		return i.check(ctx, filepath.Join(i.app, "vramless.exe"), tag)
	}
	return i.replaceBundle(ctx, tmp, file, tag)
}

// checksum is what the release says the file's SHA-256 is.
func (i *Installer) checksum(ctx context.Context, tag, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.from+"/"+tag+"/checksums.txt", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("read the release's checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read the release's checksums: %s answered %s", req.URL.Host, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read the release's checksums: %w", err)
	}
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s has no %s", tag, name)
}

// check runs the new CLI and wants its version.
func (i *Installer) check(ctx context.Context, cli, tag string) error {
	out, err := i.run(ctx, cli, "version")
	if err != nil {
		return fmt.Errorf("the new version doesn't start: %w", err)
	}
	for _, w := range strings.Fields(out) {
		if strings.TrimPrefix(strings.Trim(w, ",;()"), "v") == strings.TrimPrefix(tag, "v") {
			return nil
		}
	}
	return fmt.Errorf("the new version isn't %s: it says %q", tag, strings.TrimSpace(out))
}

// replaceBundle takes Vramless.app out of the disk image, checks it, and swaps
// it with the installed one.
func (i *Installer) replaceBundle(ctx context.Context, tmp, image, tag string) error {
	at, fresh := filepath.Join(tmp, "image"), filepath.Join(tmp, "Vramless.app")
	if _, err := i.run(ctx, "/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", at, image); err != nil {
		return err
	}
	_, err := i.run(ctx, "/usr/bin/ditto", filepath.Join(at, "Vramless.app"), fresh)
	if _, derr := i.run(ctx, "/usr/bin/hdiutil", "detach", "-quiet", "-force", at); err == nil {
		err = derr
	}
	if err != nil {
		return err
	}
	if _, err := i.run(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", fresh); err != nil {
		return err
	}
	// Once a release is signed by its maker, only the same maker's replaces it.
	if had := i.team(ctx, i.app); had != "" && i.team(ctx, fresh) != had {
		return errors.New("the new version is signed by someone else, so it wasn't installed")
	}
	if err := i.check(ctx, filepath.Join(fresh, filepath.FromSlash(macCLI)), tag); err != nil {
		return err
	}
	old := filepath.Join(tmp, "old.app")
	if err := os.Rename(i.app, old); err != nil {
		return fmt.Errorf("macOS didn't let Vramless replace itself: %w", err)
	}
	if err := os.Rename(fresh, i.app); err != nil {
		return errors.Join(fmt.Errorf("install the new version: %w", err), os.Rename(old, i.app))
	}
	return nil
}

// team is the maker's team in the app's signature; empty for one signed ad hoc.
func (i *Installer) team(ctx context.Context, app string) string {
	out, _ := i.run(ctx, "/usr/bin/codesign", "--display", "--verbose=2", app)
	for line := range strings.Lines(out) {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "TeamIdentifier="); ok && t != "not set" {
			return t
		}
	}
	return ""
}

// Reopen opens the app once the programs with these process ids have ended.
func (i *Installer) Reopen(pids ...int) error {
	cmd := i.reopen(pids)
	apart(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open the new version: %w", err)
	}
	return cmd.Process.Release()
}

func (i *Installer) reopen(pids []int) *exec.Cmd {
	var ids []string
	for _, p := range pids {
		if p > 1 {
			ids = append(ids, strconv.Itoa(p))
		}
	}
	if i.goos == "windows" {
		return exec.Command(filepath.Join(i.app, "vramless-app.exe"), "--after", strings.Join(ids, ",")) //nolint:gosec,noctx // G204: the installed app, which outlives this one
	}
	const wait = `n=0; app=$1; shift; for p; do while kill -0 "$p" 2>/dev/null && [ $n -lt 150 ]; do n=$((n+1)); sleep 0.2; done; done; exec /usr/bin/open "$app"`
	return exec.Command("/bin/sh", append([]string{"-c", wait, "sh", i.app}, ids...)...) //nolint:gosec,noctx // G204: a fixed script; it outlives this program
}
