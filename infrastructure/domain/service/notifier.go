package service

import (
	"context"
	"errors"
	"strings"
)

// Urgency ranks a desktop notification. Backends without urgency ignore it.
type Urgency string

const (
	UrgencyLow      Urgency = "low"
	UrgencyNormal   Urgency = "normal"
	UrgencyCritical Urgency = "critical"
)

// NotificationCategory classifies the source event, independently of its
// presentation. Routine categories may replace an earlier desktop item;
// protected categories always stand alone.
type NotificationCategory string

const (
	CategoryReplyReady     NotificationCategory = "reply_ready"
	CategoryApproval       NotificationCategory = "approval"
	CategoryTurnFailed     NotificationCategory = "turn_failed"
	CategoryAutomation     NotificationCategory = "automation"
	CategoryUpdate         NotificationCategory = "update"
	CategoryBossReport     NotificationCategory = "boss_report"
	CategoryBossUrgent     NotificationCategory = "boss_urgent"
	CategoryContactRequest NotificationCategory = "contact_request"
	CategoryTest           NotificationCategory = "test"
)

// NotificationCategories lists the closed set in the order the Settings page
// renders it.
func NotificationCategories() []NotificationCategory {
	return []NotificationCategory{
		CategoryReplyReady, CategoryApproval, CategoryTurnFailed, CategoryAutomation,
		CategoryUpdate, CategoryBossReport, CategoryBossUrgent, CategoryContactRequest, CategoryTest,
	}
}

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
	Category NotificationCategory
	Key      string
}

// Validate checks the category and logical identity before an adapter calls
// the operating system.
func (n Notification) Validate() error {
	switch n.Category {
	case CategoryReplyReady, CategoryApproval, CategoryTurnFailed, CategoryAutomation,
		CategoryUpdate, CategoryBossReport, CategoryBossUrgent, CategoryContactRequest, CategoryTest:
	default:
		return ErrInvalidNotification
	}
	if strings.TrimSpace(n.Key) == "" {
		return ErrInvalidNotification
	}
	switch n.Category {
	case CategoryReplyReady:
		if n.Key != "reply-ready" {
			return ErrInvalidNotification
		}
	case CategoryAutomation:
		if n.Key != "automation" {
			return ErrInvalidNotification
		}
	case CategoryUpdate:
		if n.Key != "update" {
			return ErrInvalidNotification
		}
	case CategoryBossReport:
		if n.Key != "boss-report" {
			return ErrInvalidNotification
		}
	}
	return nil
}

// Replaceable reports whether this category participates in routine desktop
// replacement. Platform support is decided by the adapter.
func (c NotificationCategory) Replaceable() bool {
	switch c {
	case CategoryReplyReady, CategoryAutomation, CategoryUpdate, CategoryBossReport:
		return true
	default:
		return false
	}
}

// Protected reports whether application policy must preserve this delivery
// independently: no coalescing, replacement, cap, room mute, expiry, or close.
func (c NotificationCategory) Protected() bool {
	switch c {
	case CategoryApproval, CategoryTurnFailed, CategoryBossUrgent:
		return true
	default:
		return false
	}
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
