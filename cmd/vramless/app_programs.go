package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/opencode"
	"github.com/momoElbn/vramless/internal/tools"
)

// lookProgram is exec.LookPath, then what the desktop app installed for itself:
// `vramless up` in a terminal finds the app's opencode too.
func lookProgram(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err == nil {
		return path, nil
	}
	home, herr := os.UserHomeDir()
	if herr != nil {
		return "", err
	}
	own := tools.Path(tools.Dir(home), name)
	if _, serr := os.Stat(own); serr != nil {
		return "", err
	}
	return own, nil
}

// findOpencode returns the person's own opencode when the app can use it, else
// the one the app installed. The error says why there is none, for the window.
func findOpencode(ctx context.Context, env cloudEnv, toolsDir string) (app.Opencode, error) {
	v, err := opencode.DetectVersion(ctx, env.look, env.run)
	if err == nil {
		err = v.Check()
	}
	if err == nil {
		path, err := env.look("opencode")
		return app.Opencode{Path: path, Version: v.String(), Own: path == tools.Path(toolsDir, "opencode")}, err
	}
	own := tools.Path(toolsDir, "opencode")
	if _, serr := os.Stat(own); serr == nil {
		ours, oerr := opencode.DetectVersion(ctx, func(string) (string, error) { return own, nil }, env.run)
		if oerr == nil {
			oerr = ours.Check()
		}
		if oerr == nil {
			// Before the person's: what this app starts must find the same one.
			_ = os.Setenv("PATH", toolsDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			return app.Opencode{Path: own, Version: ours.String(), Own: true}, nil
		}
		err = oerr
	}
	if errors.Is(err, opencode.ErrNotInstalled) {
		return app.Opencode{}, errors.New("it isn't on this computer yet")
	}
	if v.Major != 0 {
		return app.Opencode{}, fmt.Errorf("this computer has opencode %s, and Vramless needs %d.x. It gets its own, and yours stays as it is", v, opencode.SupportedMajor)
	}
	return app.Opencode{}, fmt.Errorf("the opencode on this computer doesn't start: %w", err)
}

// bundleCLI is where the CLI is in Vramless.app, when that was downloaded or
// installed whole (packaging/macos).
const bundleCLI = "/Contents/Resources/bin/vramless"

// misplaced says that Vramless.app was opened from its disk image or straight
// from the downloads: macOS then runs a copy that is gone after a restart, and
// with it the gateway, which is a service of this program.
func misplaced(exe string) error {
	if strings.HasPrefix(exe, "/Volumes/") || strings.Contains(exe, "/AppTranslocation/") {
		return errors.New("Drag Vramless to your Applications folder first, then open it from there.") //nolint:staticcheck,revive // ST1005: a dialog's text
	}
	return nil
}

// commandLink installs `vramless` for the terminal from Vramless.app. The other
// installers and Homebrew do it themselves.
type commandLink struct {
	cli  string // in the bundle
	link string // /usr/local/bin/vramless, which is on every Mac's PATH
	look func(string) (string, error)
	run  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func newCommandLink(env cloudEnv) app.Command {
	exe, err := env.executable()
	if err != nil || env.goos != "darwin" || !strings.HasSuffix(exe, ".app"+bundleCLI) {
		return nil
	}
	return commandLink{cli: exe, link: "/usr/local/bin/vramless", look: exec.LookPath, run: opencode.Exec}
}

func (c commandLink) Installed() bool {
	_, err := c.look("vramless")
	return err == nil
}

// Install makes the link. The folder belongs to the administrator on most Macs:
// macOS then asks for the password in its own window, and Vramless never sees it.
func (c commandLink) Install(ctx context.Context) error {
	if _, err := os.Lstat(c.link); err == nil {
		return fmt.Errorf("there is another %s: remove it first", c.link)
	}
	if os.Symlink(c.cli, c.link) == nil {
		return nil
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	shell := "mkdir -p " + quote(filepath.Dir(c.link)) + " && ln -s " + quote(c.cli) + " " + quote(c.link)
	script := `do shell script "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(shell) + `" with administrator privileges with prompt "Vramless wants to install the vramless command."`
	if _, err := c.run(ctx, "/usr/bin/osascript", "-e", script); err != nil {
		return errors.New("the command wasn't installed")
	}
	return nil
}
