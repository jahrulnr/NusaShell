package valueobject

import (
	"testing"
	"time"
)

func TestCronScheduleRefusesBadInput(t *testing.T) {
	for _, c := range []struct{ expr, zone string }{
		{"0 9 * *", "UTC"},            // four fields
		{"0 9 * * * *", "UTC"},        // six fields
		{"61 9 * * *", "UTC"},         // minute out of range
		{"0 9 * * *", "Mars/Olympus"}, // unknown zone
		{"0 9 * * *", ""},
		{"0 0 30 2 *", "UTC"}, // Feb 30 never fires
	} {
		if _, err := NewCronSchedule(c.expr, c.zone); err == nil {
			t.Errorf("%q in %q must be refused", c.expr, c.zone)
		}
	}
	if _, err := NewCronSchedule("*/15  9-17 * * 1-5", "Asia/Jakarta"); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookScheduleNeverFiresOnAClock(t *testing.T) {
	if _, err := NewWebhookSchedule(""); err == nil {
		t.Fatal("an empty zone must be refused")
	}
	if _, err := NewWebhookSchedule("Mars/Olympus"); err == nil {
		t.Fatal("an unknown zone must be refused")
	}
	s, err := NewWebhookSchedule("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind() != ScheduleWebhook || s.Zone() != "Asia/Jakarta" {
		t.Fatalf("schedule = %+v", s)
	}
	if next := s.Next(timeNow()); !next.IsZero() {
		t.Fatalf("a webhook has no clock firing, got %v", next)
	}
	again, err := NewWebhookSchedule("Asia/Jakarta")
	if err != nil || !s.Same(again) {
		t.Fatalf("same webhook schedule: %v %v", again, err)
	}
}

func timeNow() time.Time { return time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC) }
