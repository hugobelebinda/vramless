package app

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed window/Info.plist
var infoPlist []byte

// sign code-signs the bundle: ad hoc on macOS (identifier
// com.vramless.app), nothing elsewhere. Its output, on failure, is part
// of the error, for the person to read. The tests replace it.
var sign = func(bundle string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--identifier", "com.vramless.app", bundle).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// wholeCLI is where the CLI is in a Vramless.app that was downloaded or installed
// (packaging/macos). The bundle that installBundle makes has none.
const wholeCLI = "Contents/Resources/bin/vramless"

// bundleDir is the folder for the bundle that installBundle makes: the person's
// Applications, for the Dock and Spotlight. When the whole app is installed, there
// or in system, a second Vramless beside it would only confuse, and the bundle
// goes to a folder that macOS doesn't list.
func bundleDir(home, system string) string {
	own := filepath.Join(home, "Applications")
	for _, dir := range []string{system, own} {
		if _, err := os.Stat(filepath.Join(dir, "Vramless.app", filepath.FromSlash(wholeCLI))); err == nil {
			return filepath.Join(home, ".vramless", "window")
		}
	}
	return own
}

// RemoveSpareBundle deletes the Vramless.app that installBundle once made in the
// person's Applications folder. The whole app calls it, which takes its place. It
// deletes nothing else: not a whole app, nor another program's.
func RemoveSpareBundle(home string) error {
	bundle := filepath.Join(home, "Applications", "Vramless.app")
	if fi, err := os.Lstat(bundle); err != nil || !fi.IsDir() {
		return nil // none, or a link to somewhere else
	}
	if _, err := os.Stat(filepath.Join(bundle, filepath.FromSlash(wholeCLI))); err == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(bundle, "Contents", "Resources", "stamp")); err != nil {
		return nil // not one that installBundle made
	}
	if _, err := checkBundle(bundle, ""); err != nil {
		return nil // another program's
	}
	return os.RemoveAll(bundle)
}

// installBundle makes <dir>/Vramless.app: the bundle macOS runs the
// window from, with the window program inside and the CLI's path in
// Resources, so the bundle can start the app again. It changes nothing
// when the installed bundle is already the one this would make (its
// stamp), and never touches a bundle that is another program's.
func installBundle(dir, program, cli string, icon []byte) (string, error) {
	bundle := filepath.Join(dir, "Vramless.app")
	programData, err := os.ReadFile(program)
	if err != nil {
		return "", fmt.Errorf("the window program: %w", err)
	}
	stamp := bundleStamp(infoPlist, programData, icon, cli)
	unchanged, err := checkBundle(bundle, stamp)
	if err != nil {
		return "", err
	}
	if unchanged {
		return filepath.Join(bundle, "Contents", "MacOS", "Vramless"), nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}

	// The whole bundle is made beside the old one and moved into place,
	// so a failure leaves the old one untouched.
	tmpDir, err := os.MkdirTemp(dir, ".vramless-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmp := filepath.Join(tmpDir, "Vramless.app")
	if err := os.MkdirAll(filepath.Join(tmp, "Contents", "MacOS"), 0o750); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(tmp, "Contents", "Resources"), 0o750); err != nil {
		return "", err
	}
	files := []struct {
		path string
		data []byte
		mode fs.FileMode
	}{
		{filepath.Join(tmp, "Contents", "Info.plist"), infoPlist, 0o644},
		{filepath.Join(tmp, "Contents", "MacOS", "Vramless"), programData, 0o755},
		{filepath.Join(tmp, "Contents", "Resources", "Vramless.icns"), icon, 0o644},
		{filepath.Join(tmp, "Contents", "Resources", "cli"), []byte(cli + "\n"), 0o644},
		{filepath.Join(tmp, "Contents", "Resources", "stamp"), []byte(stamp + "\n"), 0o644},
	}
	for _, f := range files {
		if err := os.WriteFile(f.path, f.data, f.mode); err != nil {
			return "", err
		}
	}
	if err := sign(tmp); err != nil {
		return "", err
	}

	// Move the old bundle aside and the new one into place; if the second
	// rename fails, put the old one back.
	old := filepath.Join(tmpDir, "Vramless.app.old")
	hadOld := false
	if _, err := os.Stat(bundle); err == nil {
		if err := os.Rename(bundle, old); err != nil {
			return "", fmt.Errorf("move the old bundle aside: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(tmp, bundle); err != nil {
		if hadOld {
			_ = os.Rename(old, bundle)
		}
		return "", fmt.Errorf("install the bundle: %w", err)
	}
	return filepath.Join(bundle, "Contents", "MacOS", "Vramless"), nil
}

// checkBundle reports whether the bundle at bundle is already the one
// this stamp says, and refuses a bundle that is another program's.
func checkBundle(bundle, stamp string) (bool, error) {
	if _, err := os.Stat(bundle); err != nil {
		if os.IsNotExist(err) {
			return false, nil // nothing installed yet: make it
		}
		return false, fmt.Errorf("the installed bundle at %s: %w", bundle, err)
	}
	plist, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		return false, fmt.Errorf("%s is not a Vramless bundle (no Info.plist): %w", bundle, err)
	}
	if !bytes.Contains(plist, []byte("com.vramless.app")) {
		return false, fmt.Errorf("%s belongs to another program; Vramless will not replace it", bundle)
	}
	if old, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", "stamp")); err == nil && strings.TrimSpace(string(old)) == stamp {
		return true, nil
	}
	return false, nil
}

// bundleStamp is the hash of what the bundle is made of: each part's
// length in decimal, then its bytes, in order plist, program, icon, cli.
func bundleStamp(plist, program, icon []byte, cli string) string {
	h := sha256.New()
	for _, part := range [][]byte{plist, program, icon, []byte(cli)} {
		fmt.Fprintf(h, "%d\n", len(part))
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// installDesktopEntry installs the desktop entry and the icon that put
// Vramless in the person's application menu: <dataHome>/applications/
// vramless.desktop and <dataHome>/icons/hicolor/256x256/apps/vramless.png.
// It changes nothing when they are already there with this content.
func installDesktopEntry(dataHome, cli string, icon []byte) error {
	if err := writeIfChanged(filepath.Join(dataHome, "applications", "vramless.desktop"), []byte(desktopEntry(cli)), 0o644); err != nil {
		return err
	}
	return writeIfChanged(filepath.Join(dataHome, "icons", "hicolor", "256x256", "apps", "vramless.png"), icon, 0o644)
}

// desktopEntry is the entry's text. The Exec line quotes the CLI's path
// the way the desktop entry format wants it: inside double quotes, " ` $
// and \ escaped with a backslash; then every backslash doubled for the
// file's string value, and every % doubled too (a field code's mark).
func desktopEntry(cli string) string {
	var b strings.Builder
	b.WriteString("[Desktop Entry]\n")
	b.WriteString("Type=Application\n")
	b.WriteString("Name=Vramless\n")
	b.WriteString("Comment=Coding agents on your own GPU\n")
	b.WriteString("Exec=" + quoteExec(cli) + " app --background\n")
	b.WriteString("Icon=vramless\n")
	b.WriteString("Terminal=false\n")
	b.WriteString("Categories=Development;\n")
	b.WriteString("StartupWMClass=vramless\n")
	return b.String()
}

func quoteExec(path string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range path {
		switch r {
		case '"', '`', '$', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	s := strings.ReplaceAll(b.String(), `\`, `\\`) // the file's string value doubles backslashes
	return strings.ReplaceAll(s, `%`, `%%`)
}

// writeIfChanged writes data to path through a temporary file and a
// rename, and only when the file is not already there with this content.
func writeIfChanged(path string, data []byte, mode fs.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vramless-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
