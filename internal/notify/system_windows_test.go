//go:build windows

package notify

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestRegisterAppID(t *testing.T) {
	key := `Software\Classes\AppUserModelId\Vramless.Test.` + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.Cleanup(func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
			t.Errorf("delete the test key: %v", err)
		}
	})
	// The second registration replaces the first: the home directory can move.
	for _, icon := range []string{`C:\old\vramless.png`, `C:\Users\A B\.vramless\vramless.png`} {
		if err := registerAppID(key, icon); err != nil {
			t.Fatal(err)
		}
		k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"DisplayName": "Vramless", "IconUri": icon} {
			if got, _, err := k.GetStringValue(name); err != nil || got != want {
				t.Errorf("%s = %q (%v), want %q", name, got, err, want)
			}
		}
		if err := k.Close(); err != nil {
			t.Error(err)
		}
	}
}

// PowerShell can read the script. It is parsed and not run: a test shows nothing.
func TestPowerShellParsesTheToastScript(t *testing.T) {
	out, err := Exec(t.Context(), []string{"VRAMLESS_TEST_SCRIPT=" + windowsToast}, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-Command", "$null = [ScriptBlock]::Create($env:VRAMLESS_TEST_SCRIPT)")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
