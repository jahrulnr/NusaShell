package service

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNotificationValidation(t *testing.T) {
	valid := []Notification{
		{Category: enum.NotificationReplyReady, Key: "reply-ready"},
		{Category: enum.NotificationApproval, Key: "approval:apr_1:epoch:1"},
		{Category: enum.NotificationTurnFailed, Key: "turn-failed:c_1:epoch:2"},
		{Category: enum.NotificationAutomation, Key: "automation"},
		{Category: enum.NotificationUpdate, Key: "update"},
		{Category: enum.NotificationBossReport, Key: "boss-report"},
		{Category: enum.NotificationBossUrgent, Key: "boss-urgent:epoch:6"},
		{Category: enum.NotificationTest, Key: "test:epoch:7"},
	}
	for _, n := range valid {
		if err := n.Validate(); err != nil {
			t.Errorf("valid %s notification rejected: %v", n.Category, err)
		}
	}

	invalid := []Notification{
		{Category: "", Key: "test:epoch:1"},
		{Category: enum.NotificationCategory("reply-ready"), Key: "test:epoch:1"},
		{Category: enum.NotificationReplyReady, Key: ""},
		{Category: enum.NotificationApproval, Key: " \t\n"},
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
		Icon: "dialog-error", Category: enum.NotificationAutomation, Key: "automation",
	}
	if !n.Category.Replaceable() || n.Category.Protected() {
		t.Fatalf("presentation changed category policy: %+v", n)
	}
	if err := n.Validate(); err != nil {
		t.Fatalf("valid category/key rejected because of presentation: %v", err)
	}
}
