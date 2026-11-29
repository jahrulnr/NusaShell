package service

import (
	"errors"
	"testing"
)

func TestNotificationCategoryPolicy(t *testing.T) {
	tests := []struct {
		category    NotificationCategory
		replaceable bool
		protected   bool
	}{
		{CategoryReplyReady, true, false},
		{CategoryApproval, false, true},
		{CategoryTurnFailed, false, true},
		{CategoryAutomation, false, false},
		{CategoryUpdate, false, false},
		{CategoryBossReport, false, false},
		{CategoryBossUrgent, false, true},
		{CategoryTest, false, false},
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

func TestNotificationValidation(t *testing.T) {
	valid := []Notification{
		{Category: CategoryReplyReady, Key: "reply-ready:c_1"},
		{Category: CategoryApproval, Key: "approval:apr_1:epoch:1"},
		{Category: CategoryTurnFailed, Key: "turn-failed:c_1:epoch:2"},
		{Category: CategoryAutomation, Key: "automation:epoch:3"},
		{Category: CategoryUpdate, Key: "update:1.2.3:epoch:4"},
		{Category: CategoryBossReport, Key: "boss-report:epoch:5"},
		{Category: CategoryBossUrgent, Key: "boss-urgent:epoch:6"},
		{Category: CategoryTest, Key: "test:epoch:7"},
	}
	for _, n := range valid {
		if err := n.Validate(); err != nil {
			t.Errorf("valid %s notification rejected: %v", n.Category, err)
		}
	}

	invalid := []Notification{
		{Category: "", Key: "test:epoch:1"},
		{Category: NotificationCategory("reply-ready"), Key: "test:epoch:1"},
		{Category: CategoryReplyReady, Key: ""},
		{Category: CategoryApproval, Key: " \t\n"},
		{Category: CategoryReplyReady, Key: "reply-ready:"},
		{Category: CategoryReplyReady, Key: "reply-ready: \t"},
		{Category: CategoryReplyReady, Key: "reply_ready:c_1"},
		{Category: CategoryReplyReady, Key: "prefix:reply-ready:c_1"},
	}
	for _, n := range invalid {
		if err := n.Validate(); !errors.Is(err, ErrInvalidNotification) {
			t.Errorf("invalid %s/%q error = %v, want ErrInvalidNotification", n.Category, n.Key, err)
		}
	}
}

func TestPresentationDoesNotDetermineNotificationPolicy(t *testing.T) {
	n := Notification{
		Title: "Approval needed", Body: "reply-ready:c_1", Urgency: UrgencyCritical,
		Icon: "dialog-error", Category: CategoryAutomation, Key: "automation:epoch:1",
	}
	if n.Category.Replaceable() || n.Category.Protected() {
		t.Fatalf("presentation changed category policy: %+v", n)
	}
	if err := n.Validate(); err != nil {
		t.Fatalf("valid category/key rejected because of presentation: %v", err)
	}
}
