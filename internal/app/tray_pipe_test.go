//go:build !windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScreenOf(t *testing.T) {
	got := screenOf("HOME=/home/me\nDISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\nPATH=/bin\nXAUTHORITY=/run/user/1000/x\n")
	if want := []string{"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0", "XAUTHORITY=/run/user/1000/x"}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// The icon's program hears the text, and says what was chosen.
func TestTrayTalksToItsProgram(t *testing.T) {
	dir := t.TempDir()
	// On macOS a program in a bundle is started as it is; elsewhere any is.
	program := filepath.Join(dir, "Vramless.app", "Contents", "MacOS", "Vramless")
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$1\" = --tray ] || exit 3\nread line\necho \"$line\" > " + filepath.Join(dir, "heard") + "\necho '{\"do\":\"open\"}'\necho '{\"do\":\"off\"}'\ncat > /dev/null\ntouch " + filepath.Join(dir, "ended") + "\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil { //nolint:gosec // G306: a program
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	w := NewWindow(WindowOptions{Program: program, CLI: "/x/vramless", Home: dir})
	text, chosen := make(chan string, 1), make(chan string, 2)
	text <- "laptop is connected"
	ctx, cancel := context.WithCancel(t.Context())
	ran := make(chan error, 1)
	go func() {
		ran <- w.Tray(ctx, TrayMenu{Text: text, Open: func() { chosen <- "open" }, Off: func() { chosen <- "off" }})
	}()
	got := []string{<-chosen, <-chosen}
	if slices.Sort(got); !slices.Equal(got, []string{"off", "open"}) {
		t.Errorf("chosen: %v", got)
	}
	cancel()
	select {
	case err := <-ran:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the icon's program goes on")
	}
	if heard, _ := os.ReadFile(filepath.Join(dir, "heard")); strings.TrimSpace(string(heard)) != `{"tray":"laptop is connected"}` {
		t.Errorf("it heard %q", heard)
	}
	if _, err := os.Stat(filepath.Join(dir, "ended")); err != nil {
		t.Error("it was killed, not told to end")
	}

	// One that can't: the reason comes back.
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho 'no tray here' >&2\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: as above
		t.Fatal(err)
	}
	if err := w.Tray(t.Context(), TrayMenu{Text: text}); err == nil || err.Error() != "no tray here" {
		t.Errorf("without a tray: %v", err)
	}
}
