package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/momoElbn/vramless/internal/notify"
)

// newNotifyTestCmd is `vramless notify-test`: it shows the two notifications
// the gateway sends, so the desktop side can be checked without AWS or a GPU.
func newNotifyTestCmd(env cloudEnv) *cobra.Command {
	return &cobra.Command{
		Use:    "notify-test",
		Short:  "Show the gateway's two desktop notifications",
		Hidden: true,
		Args:   cobra.NoArgs,
		Long: `Shows the notification the gateway sends when the GPU is ready and the one it
sends when AWS reclaims the GPU, the way the gateway shows them. On macOS the
first one makes macOS ask whether Vramless may send notifications: allow it,
or turn it on later in System Settings > Notifications. On Linux it needs
notify-send (libnotify). On Windows it needs Windows PowerShell, and Settings >
System > Notifications turns Vramless on or off. Nothing is created or changed in
AWS.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			n := notify.New(env.goos, env.notifyRun)
			out := cmd.OutOrStdout()
			failed := false
			unavailable := "this system can't show desktop notifications"
			hint := "If you saw no banner, check Do Not Disturb and System Settings > Notifications."
			if env.goos == "linux" {
				unavailable = "notify-send isn't on your PATH: install notify-send (the package is libnotify-bin on Debian and Ubuntu, libnotify on Fedora and Arch)"
				hint = "If you saw no banner, check Do Not Disturb and your desktop's notification settings."
			}
			if env.goos == "windows" {
				unavailable = "Windows PowerShell (powershell.exe) isn't on your PATH, and Vramless needs it to show notifications"
				hint = "If you saw no banner, check Do Not Disturb and Vramless in Settings > System > Notifications."
			}
			for _, m := range []struct{ name, title, body string }{
				{"GPU ready", notify.GPUReadyTitle, notify.GPUReadyMessage},
				{"AWS reclaimed the GPU", notify.ReclaimedTitle, notify.ReclaimedBody("Amazon Bedrock")},
			} {
				fmt.Fprintf(out, "Showing %q ... ", m.name)
				err := n.Notify(context.Background(), m.title, m.body)
				switch {
				case err == nil:
					fmt.Fprintln(out, "sent")
				case errors.Is(err, notify.ErrUnavailable):
					fmt.Fprintln(out, unavailable)
					failed = true
				default:
					fmt.Fprintln(out, "failed:", err)
					failed = true
				}
			}
			if failed {
				return errors.New("a notification was not shown")
			}
			fmt.Fprintln(out, "Both were handed to the desktop.", hint)
			return nil
		},
	}
}
