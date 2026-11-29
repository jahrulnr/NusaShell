package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestWatcherScheduleAndStartOver(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	w, err := NewWatcher("", "api", enum.WatchCommand, "curl api", t0)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Due(t0) || w.NextRunAt() != t0 {
		t.Fatal("a new watcher is due at once")
	}
	if c := w.Observe(valueobject.WatchResult{Output: "down"}, t0); !c.Fire || w.Status() != enum.WatchFiring || w.FiringSince() != t0 {
		t.Fatalf("failing run = %+v, status %q", c, w.Status())
	}
	if w.Due(t0.Add(4*time.Minute)) || !w.Due(t0.Add(5*time.Minute)) {
		t.Fatal("the next run is one interval after the last")
	}
	// Still failing: fires again, keeps its start.
	if c := w.Observe(valueobject.WatchResult{Output: "down"}, t0.Add(5*time.Minute)); !c.Fire || c.Clear || w.FiringSince() != t0 {
		t.Fatalf("still failing = %+v since %v", c, w.FiringSince())
	}
	// A new target forgets the verdict; the same one does not.
	_ = w.SetCheck(enum.WatchCommand, "curl api")
	if w.Status() != enum.WatchFiring {
		t.Fatal("an unchanged check started over")
	}
	_ = w.SetCheck(enum.WatchCommand, "curl api2")
	if w.Status() != enum.WatchNew || !w.LastRunAt().IsZero() || !w.Due(t0.Add(6*time.Minute)) {
		t.Fatal("a changed check kept its old verdict")
	}
	w.SetEnabled(false)
	if w.Due(t0.Add(time.Hour)) || !w.NextRunAt().IsZero() {
		t.Fatal("an off watcher is never due")
	}
}

func TestWatcherBrokenNeverFires(t *testing.T) {
	w, _ := NewWatcher("", "db", enum.WatchCommand, "pg_isready", time.Now())
	_ = w.SetFire(enum.WatchOnChange, "")
	c := w.Observe(valueobject.WatchResult{Err: "not found"}, time.Now())
	if c.Fire || !c.Broke || w.Status() != enum.WatchBroken {
		t.Fatalf("broken = %+v %q", c, w.Status())
	}
	if c := w.Observe(valueobject.WatchResult{Err: "not found"}, time.Now()); c.Broke {
		t.Fatal("still broken reported as newly broken")
	}
	// Mended: the first good run is the baseline, not a change.
	if c := w.Observe(valueobject.WatchResult{Passed: true, Output: "v1"}, time.Now()); !c.Mended || c.Fire {
		t.Fatalf("mended = %+v", c)
	}
}
