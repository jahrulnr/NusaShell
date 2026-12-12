package enum

import (
	"slices"
	"testing"
)

func TestNotificationCategoryPolicy(t *testing.T) {
	tests := []struct {
		category    NotificationCategory
		replaceable bool
		protected   bool
	}{
		{NotificationReplyReady, true, false},
		{NotificationApproval, false, true},
		{NotificationTurnFailed, false, true},
		{NotificationAutomation, true, false},
		{NotificationUpdate, true, false},
		{NotificationBossReport, true, false},
		{NotificationBossUrgent, false, true},
		{NotificationTest, false, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.category), func(t *testing.T) {
			if got := tt.category.Replaceable(); got != tt.replaceable {
				t.Fatalf("Replaceable() = %v, want %v", got, tt.replaceable)
			}
			if got := tt.category.Protected(); got != tt.protected {
				t.Fatalf("Protected() = %v, want %v", got, tt.protected)
			}
		})
	}
}

func TestParseNotificationCategory(t *testing.T) {
	want := []NotificationCategory{
		NotificationReplyReady, NotificationApproval, NotificationTurnFailed, NotificationAutomation,
		NotificationUpdate, NotificationBossReport, NotificationBossUrgent, NotificationContactRequest, NotificationTest,
	}
	if got := NotificationCategories(); !slices.Equal(got, want) {
		t.Fatalf("NotificationCategories() = %v, want %v", got, want)
	}
	for _, c := range want {
		got, ok := ParseNotificationCategory(string(c))
		if !ok || got != c {
			t.Errorf("ParseNotificationCategory(%q) = %q, %v, want %q, true", string(c), got, ok, c)
		}
	}
	for _, v := range []string{"reply-ready", ""} {
		if got, ok := ParseNotificationCategory(v); ok {
			t.Errorf("ParseNotificationCategory(%q) = %q, true, want false", v, got)
		}
	}
}
