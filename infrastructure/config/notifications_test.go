package config

import (
	"strings"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Desktop defaults on, the sidekick rule defaults off, and every event
// category reads on while events is absent — silence is always a choice.
func TestNotificationsDefaults(t *testing.T) {
	c := NewConfig().Notifications
	if !c.DesktopOn() || c.SidekickOn() {
		t.Fatalf("defaults: desktop=%q sidekick=%q", c.Desktop, c.Sidekick)
	}
	for _, category := range []string{
		"reply_ready", "approval", "turn_failed", "automation", "update",
		"boss_report", "boss_urgent", "contact_request", "test",
	} {
		if !c.EventOn(category) {
			t.Fatalf("events absent: %s reads off", category)
		}
	}
}

// One category can be switched off while the rest stay on; the file's own
// vocabulary is the only one admitted.
func TestNotificationsEvents(t *testing.T) {
	c, err := Validate([]byte(`{"notifications":{"events":{"approval":"off","update":"off"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Notifications.EventOn("approval") || c.Notifications.EventOn("update") {
		t.Fatal("a switched-off category still reads on")
	}
	if !c.Notifications.EventOn("reply_ready") || !c.Notifications.EventOn("turn_failed") {
		t.Fatal("an unnamed category must stay on")
	}
}

func TestNotificationsEventsRefuseUnknownKeysAndBadValues(t *testing.T) {
	if _, err := Validate([]byte(`{"notifications":{"events":{"reply-ready":"off"}}}`)); err == nil ||
		!strings.Contains(apperror.As(err).Caused(), `"reply-ready"`) || !strings.Contains(apperror.As(err).Caused(), "not a notification category") {
		t.Fatalf("unknown key: %v", err)
	}
	if _, err := Validate([]byte(`{"notifications":{"events":{"approval":"silent"}}}`)); err == nil ||
		!strings.Contains(apperror.As(err).Caused(), `"approval"`) {
		t.Fatalf("bad value must name the key: %v", err)
	}
}

func TestNotificationsSidekickVocabulary(t *testing.T) {
	if _, err := Validate([]byte(`{"notifications":{"sidekick":"on"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := Validate([]byte(`{"notifications":{"sidekick":"yes"}}`)); err == nil ||
		!strings.Contains(apperror.As(err).Caused(), "notifications.sidekick") {
		t.Fatal("sidekick outside on|off accepted")
	}
}
