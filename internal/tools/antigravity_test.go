package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInstallAntigravity(t *testing.T) {
	const program = "the real program"
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "antigravity", Mode: 0o755, Size: int64(len(program))}); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(tw, program)
	_ = tw.Close()
	_ = gz.Close()

	sumOf := func(b []byte) string { s := sha512.Sum512(b); return hex.EncodeToString(s[:]) }
	var srv *httptest.Server
	script, sum := "", ""
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manifest := func(file string, body []byte) {
			s := sum
			if s == "" {
				s = sumOf(body)
			}
			fmt.Fprintf(w, `{"version": "1.6.6", "url": %q, "sha512": %q}`, srv.URL+file, s)
		}
		switch r.URL.Path {
		case "/install.sh":
			fmt.Fprint(w, script)
		case "/manifests/darwin_arm64.json":
			manifest("/cli_mac_arm64.tar.gz", archive.Bytes())
		case "/manifests/windows_amd64.json":
			manifest("/cli_windows_x64.exe", []byte(program))
		case "/manifests/linux_amd64.json":
			fmt.Fprintf(w, `{"url": "ftp://example.com/agy", "sha512": %q}`, sumOf(nil))
		case "/cli_mac_arm64.tar.gz":
			_, _ = w.Write(archive.Bytes())
		case "/cli_windows_x64.exe":
			fmt.Fprint(w, program)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	real := "#!/bin/bash\nset -e\nDOWNLOAD_BASE_URL=\"" + srv.URL + "\"\nTARGET_DIR=\"$HOME/.local/bin\"\n"
	script = real

	home := t.TempDir()
	tmp, dir := filepath.Join(home, "tools"), filepath.Join(home, "bin", "deep")
	var ran []string
	install := func(platform string) error {
		ran = nil
		return installAntigravity(t.Context(), srv.URL+"/install.sh", platform, tmp, dir, nil, func(_ context.Context, path string, args ...string) error {
			ran = append([]string{path}, args...)
			return errors.New("it couldn't change the PATH")
		})
	}
	path := Path(dir, "agy")
	for _, platform := range []string{"darwin_arm64", "windows_amd64"} {
		if err := install(platform); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != program {
			t.Errorf("%s: installed %q, %v", platform, got, err)
		}
		if !slices.Equal(ran, []string{path, "install"}) {
			t.Errorf("%s: ran %q", platform, ran)
		}
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("the download is still there: %v", left)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	for name, c := range map[string]struct{ platform, script, sum, says string }{
		"another file":       {"darwin_arm64", real, strings.Repeat("0", 128), "checksum"},
		"no checksum":        {"darwin_arm64", real, "abc", "no checksum"},
		"another connection": {"linux_amd64", real, "", "no download"},
		"another installer":  {"darwin_arm64", "<html></html>", "", "antigravity.google"},
		"no such system":     {"plan9_amd64", real, "", "404"},
	} {
		script, sum = c.script, c.sum
		if err := install(c.platform); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s says %v", name, err)
		}
		if _, err := os.Stat(path); err == nil || ran != nil {
			t.Errorf("%s: it was installed", name)
		}
	}
}

func TestAntigravityPlatform(t *testing.T) {
	for _, c := range []struct {
		os, arch string
		musl     bool
		want     string
	}{
		{"darwin", "arm64", false, "darwin_arm64"}, {"windows", "amd64", false, "windows_amd64"}, {"linux", "arm64", false, "linux_arm64"},
		{"linux", "amd64", true, ""}, {"freebsd", "amd64", false, ""}, {"linux", "386", false, ""},
	} {
		got, err := antigravityPlatform(c.os, c.arch, c.musl)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s/%s: %q, %v", c.os, c.arch, got, err)
		}
	}
}
