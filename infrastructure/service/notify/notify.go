// Package notify shows desktop notifications on the host: notify-send or a
// gdbus call on Linux and BSD, osascript on macOS, a PowerShell toast on
// Windows. Detect picks the backend; a host without one gets a sender
// that reports itself unavailable.
package notify

import (
	"context"
	"errors"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// commandRunner is the process boundary used by platform senders. Production
// wiring supplies the platform runner; tests exercise the same constructors
// without a desktop or a platform runtime.
type commandRunner func(ctx context.Context, bin string, args ...string) ([]byte, error)

// lookPath resolves desktop tools on the login PATH reconstructed at launch
// time; a service otherwise keeps the PATH snapshot from its own start.
var lookPath = system.LookPath

// loginEnviron is the environment desktop helper processes inherit.
func loginEnviron(environ []string) []string { return system.LoginEnviron(environ) }

// Detect returns the platform backend. appName labels the notifications and
// iconPath is the PNG every one carries, so none shows the system's stock
// icon; empty leaves the icon to the system. macOS shows what osascript is,
// since a notification there takes its icon from the app that sends it.
func Detect(appName, iconPath string) dservice.Notifier { return platformSender(appName, iconPath) }

// none is the sender on hosts without a notification backend.
type none struct{ reason string }

func (n none) Name() string    { return "none" }
func (n none) Available() bool { return false }
func (n none) Reason() string  { return n.reason }
func (n none) Notify(_ context.Context, notification dservice.Notification) (dservice.NotificationReceipt, error) {
	if err := notification.Validate(); err != nil {
		return dservice.NotificationReceipt{}, err
	}
	return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnknown}, errors.New(n.reason)
}
