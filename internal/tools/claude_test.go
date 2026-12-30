package tools

import (
	"context"
	"crypto/sha256"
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

func TestInstallClaude(t *testing.T) {
	const program = "the real program"
	sum := sha256.Sum256([]byte(program))
	version, sent := "2.1.352", program
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stable":
			fmt.Fprintln(w, version)
		case "/2.1.352/manifest.json":
			fmt.Fprintf(w, `{"platforms": {"linux-x64": {"checksum": %q}, "win32-x64": {"checksum": %q}}}`, hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:]))
		case "/2.1.352/linux-x64/claude", "/2.1.352/win32-x64/claude.exe":
			fmt.Fprint(w, sent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tmp := filepath.Join(t.TempDir(), "tools")
	var ran []string
	var fail error
	install := func(platform string) error {
		ran = nil
		return installClaude(t.Context(), srv.URL, platform, tmp, nil, func(_ context.Context, path string, args ...string) error {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != program {
				t.Errorf("the program is %q, %v", got, err)
			}
			ran = append([]string{filepath.Base(path)}, args...)
			return fail
		})
	}
	clean := func() {
		t.Helper()
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("the download is still there: %v", left)
		}
	}

	for platform, name := range map[string]string{"linux-x64": "claude", "win32-x64": "claude.exe"} {
		if err := install(platform); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ran, []string{name, "install", "stable"}) {
			t.Errorf("%s: ran %q", platform, ran)
		}
		clean()
	}

	fail = errors.New("no space left")
	if err := install("linux-x64"); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("a failed install says %v", err)
	}
	clean()
	fail = nil

	sent = "something else"
	if err := install("linux-x64"); err == nil || !strings.Contains(err.Error(), "checksum") || ran != nil {
		t.Errorf("another file was run (%q): %v", ran, err)
	}
	clean()
	if err := install("plan9-x64"); err == nil || !strings.Contains(err.Error(), "no Claude Code for plan9-x64") {
		t.Errorf("an unknown system says %v", err)
	}
	version = "<html>not here</html>"
	if err := install("linux-x64"); err == nil || !strings.Contains(err.Error(), "your country") {
		t.Errorf("a page in place of a version says %v", err)
	}
}

func TestClaudePlatform(t *testing.T) {
	for _, c := range []struct {
		os, arch string
		musl     bool
		want     string
	}{
		{"darwin", "arm64", false, "darwin-arm64"},
		{"linux", "amd64", false, "linux-x64"},
		{"linux", "arm64", true, "linux-arm64-musl"},
		{"windows", "amd64", false, "win32-x64"},
		{"plan9", "amd64", false, ""},
	} {
		if got, err := claudePlatform(c.os, c.arch, c.musl); got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%s/%s: %q, %v", c.os, c.arch, got, err)
		}
	}
}
