package entity

import (
	"testing"
	"time"
)

func TestAutomationRunEvent(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	run, err := NewAutomationRun("au_1", now, now)
	if err != nil {
		t.Fatal(err)
	}
	run.SetEvent("  pull_request.opened  ")
	if run.Event() != "pull_request.opened" {
		t.Fatalf("event = %q", run.Event())
	}
	restored := RestoreAutomationRun("run_1", "au_1", now, now, time.Time{}, "", "push", run.Status(), "", false, false, "", "", "")
	if restored.Event() != "push" {
		t.Fatalf("restored event = %q", restored.Event())
	}
}
