package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeSign replaces sign for a test: it records the bundles it signed.
func fakeSign(t *testing.T) *[]string {
	t.Helper()
	var signed []string
	old := sign
	sign = func(bundle string) error {
		signed = append(signed, bundle)
		return nil
	}
	t.Cleanup(func() { sign = old })
	return &signed
}

// bundleFixture is a window program file, an icon and a CLI path to
// install into a temp directory.
func bundleFixture(t *testing.T) (dir, program string, progData, icon []byte, cli string) {
	t.Helper()
	dir = t.TempDir()
	program = filepath.Join(t.TempDir(), "vramless-window")
	progData = []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(program, progData, 0o600); err != nil {
		t.Fatalf("write the window program: %v", err)
	}
	icon = []byte("icns bytes")
	cli = "/home/person/.vramless/bin/vramless"
	return dir, program, progData, icon, cli
}

func TestInstallBundle(t *testing.T) {
	dir, program, progData, icon, cli := bundleFixture(t)
	signed := fakeSign(t)

	exe, err := installBundle(dir, program, cli, icon)
	if err != nil {
		t.Fatalf("installBundle: %v", err)
	}
	bundle := filepath.Join(dir, "Vramless.app")
	if exe != filepath.Join(bundle, "Contents", "MacOS", "Vramless") {
		t.Errorf("installBundle returned %q, want the bundle's executable", exe)
	}
	// sign runs on the bundle in the temp folder, before it moves into
	// place: the signature moves with it.
	if len(*signed) != 1 {
		t.Fatalf("sign was called %d times, want once", len(*signed))
	}
	if s := (*signed)[0]; filepath.Base(s) != "Vramless.app" || filepath.Dir(s) == dir ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(s)), ".vramless-") {
		t.Errorf("sign was called with %q, want the bundle in the temp folder", s)
	}

	// Every part of the bundle is what it should be.
	checks := []struct {
		path string
		want []byte
	}{
		{filepath.Join(bundle, "Contents", "Info.plist"), infoPlist},
		{exe, progData},
		{filepath.Join(bundle, "Contents", "Resources", "Vramless.icns"), icon},
		{filepath.Join(bundle, "Contents", "Resources", "cli"), []byte(cli + "\n")},
		{filepath.Join(bundle, "Contents", "Resources", "stamp"), []byte(bundleStamp(infoPlist, progData, icon, cli) + "\n")},
	}
	for _, c := range checks {
		got, err := os.ReadFile(c.path)
		if err != nil {
			t.Errorf("read %s: %v", c.path, err)
			continue
		}
		if !bytes.Equal(got, c.want) {
			t.Errorf("%s does not hold what it should", c.path)
		}
	}
	if fi, err := os.Stat(exe); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("the bundle's executable is %v, want 0755", fi.Mode().Perm())
	}
	// Nothing else was left in the directory.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "Vramless.app" {
		t.Errorf("the install left %v behind, want only Vramless.app", entries)
	}
}

// TestInstallBundleUnchanged: a second install of the same parts changes
// nothing; new parts replace the bundle; no temp folder is left.
func TestInstallBundleUnchanged(t *testing.T) {
	dir, program, _, icon, cli := bundleFixture(t)
	signed := fakeSign(t)

	exe, err := installBundle(dir, program, cli, icon)
	if err != nil {
		t.Fatalf("installBundle: %v", err)
	}
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(exe, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	// The same parts again: nothing changes, nothing is signed.
	if _, err := installBundle(dir, program, cli, icon); err != nil {
		t.Fatalf("second installBundle: %v", err)
	}
	if fi, err := os.Stat(exe); err != nil {
		t.Fatalf("stat: %v", err)
	} else if !fi.ModTime().Equal(past) {
		t.Error("the second install rewrote the bundle")
	}
	if len(*signed) != 1 {
		t.Errorf("sign was called %d times, want once", len(*signed))
	}

	// A new program replaces it.
	progData2 := []byte("#!/bin/sh\nexit 1\n")
	if err := os.WriteFile(program, progData2, 0o600); err != nil {
		t.Fatalf("write the new program: %v", err)
	}
	if _, err := installBundle(dir, program, cli, icon); err != nil {
		t.Fatalf("installBundle with a new program: %v", err)
	}
	if got, err := os.ReadFile(exe); err != nil || !bytes.Equal(got, progData2) {
		t.Errorf("the new program did not replace the old one: %q, %v", got, err)
	}

	// A new CLI path replaces it.
	if _, err := installBundle(dir, program, "/other/cli", icon); err != nil {
		t.Fatalf("installBundle with a new cli: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "Vramless.app", "Contents", "Resources", "cli")); err != nil || string(got) != "/other/cli\n" {
		t.Errorf("the new cli did not replace the old one: %q, %v", got, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("the installs left %v behind, want only Vramless.app", entries)
	}
}

// TestInstallBundleForeign: a Vramless.app that is another program's is
// refused and left alone.
func TestInstallBundleForeign(t *testing.T) {
	dir, program, _, icon, cli := bundleFixture(t)
	fakeSign(t)

	bundle := filepath.Join(dir, "Vramless.app")
	foreign := []byte("<plist><string>com.example.other</string></plist>")
	// The directories need the execute bit: without it nothing can be
	// made inside them, on the systems that mean it.
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), foreign, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := installBundle(dir, program, cli, icon)
	if err == nil {
		t.Fatal("installBundle accepted another program's bundle")
	}
	if !strings.Contains(err.Error(), bundle) {
		t.Errorf("the error does not name the path: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist")); err != nil || !bytes.Equal(got, foreign) {
		t.Error("the foreign bundle was touched")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("the refused install left %v behind", entries)
	}
}

func TestInstallDesktopEntry(t *testing.T) {
	dataHome := t.TempDir()
	icon := []byte("png bytes")
	cli := "/usr/local/bin/vramless"

	if err := installDesktopEntry(dataHome, cli, icon); err != nil {
		t.Fatalf("installDesktopEntry: %v", err)
	}
	entryPath := filepath.Join(dataHome, "applications", "vramless.desktop")
	iconPath := filepath.Join(dataHome, "icons", "hicolor", "256x256", "apps", "vramless.png")

	want := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=Vramless\n" +
		"Comment=Coding agents on your own GPU\n" +
		`Exec="` + cli + `" app --background` + "\n" +
		"Icon=vramless\n" +
		"Terminal=false\n" +
		"Categories=Development;\n" +
		"StartupWMClass=vramless\n"
	got, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("read the desktop entry: %v", err)
	}
	if string(got) != want {
		t.Errorf("the desktop entry is\n%s\nwant\n%s", got, want)
	}
	if img, err := os.ReadFile(iconPath); err != nil || !bytes.Equal(img, icon) {
		t.Errorf("the icon was not installed: %v", err)
	}

	// The second install changes nothing.
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(entryPath, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if err := installDesktopEntry(dataHome, cli, icon); err != nil {
		t.Fatalf("second installDesktopEntry: %v", err)
	}
	if fi, err := os.Stat(entryPath); err != nil {
		t.Fatalf("stat: %v", err)
	} else if !fi.ModTime().Equal(past) {
		t.Error("the second install rewrote the desktop entry")
	}
	entries, err := os.ReadDir(filepath.Join(dataHome, "applications"))
	if err != nil || len(entries) != 1 {
		t.Errorf("the install left %v behind in applications", entries)
	}
}

// TestQuoteExec: the Exec value round-trips: decoding it the way a desktop
// file's reader would gives back the CLI's path, whatever it holds.
func TestQuoteExec(t *testing.T) {
	for _, path := range []string{
		"/usr/local/bin/vramless",
		`C:\Users\me\vramless`,
		`/home/a b/vramless`,
		`/home/me"vramless$1`,
		"/home/me`vramless",
		"/opt/vramless 50% off",
		`/tmp/a\b"c$d` + "`" + `e%f`,
	} {
		value := quoteExec(path)
		if !strings.HasPrefix(value, `"`) || !strings.HasSuffix(value, `"`) {
			t.Errorf("quoteExec(%q) = %q, not inside double quotes", path, value)
			continue
		}
		if got := decodeExec(value); got != path {
			t.Errorf("quoteExec(%q) = %q, decodes to %q", path, value, got)
		}
	}
}

// decodeExec undoes what a desktop file's reader does to an Exec value:
// the file's string value (backslash escapes), then the field codes (%%
// is a literal %), then the shell quoting inside the double quotes.
func decodeExec(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) && (v[i+1] == '\\' || v[i+1] == '"') {
			b.WriteByte(v[i+1])
			i++
			continue
		}
		b.WriteByte(v[i])
	}
	s := strings.ReplaceAll(b.String(), "%%", "%")
	s = strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
	var c strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '"', '\\', '$', '`':
				c.WriteByte(s[i+1])
				i++
				continue
			}
		}
		c.WriteByte(s[i])
	}
	return c.String()
}

// TestOneVramlessInApplications: next to the whole app the made bundle goes out of
// sight, and the whole app removes the one that was made before it.
func TestOneVramlessInApplications(t *testing.T) {
	home, program, _, icon, cli := bundleFixture(t)
	fakeSign(t)
	system, own := t.TempDir(), filepath.Join(home, "Applications")
	made := filepath.Join(own, "Vramless.app")
	whole := func(dir string) {
		t.Helper()
		path := filepath.Join(dir, "Vramless.app", filepath.FromSlash(wholeCLI))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("cli"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	there := func(path string) bool { _, err := os.Stat(path); return err == nil }

	if dir := bundleDir(home, system); dir != own {
		t.Errorf("without the whole app the bundle goes to %s, want %s", dir, own)
	}
	if err := RemoveSpareBundle(home); err != nil {
		t.Errorf("nothing to remove: %v", err)
	}
	if _, err := installBundle(own, program, cli, icon); err != nil {
		t.Fatal(err)
	}
	whole(system)
	if dir := bundleDir(home, system); dir != filepath.Join(home, ".vramless", "window") {
		t.Errorf("next to the whole app the bundle goes to %s", dir)
	}
	if err := RemoveSpareBundle(home); err != nil || there(made) {
		t.Errorf("the spare bundle is still there: %v", err)
	}

	// Another program's, and the whole app itself, stay.
	if err := os.MkdirAll(filepath.Join(made, "Contents", "Resources"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"Info.plist": "com.example.other", "Resources/stamp": "x"} {
		if err := os.WriteFile(filepath.Join(made, "Contents", filepath.FromSlash(name)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveSpareBundle(home); err != nil || !there(made) {
		t.Errorf("another program's bundle was removed (%v)", err)
	}
	if err := os.WriteFile(filepath.Join(made, "Contents", "Info.plist"), infoPlist, 0o600); err != nil {
		t.Fatal(err)
	}
	whole(own)
	if err := RemoveSpareBundle(home); err != nil || !there(made) {
		t.Errorf("the whole app was removed (%v)", err)
	}
	if dir := bundleDir(home, t.TempDir()); dir != filepath.Join(home, ".vramless", "window") {
		t.Errorf("next to the whole app in the person's folder the bundle goes to %s", dir)
	}
}
