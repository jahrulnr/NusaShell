package service

import (
	"context"
	"errors"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Urgency ranks a desktop notification. Backends without urgency ignore it.
type Urgency string

const (
	UrgencyLow      Urgency = "low"
	UrgencyNormal   Urgency = "normal"
	UrgencyCritical Urgency = "critical"
)

// ErrInvalidNotification reports an unknown category or an identity that
// does not satisfy the notification contract.
var ErrInvalidNotification = errors.New("invalid notification")

// Notification is one desktop notification. Icon optionally overrides the
// backend's app icon with a platform icon name or an absolute image path;
// backends that cannot show one ignore it. Key is an opaque logical identity,
// never an OS handle.
type Notification struct {
	Title    string
	Body     string
	Urgency  Urgency
	Icon     string
	Category enum.NotificationCategory
	Key      string
}

// Validate checks that the category is one the vocabulary names and that the
// logical identity is present. The key's shape is the producer's business:
// application/notify owns how each category is identified, and a second table
// here could only disagree with it.
func (n Notification) Validate() error {
	if _, ok := enum.ParseNotificationCategory(string(n.Category)); !ok {
		return ErrInvalidNotification
	}
	if strings.TrimSpace(n.Key) == "" {
		return ErrInvalidNotification
	}
	return nil
}

// ReplacementOutcome describes what the backend could establish about a
// logical notification's replacement.
type ReplacementOutcome string

const (
	ReplacementFresh       ReplacementOutcome = "fresh"
	ReplacementReplaced    ReplacementOutcome = "replaced"
	ReplacementUnsupported ReplacementOutcome = "unsupported"
	ReplacementUnknown     ReplacementOutcome = "unknown"
)

// NotificationReceipt carries process-local backend evidence. OSID is a
// freedesktop numeric ID only; it is zero on Windows, macOS, and Unix paths
// where replacement cannot be verified.
type NotificationReceipt struct {
	OSID        uint32
	Replacement ReplacementOutcome
}

// Notifier shows notifications on the desktop of the machine NusaShell
// runs on.
type Notifier interface {
	// Name identifies the backend: "notify-send", "gdbus", "osascript",
	// "powershell", or "none".
	Name() string
	// Available reports whether a notification can be shown now — false
	// on a headless host.
	Available() bool
	// Reason says why Available is false.
	Reason() string
	Notify(ctx context.Context, n Notification) (NotificationReceipt, error)
}
