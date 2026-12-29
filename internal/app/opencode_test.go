package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helperEnviron is the environment of the fake opencode: this test binary
// in "serve" mode, with the files it reports through.
func helperEnviron(dir string) []string {
	return []string{
		helperEnv + "=serve",
		"VRAMLESS_HELPER_OUT=" + filepath.Join(dir, "pass"),
		"VRAMLESS_HELPER_EXITED=" + filepath.Join(dir, "exited"),
	}
}

func discardLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
}

// helperBinary is this test binary: the tests run it as the fake opencode.
func helperBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func TestStartOpencodeReadsURLAndPassword(t *testing.T) {
	dir := t.TempDir()
	passFile := filepath.Join(dir, "pass")
	logBuf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logBuf, nil))

	// A password of the shell's must not reach opencode: this process's
	// random one replaces it.
	environ := append(helperEnviron(dir), "OPENCODE_SERVER_PASSWORD=leak-from-the-shell")
	p, err := startOpencode(context.Background(), helperBinary(t), environ, log)
	if err != nil {
		t.Fatalf("startOpencode: %v", err)
	}
	defer func() { _ = p.stop() }()

	if !strings.HasPrefix(p.url, "http://127.0.0.1:") {
		t.Errorf("opencode URL %q is not on 127.0.0.1", p.url)
	}
	got, err := os.ReadFile(passFile)
	if err != nil {
		t.Fatalf("the helper did not write the password: %v", err)
	}
	if string(got) != p.password {
		t.Error("opencode got a password different from the one the process set")
	}
	if len(got) != 64 {
		t.Errorf("password %q is not 32 random bytes in hex", string(got))
	}
	if _, err := hex.DecodeString(string(got)); err != nil {
		t.Errorf("password is not hex: %v", err)
	}
	if string(got) == "leak-from-the-shell" {
		t.Error("the shell's OPENCODE_SERVER_PASSWORD reached opencode")
	}
	// The password is never logged.
	if strings.Contains(logBuf.String(), p.password) || strings.Contains(logBuf.String(), string(got)) {
		t.Error("the password reached the logs")
	}

	// Closing stdin ends it.
	if err := p.stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "exited")); err != nil {
		t.Error("opencode did not end when its stdin closed")
	}
}

func TestStartOpencodeRefusesAnotherHost(t *testing.T) {
	// The helper always listens on 127.0.0.1; the refusal of another host
	// is parseOcURL's, checked directly.
	for _, u := range []string{
		`{"url":"http://0.0.0.0:4596"}`,
		`{"url":"http://example.com:4596"}`,
		`{"url":"http://127.0.0.1"}`,
		`{"url":"file:///tmp/x"}`,
		`not json`,
	} {
		if _, err := parseOcURL(u); err == nil {
			t.Errorf("parseOcURL(%q) accepted a URL it must refuse", u)
		}
	}
	if _, err := parseOcURL(`{"url":"http://127.0.0.1:4596"}`); err != nil {
		t.Errorf("parseOcURL refused a good URL: %v", err)
	}
}

func TestStartOpencodeEarlyExit(t *testing.T) {
	logBuf := &bytes.Buffer{}
	_, err := startOpencode(context.Background(), helperBinary(t),
		[]string{helperEnv + "=exit"}, slog.New(slog.NewTextHandler(logBuf, nil)))
	if err == nil {
		t.Fatal("startOpencode accepted an opencode that exits at once")
	}
	// The error holds the last stderr lines.
	if !strings.Contains(err.Error(), "boom line 1") || !strings.Contains(err.Error(), "boom line 2") {
		t.Errorf("the error does not hold the last stderr lines: %v", err)
	}
}

// runOptions start the fake opencode, and wait for it before the window closes.
func runOptions(t *testing.T, dir string, open func(url string) error) Options {
	t.Helper()
	return Options{
		Version:      "v9.9.9",
		FindOpencode: func(context.Context) (Opencode, error) { return Opencode{Path: helperBinary(t), Version: "2.6.7"}, nil },
		Environ:      func(context.Context) []string { return helperEnviron(dir) },
		GPU:          &fakeGPU{},
		Dir:          dir,
		Logger:       discardLog(),
		Out:          &bytes.Buffer{},
		Open: func(ctx context.Context, url string) error {
			for range 500 { // the window opens first; opencode follows
				if _, err := os.Stat(filepath.Join(dir, "pass")); err == nil {
					return open(url)
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Error("opencode didn't start behind the window")
			return open(url)
		},
	}
}

func TestRunEndsWhenOpenReturnsNil(t *testing.T) {
	dir := t.TempDir()
	logBuf := &bytes.Buffer{}
	var person bytes.Buffer // the one line for the person

	o := runOptions(t, dir, func(url string) error {
		if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.Contains(url, "?key=") {
			t.Errorf("Open got %q, not a 127.0.0.1 URL with a key", url)
		}
		return nil // the window closed
	})
	o.Logger, o.Out = slog.New(slog.NewTextHandler(logBuf, nil)), &person
	if err := Run(context.Background(), o); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// opencode ended with the app.
	if _, err := os.Stat(filepath.Join(dir, "exited")); err != nil {
		t.Error("opencode was still running after Run returned")
	}
	// The password is in neither the logs nor the person's line.
	pass, err := os.ReadFile(filepath.Join(dir, "pass"))
	if err != nil {
		t.Fatalf("read the password the helper wrote: %v", err)
	}
	if strings.Contains(logBuf.String(), string(pass)) || strings.Contains(person.String(), string(pass)) {
		t.Error("the password was logged or printed")
	}
}
