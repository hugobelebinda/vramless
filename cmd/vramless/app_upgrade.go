package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/upgrade"
)

// appUpgrade installs a newer release in the place of the app that runs.
type appUpgrade struct{ installer *upgrade.Installer }

// newUpgrade is nil when this copy came some other way than from the
// release's disk image or setup program, which then also updates it.
func newUpgrade(env cloudEnv) app.Upgrade {
	exe, err := env.executable()
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	i := upgrade.Find(env.goos, exe)
	if i == nil {
		return nil
	}
	return appUpgrade{i}
}

func (a appUpgrade) Install(ctx context.Context, tag string, progress func(done, total int64)) error {
	return a.installer.Install(ctx, tag, progress)
}

// Reopen waits for this program, and on macOS for the window that started it:
// while that is there, macOS would show it instead of opening the new version.
func (a appUpgrade) Reopen(windows ...int) error {
	return a.installer.Reopen(append(windows, os.Getpid(), os.Getppid())...)
}
