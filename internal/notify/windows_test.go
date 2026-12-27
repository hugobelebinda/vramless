package notify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// decodeCommand is the script powershell.exe reads from -EncodedCommand.
func decodeCommand(t *testing.T, encoded string) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(b)%2 != 0 {
		t.Fatalf("not base64 of UTF-16: %v", err)
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(units))
}

// The text reaches PowerShell in two variables, whatever is in it, and the command
// line is the same for every notification: no text can become a command.
func TestWindowsToastCommand(t *testing.T) {
	for _, tc := range []struct{ title, body string }{
		{GPUReadyTitle, GPUReadyMessage},
		{`"quoted" 'title'`, "$(Remove-Item x) `n $env:PATH\nsecond line\r\n<text>&amp; é"},
		{"", ""},
	} {
		calls := 0
		n := New("windows", func(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
			calls++
			if name != "powershell.exe" {
				t.Errorf("ran %q", name)
			}
			want := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand"}
			if len(args) != len(want)+1 || !slices.Equal(args[:len(want)], want) {
				t.Fatalf("args = %q", args)
			}
			if got := decodeCommand(t, args[len(want)]); got != windowsToast {
				t.Errorf("the script changed:\n%s", got)
			}
			if want := []string{"VRAMLESS_TOAST_TITLE=" + tc.title, "VRAMLESS_TOAST_BODY=" + tc.body}; !slices.Equal(env, want) {
				t.Errorf("env = %q, want %q", env, want)
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) <= commandTimeout {
				t.Error("PowerShell doesn't get the longer timeout")
			}
			return nil, nil
		})
		if err := n.Notify(t.Context(), tc.title, tc.body); err != nil || calls != 1 {
			t.Errorf("err = %v, calls = %d", err, calls)
		}
	}
}

// The script and the Go code name the same variables and the same ID, and the
// script calls no cmdlet.
func TestWindowsToastScript(t *testing.T) {
	for _, want := range []string{
		"CreateTextNode($env:" + toastTitleEnv + ")",
		"CreateTextNode($env:" + toastBodyEnv + ")",
		"CreateToastNotifier('" + appID + "')",
		"$notifier.Show(",
	} {
		if !strings.Contains(windowsToast, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	for _, cmdlet := range []string{"New-Object", "Write-", "Add-Type", "Import-Module", "Invoke-", "Get-", "Out-"} {
		if strings.Contains(windowsToast, cmdlet) {
			t.Errorf("the script calls %s: it needs a module", cmdlet)
		}
	}
}

func TestWindowsToastErrors(t *testing.T) {
	missing := New("windows", func(context.Context, []string, string, ...string) ([]byte, error) {
		return nil, &exec.Error{Name: "powershell.exe", Err: exec.ErrNotFound}
	})
	if err := missing.Notify(t.Context(), "t", "b"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("without PowerShell: %v", err)
	}
	failing := New("windows", func(context.Context, []string, string, ...string) ([]byte, error) {
		return []byte("notifications turned off\r\n"), errors.New("exit status 1")
	})
	err := failing.Notify(t.Context(), "t", "b")
	if err == nil || errors.Is(err, ErrUnavailable) || !strings.HasSuffix(err.Error(), "exit status 1: notifications turned off") {
		t.Errorf("a failing PowerShell: %v", err)
	}
}

// A failed registration is an error, and nothing is shown under another name.
func TestNotifyStopsWhenItCannotPrepare(t *testing.T) {
	broken := errors.New("no registry")
	c := command{
		run: func(context.Context, []string, string, ...string) ([]byte, error) {
			t.Error("the command ran")
			return nil, nil
		},
		args:    func(string, string) []string { return nil },
		prepare: func() error { return broken },
	}
	if err := c.Notify(t.Context(), "t", "b"); !errors.Is(err, broken) {
		t.Errorf("err = %v", err)
	}
}

func TestExecAddsToTheEnvironment(t *testing.T) {
	if os.Getenv("VRAMLESS_TEST_CHILD") == "1" {
		fmt.Print("inherited=" + os.Getenv("VRAMLESS_TEST_INHERITED"))
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRAMLESS_TEST_INHERITED", "yes")
	out, err := Exec(t.Context(), []string{"VRAMLESS_TEST_CHILD=1"}, self, "-test.run=^TestExecAddsToTheEnvironment$")
	if err != nil || string(out) != "inherited=yes" {
		t.Errorf("out = %q, err = %v", out, err)
	}
}

func TestIconIsWrittenOnceAndReplacedByRename(t *testing.T) {
	home := t.TempDir()
	path, err := installIcon(home)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".vramless", "vramless.png"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.HasPrefix(got, []byte("\x89PNG")) || !bytes.Equal(got, windowsIcon) {
		t.Fatalf("the icon isn't the embedded PNG: %v", err)
	}

	// The same icon is left alone.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := installIcon(home); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("the icon was written again: %v, %v", info, err)
	}

	// Another one is replaced, not written over: a second name keeps the old bytes.
	if err := os.WriteFile(path, []byte("an older icon"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := path + ".stale"
	if err := os.Link(path, stale); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if _, err := installIcon(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, windowsIcon) {
		t.Error("the older icon was not replaced")
	}
	if got, _ := os.ReadFile(stale); string(got) != "an older icon" {
		t.Error("the icon was written over in place")
	}
	if left, _ := filepath.Glob(filepath.Join(home, ".vramless", ".vramless-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}
