package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func zipped(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func tarred(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func serve(t *testing.T, data []byte, name, program string) Tool {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(data)
	return Tool{Name: "thing", Version: "1.0.0", files: map[string]file{runtime.GOOS + "/" + runtime.GOARCH: {srv.URL + "/" + name, hex.EncodeToString(sum[:]), program}}}
}

func TestInstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools")
	for name, tool := range map[string]Tool{
		"zip": serve(t, zipped(t, "x/bin/thing", "one"), "a.zip", "x/bin/thing"),
		"tar": serve(t, tarred(t, "./x/bin/thing", "two"), "a.tar.gz", "x/bin/thing"), // it replaces the first
	} {
		var last, total int64
		path, err := Install(t.Context(), tool, dir, func(done, all int64) { last, total = done, all })
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"zip": "one", "tar": "two"}[name]
		if data, err := os.ReadFile(path); err != nil || string(data) != want || path != Path(dir, "thing") {
			t.Errorf("%s: %s holds %q, %v", name, path, data, err)
		}
		if last == 0 || last != total {
			t.Errorf("%s: progress ended at %d of %d", name, last, total)
		}
		if info, err := os.Stat(path); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o700) {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestInstallRefusesAnotherFile(t *testing.T) {
	dir := t.TempDir()
	tool := serve(t, zipped(t, "thing", "evil"), "a.zip", "thing")
	key := runtime.GOOS + "/" + runtime.GOARCH
	f := tool.files[key]
	f.sha256 = strings.Repeat("0", 64)
	tool.files[key] = f
	if _, err := Install(t.Context(), tool, dir, nil); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestEverySystemHasItsFile(t *testing.T) {
	sum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, tool := range []Tool{Opencode, GitHub} {
		seen := map[string]bool{}
		for _, system := range []string{"darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64", "windows/arm64", "windows/amd64"} {
			f := tool.files[system]
			if !sum.MatchString(f.sha256) || seen[f.sha256] || !strings.HasPrefix(f.url, "https://github.com/") || f.program == "" {
				t.Errorf("%s on %s: %+v", tool.Name, system, f)
			}
			seen[f.sha256] = true
		}
	}
}

// TestRealInstall downloads the real ones: VRAMLESS_TOOLS_TEST=1, in CI and
// after a change of version.
func TestRealInstall(t *testing.T) {
	if os.Getenv("VRAMLESS_TOOLS_TEST") == "" {
		t.Skip("set VRAMLESS_TOOLS_TEST=1 to download opencode and gh")
	}
	for _, tool := range []Tool{Opencode, GitHub} {
		t.Run(tool.Name, func(t *testing.T) {
			t.Parallel()
			path, err := Install(t.Context(), tool, t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(t.Context(), path, "--version").CombinedOutput()
			if err != nil || !strings.Contains(string(out), tool.Version) {
				t.Errorf("%s --version: %q, %v", path, out, err)
			}
		})
	}
}
