package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// release serves one, with what its checksums say of name.
func release(t *testing.T, tag, name string, data []byte, sum string) string {
	t.Helper()
	if sum == "" {
		s := sha256.Sum256(data)
		sum = hex.EncodeToString(s[:])
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, _ := strings.CutPrefix(r.URL.Path, "/"+tag+"/")
		switch file {
		case "checksums.txt":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  other.zip\n" + sum + "  " + name + "\n"))
		case name:
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestFindOnlyWhatAnInstallerPutThere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "vramless.exe")
	if Find("windows", exe) != nil {
		t.Error("an unpacked archive isn't ours to replace")
	}
	put(t, filepath.Join(dir, "uninstall.exe"), "")
	put(t, filepath.Join(dir, "vramless-app.exe"), "")
	if i := Find("windows", exe); i == nil || i.app != dir {
		t.Errorf("the setup program's: %+v", i)
	}
	if i := Find("darwin", "/Applications/Vramless.app/Contents/Resources/bin/vramless"); i == nil || filepath.ToSlash(i.app) != "/Applications/Vramless.app" {
		t.Errorf("the disk image's: %+v", i)
	}
	for goos, exe := range map[string]string{"darwin": "/opt/homebrew/bin/vramless", "linux": "/usr/bin/vramless"} {
		if Find(goos, exe) != nil {
			t.Errorf("%s: %s isn't ours to replace", goos, exe)
		}
	}
}

func TestInstallOnWindows(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sum, version string
		setup        error
		want         string // in the error; empty: it installs
	}{
		"installs":           {version: "vramless v0.7.0 (commit 1234567, go1.27.5, windows/amd64)"},
		"another file":       {sum: strings.Repeat("a", 64), want: "checksum"},
		"the setup fails":    {setup: errors.New("exit status 2"), want: "exit status 2"},
		"still the old one":  {version: "vramless v0.6.0 (commit 1234567)", want: "isn't v0.7.0"},
		"a later one's name": {version: "vramless v0.7.01", want: "isn't v0.7.0"},
	} {
		var ran []string
		i := &Installer{goos: "windows", app: t.TempDir(), from: release(t, "v0.7.0", windowsSetup, []byte("setup"), c.sum)}
		i.run = func(_ context.Context, name string, args ...string) (string, error) {
			ran = append(ran, filepath.Base(name)+" "+strings.Join(args, " "))
			if strings.HasSuffix(name, windowsSetup) {
				if read(name) != "setup" {
					t.Error("another file was run")
				}
				return "", c.setup
			}
			return c.version, nil
		}
		var done, total int64
		err := i.Install(t.Context(), "v0.7.0", func(d, n int64) { done, total = d, n })
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
		if c.sum != "" && len(ran) != 0 {
			t.Errorf("%s: ran %q", name, ran)
		}
		if c.want == "" && (!slices.Equal(ran, []string{windowsSetup + " /S", "vramless.exe version"}) || done != 5 || total != 5) {
			t.Errorf("%s: ran %q, %d of %d bytes", name, ran, done, total)
		}
	}
}

func TestInstallOnMacOS(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		oldTeam, newTeam string
		fails            string // the program that fails
		want             string
	}{
		"signed ad hoc":        {oldTeam: "not set", newTeam: "not set"},
		"the same maker":       {oldTeam: "ABC", newTeam: "ABC"},
		"signed from now on":   {oldTeam: "not set", newTeam: "ABC"},
		"someone else's":       {oldTeam: "ABC", newTeam: "XYZ", want: "someone else"},
		"no longer signed":     {oldTeam: "ABC", newTeam: "not set", want: "someone else"},
		"a broken signature":   {fails: "codesign", want: "codesign"},
		"an unreadable image":  {fails: "hdiutil", want: "hdiutil"},
		"it doesn't start":     {fails: "vramless", want: "doesn't start"},
		"the copy isn't whole": {fails: "ditto", want: "ditto"},
	} {
		apps := t.TempDir()
		app := filepath.Join(apps, "Vramless.app")
		put(t, filepath.Join(app, filepath.FromSlash(macCLI)), "old")
		attached := 0
		i := &Installer{goos: "darwin", app: app, from: release(t, "v0.7.0", macImage, []byte("image"), "")}
		i.run = func(_ context.Context, name string, args ...string) (string, error) {
			base := filepath.Base(name)
			if base == c.fails && (base != "codesign" || args[0] == "--verify") && args[0] != "detach" {
				return "", errors.New(base + " failed")
			}
			switch {
			case base == "hdiutil" && args[0] == "attach":
				attached++
				put(t, filepath.Join(args[len(args)-2], "Vramless.app", filepath.FromSlash(macCLI)), "new")
			case base == "hdiutil":
				attached--
			case base == "ditto":
				return "", os.CopyFS(args[1], os.DirFS(args[0]))
			case base == "codesign" && args[0] == "--display":
				if args[len(args)-1] == app {
					return "Identifier=x\nTeamIdentifier=" + c.oldTeam + "\n", nil
				}
				return "TeamIdentifier=" + c.newTeam + "\n", nil
			case base == "vramless":
				return "vramless v0.7.0 (commit 1234567)", nil
			}
			return "", nil
		}
		err := i.Install(t.Context(), "v0.7.0", nil)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
		now := map[bool]string{true: "new", false: "old"}[c.want == ""]
		if got := read(filepath.Join(app, filepath.FromSlash(macCLI))); got != now {
			t.Errorf("%s: the app is the %q one, want the %s", name, got, now)
		}
		if left, _ := os.ReadDir(apps); len(left) != 1 || attached != 0 {
			t.Errorf("%s: left %v, %d images attached", name, left, attached)
		}
	}
}

func TestInstallRefusesWhatIsNoRelease(t *testing.T) {
	t.Parallel()
	i := &Installer{goos: "windows", app: t.TempDir(), from: release(t, "v0.7.0", "something.else", nil, "")}
	for tag, want := range map[string]string{"../evil": "isn't a release", "v0.7.0": "has no " + windowsSetup, "v0.8.0": "404"} {
		if err := i.Install(t.Context(), tag, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", tag, err)
		}
	}
}

func TestReopenWaits(t *testing.T) {
	t.Parallel()
	win := (&Installer{goos: "windows", app: `C:\V`}).reopen([]int{12, 1, 34})
	if got := win.Args[1:]; !slices.Equal(got, []string{"--after", "12,34"}) {
		t.Errorf("Windows: %q", got)
	}
	mac := (&Installer{goos: "darwin", app: "/Applications/Vramless.app"}).reopen([]int{12, 0})
	if got := mac.Args[3:]; !slices.Equal(got, []string{"sh", "/Applications/Vramless.app", "12"}) {
		t.Errorf("macOS: %q", got)
	}
}

// For TestRealInstaller, from the scripts that check a release's installers.
var (
	realFile = flag.String("installer", "", "a release's own installer")
	realCLI  = flag.String("cli", "", "the vramless of the installed app")
	realTag  = flag.String("tag", "", "the installer's version")
	realPIDs = flag.String("pids", "", "the open app's processes, which the script then ends")
)

// TestRealInstaller puts a release's own installer over an installed app, in CI
// (scripts/check-mac-app.sh, scripts/check-windows-setup.ps1).
func TestRealInstaller(t *testing.T) {
	file, cli, tag := *realFile, *realCLI, *realTag
	if file == "" {
		t.Skip("only in CI")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	i := Find(runtime.GOOS, cli)
	if i == nil {
		t.Fatalf("%s isn't an installed app", cli)
	}
	before := identity(t, cli)
	i.from = release(t, tag, filepath.Base(file), data, "")
	if err := i.install(t.Context(), tag, nil); err != nil { // CI's version isn't a release's
		t.Fatal(err)
	}
	if os.SameFile(before, identity(t, cli)) {
		t.Error("the app wasn't replaced")
	}
	var pids []int
	for p := range strings.FieldsSeq(*realPIDs) {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatal(err)
		}
		pids = append(pids, n)
	}
	if err := i.Reopen(pids...); err != nil {
		t.Error(err)
	}
}

// identity says which file is at path now. os.Stat on Windows only looks that up
// when it is compared, which would be the new file.
func identity(t *testing.T, path string) os.FileInfo {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	return info
}
