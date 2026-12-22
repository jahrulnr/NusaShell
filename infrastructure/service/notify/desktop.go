package notify

import (
	"context"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ViaDesktop routes each notification through the NusaShell Desktop shell
// first — on macOS a notification takes its name and icon from the app that
// sends it, and only Desktop is the NusaShell app there. desktop reports
// false when no Desktop is connected; then, or when Desktop fails, fallback
// sends it.
func ViaDesktop(fallback dservice.Notifier, desktop func(context.Context, dservice.Notification) (bool, error)) dservice.Notifier {
	return viaDesktop{fallback: fallback, desktop: desktop}
}

type viaDesktop struct {
	fallback dservice.Notifier
	desktop  func(context.Context, dservice.Notification) (bool, error)
}

func (v viaDesktop) Name() string    { return "desktop+" + v.fallback.Name() }
func (v viaDesktop) Available() bool { return true }
func (v viaDesktop) Reason() string  { return "" }

func (v viaDesktop) Notify(ctx context.Context, n dservice.Notification) (dservice.NotificationReceipt, error) {
	if err := n.Validate(); err != nil {
		return dservice.NotificationReceipt{}, err
	}
	shown, err := v.desktop(ctx, n)
	if err == nil && shown {
		return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnsupported}, nil
	}
	return v.fallback.Notify(ctx, n)
}
