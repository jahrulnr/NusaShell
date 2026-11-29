package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestWatcherScheduleAndStartOver(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	w, err := NewWatcher("", "api", enum.WatchTCP, "127.0.0.1:5432", t0)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Due(t0) || w.NextRunAt() != t0 {
		t.Fatal("a new watcher is due at once")
	}
	if c := w.Observe(valueobject.WatchResult{Output: "connection refused"}, t0); !c.Fire || w.Status() != enum.WatchFiring || w.FiringSince() != t0 {
		t.Fatalf("failing run = %+v, status %q", c, w.Status())
	}
	if w.Due(t0.Add(4*time.Minute)) || !w.Due(t0.Add(5*time.Minute)) {
		t.Fatal("the next run is one interval after the last")
	}
	// Still failing: fires again, keeps its start.
	if c := w.Observe(valueobject.WatchResult{Output: "connection refused"}, t0.Add(5*time.Minute)); !c.Fire || c.Clear || w.FiringSince() != t0 {
		t.Fatalf("still failing = %+v since %v", c, w.FiringSince())
	}
	// A new target forgets the verdict; the same one does not.
	_ = w.SetCheck(enum.WatchTCP, "127.0.0.1:5432")
	if w.Status() != enum.WatchFiring {
		t.Fatal("an unchanged check started over")
	}
	_ = w.SetCheck(enum.WatchTCP, "127.0.0.1:5433")
	if w.Status() != enum.WatchNew || !w.LastRunAt().IsZero() || !w.Due(t0.Add(6*time.Minute)) {
		t.Fatal("a changed check kept its old verdict")
	}
	w.SetEnabled(false)
	if w.Due(t0.Add(time.Hour)) || !w.NextRunAt().IsZero() {
		t.Fatal("an off watcher is never due")
	}
}

func TestWatcherBrokenNeverFires(t *testing.T) {
	w, _ := NewWatcher("", "db", enum.WatchTCP, "db.internal:5432", time.Now())
	_ = w.SetFire(enum.WatchOnChange, "")
	c := w.Observe(valueobject.WatchResult{Err: "lookup db.internal: no such host"}, time.Now())
	if c.Fire || !c.Broke || w.Status() != enum.WatchBroken {
		t.Fatalf("broken = %+v %q", c, w.Status())
	}
	if c := w.Observe(valueobject.WatchResult{Err: "lookup db.internal: no such host"}, time.Now()); c.Broke {
		t.Fatal("still broken reported as newly broken")
	}
	// Mended: the first good run is the baseline, not a change.
	if c := w.Observe(valueobject.WatchResult{Passed: true, Output: "connected"}, time.Now()); !c.Mended || c.Fire {
		t.Fatalf("mended = %+v", c)
	}
}

func TestWatcherCheckTargetsAreClosed(t *testing.T) {
	now := time.Now()
	for _, target := range []string{"localhost:1", "127.0.0.1:65535", "[::1]:443", "db.internal:5432"} {
		if _, err := NewWatcher("", "api", enum.WatchTCP, target, now); err != nil {
			t.Errorf("TCP target %q: %v", target, err)
		}
	}
	for _, target := range []string{"", "localhost", ":80", "localhost:0", "localhost:65536", "localhost:-1",
		"localhost:+80", "localhost:80x", "::1:80", "https://example.com", "bad host:80", "host/path:80"} {
		if _, err := NewWatcher("", "api", enum.WatchTCP, target, now); err == nil {
			t.Errorf("TCP target %q was accepted", target)
		}
	}
	for _, target := range []string{"http://example.com/health", "https://example.com:8443/health"} {
		if _, err := NewWatcher("", "site", enum.WatchURL, target, now); err != nil {
			t.Errorf("URL target %q: %v", target, err)
		}
	}
	for _, target := range []string{"", "/health", "ftp://example.com", "http://", "http:example.com"} {
		if _, err := NewWatcher("", "site", enum.WatchURL, target, now); err == nil {
			t.Errorf("URL target %q was accepted", target)
		}
	}
	for _, check := range []enum.WatchCheck{enum.WatchCommand, "path", "systemd"} {
		if _, ok := enum.ParseWatchCheck(string(check)); ok {
			t.Errorf("ParseWatchCheck(%q) accepted an unsupported kind", check)
		}
		if _, err := NewWatcher("", "bad", check, "https://example.com", now); check != enum.WatchCommand && err == nil {
			t.Errorf("NewWatcher accepted check %q", check)
		}
	}
}

func TestLegacyCommandWatcherIsUnsupportedAndInert(t *testing.T) {
	created := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	w, err := NewWatcher("", "old", enum.WatchCommand, "printf old > proof.txt", created)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Unsupported() || w.Enabled() || w.Status() != enum.WatchUnsupported || w.Detail() != UnsupportedWatchDetail {
		t.Fatalf("legacy = enabled %v, status %q, detail %q", w.Enabled(), w.Status(), w.Detail())
	}
	w.SetEnabled(true)
	_ = w.SetFire(enum.WatchOnChange, "")
	w.RestoreWatcherState(true, enum.WatchFiring, "old output", "old-digest", created.Add(time.Hour), created.Add(time.Hour), created, created.Add(time.Hour))
	if w.Enabled() || !w.Unsupported() || w.Status() != enum.WatchUnsupported || w.Detail() != UnsupportedWatchDetail ||
		!w.LastRunAt().IsZero() || !w.FiringSince().IsZero() || w.Digest() != "" || w.NextRunAt() != (time.Time{}) {
		t.Fatalf("restored legacy retained executable/runtime state: %+v", w)
	}
	if w.Due(created.Add(24 * time.Hour)) {
		t.Fatal("a legacy command watcher is due")
	}
	if c := w.Observe(valueobject.WatchResult{Passed: true, Output: "connected"}, created.Add(24*time.Hour)); c != (WatchChange{}) {
		t.Fatalf("legacy observe = %+v, want no change", c)
	}
	if err := w.SetCheck(enum.WatchTCP, "127.0.0.1:5432"); err == nil {
		t.Fatal("a legacy command watcher was edited in place")
	}
	if w.Target() != "printf old > proof.txt" || !w.CreatedAt().Equal(created) || !w.UpdatedAt().Equal(created.Add(time.Hour)) {
		t.Fatalf("legacy metadata changed: target %q, created %v, updated %v", w.Target(), w.CreatedAt(), w.UpdatedAt())
	}
}
