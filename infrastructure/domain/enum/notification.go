package enum

// NotificationCategory classifies the source of a desktop notification,
// independently of its presentation. Routine categories may replace an earlier
// desktop item; protected categories always stand alone. It is the vocabulary
// the config file reads (notifications.events.<name>) and the one the notify
// application writes into every notification.
type NotificationCategory string

const (
	NotificationReplyReady     NotificationCategory = "reply_ready"
	NotificationApproval       NotificationCategory = "approval"
	NotificationTurnFailed     NotificationCategory = "turn_failed"
	NotificationAutomation     NotificationCategory = "automation"
	NotificationUpdate         NotificationCategory = "update"
	NotificationBossReport     NotificationCategory = "boss_report"
	NotificationBossUrgent     NotificationCategory = "boss_urgent"
	NotificationContactRequest NotificationCategory = "contact_request"
	NotificationTest           NotificationCategory = "test"
)

func (c NotificationCategory) String() string { return string(c) }

// NotificationCategories lists the closed set in the order the Settings page
// renders it.
func NotificationCategories() []NotificationCategory {
	return []NotificationCategory{
		NotificationReplyReady, NotificationApproval, NotificationTurnFailed, NotificationAutomation,
		NotificationUpdate, NotificationBossReport, NotificationBossUrgent, NotificationContactRequest, NotificationTest,
	}
}

// ParseNotificationCategory reads one category name, reporting false for
// anything outside the closed set.
func ParseNotificationCategory(v string) (NotificationCategory, bool) {
	for _, c := range NotificationCategories() {
		if string(c) == v {
			return c, true
		}
	}
	return "", false
}

// Replaceable reports whether this category participates in routine desktop
// replacement. Platform support is decided by the adapter.
func (c NotificationCategory) Replaceable() bool {
	switch c {
	case NotificationReplyReady, NotificationAutomation, NotificationUpdate, NotificationBossReport:
		return true
	default:
		return false
	}
}

// Protected reports whether application policy must preserve this delivery
// independently: no coalescing, replacement, cap, room mute, expiry, or close.
func (c NotificationCategory) Protected() bool {
	switch c {
	case NotificationApproval, NotificationTurnFailed, NotificationBossUrgent:
		return true
	default:
		return false
	}
}
