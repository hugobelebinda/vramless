package notify

import (
	"bytes"
	_ "embed" // the icon
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unicode/utf16"

	"github.com/momoElbn/vramless/internal/private"
)

// Windows shows a notification (a "toast") under the name and icon of an
// AppUserModelID. Vramless registers its own, for the current user, and shows the
// toast through Windows PowerShell, which every Windows 11 has and which reaches
// the notification API without CGO (PLAN.md, Phase 11E).

// windowsIcon is the 256 px image of macos/Vramless.app's icon.
//
//go:embed windows/vramless.png
var windowsIcon []byte

const (
	// appID is Vramless's AppUserModelID; windowsToast names it too.
	appID = "Vramless.Gateway"
	// appIDKey is where it is registered, under HKEY_CURRENT_USER.
	appIDKey = `Software\Classes\AppUserModelId\` + appID

	toastTitleEnv = "VRAMLESS_TOAST_TITLE"
	toastBodyEnv  = "VRAMLESS_TOAST_BODY"

	// windowsTimeout is longer than commandTimeout: PowerShell can take several
	// seconds to start the first time after a boot.
	windowsTimeout = 20 * time.Second
)

// windowsToast shows one toast. It is fixed: the text comes from the environment
// and goes into the toast as XML text nodes, so none of it is ever parsed as
// PowerShell or as XML.
//
// It calls no cmdlet, only .NET and Windows types: cmdlets live in modules, and a
// PSModulePath inherited from PowerShell 7 can keep Windows PowerShell from
// loading its own.
//
// Show says nothing when notifications are turned off, so the script asks
// afterwards. Asking can itself fail for an ID Windows has only just met; the toast
// was handed over by then, so that isn't an error.
const windowsToast = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
  [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
  $null = [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime]
  $null = [Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType = WindowsRuntime]
  $null = [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom, ContentType = WindowsRuntime]
  $xml = [Windows.Data.Xml.Dom.XmlDocument]::new()
  $xml.LoadXml('<toast><visual><binding template="ToastGeneric"><text></text><text></text></binding></visual></toast>')
  $text = $xml.GetElementsByTagName('text')
  $null = $text.Item(0).AppendChild($xml.CreateTextNode($env:VRAMLESS_TOAST_TITLE))
  $null = $text.Item(1).AppendChild($xml.CreateTextNode($env:VRAMLESS_TOAST_BODY))
  $notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Vramless.Gateway')
  $notifier.Show([Windows.UI.Notifications.ToastNotification]::new($xml))
  $setting = 'Enabled'
  try { $setting = [string]$notifier.Setting } catch { }
  if ($setting.StartsWith('Disabled')) {
    throw "Windows has notifications turned off for Vramless ($setting): see Settings > System > Notifications"
  }
} catch {
  [Console]::Error.WriteLine($_.Exception.Message)
  exit 1
}
`

// encodeCommand is what powershell.exe's -EncodedCommand reads: the script in
// UTF-16LE, in base64.
func encodeCommand(script string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// windowsNotifier shows a toast with run. A nil run is the binary's: only then is
// Vramless registered with Windows, so a test never writes to the registry.
func windowsNotifier(run RunFunc) Notifier {
	c := command{
		run:     run,
		name:    "powershell.exe",
		timeout: windowsTimeout,
		args: func(string, string) []string {
			return []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodeCommand(windowsToast)}
		},
		env: func(title, body string) []string {
			return []string{toastTitleEnv + "=" + title, toastBodyEnv + "=" + body}
		},
	}
	if run == nil {
		c.run, c.prepare = Exec, registerVramless
	}
	return c
}

// registerVramless gives the toasts Vramless's name and icon. It runs before every
// notification: it is quick, and it repairs what was deleted in the meantime.
func registerVramless() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	icon, err := installIcon(home)
	if err != nil {
		return fmt.Errorf("write the notification icon: %w", err)
	}
	if err := registerAppID(appIDKey, icon); err != nil {
		return fmt.Errorf("register Vramless for notifications: %w", err)
	}
	return nil
}

// installIcon writes the icon to ~/.vramless/vramless.png, unless it is there
// already, and returns its path.
func installIcon(home string) (string, error) {
	dir := filepath.Join(home, ".vramless")
	path := filepath.Join(dir, "vramless.png")
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, windowsIcon) {
		return path, nil
	}
	if err := private.MkdirAll(dir); err != nil {
		return "", err
	}
	return path, writeAtomic(path, windowsIcon, 0o600)
}
