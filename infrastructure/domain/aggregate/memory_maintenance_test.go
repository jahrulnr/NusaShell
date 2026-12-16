package aggregate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func maintAt(t *testing.T, v string) valueobject.DailyTime {
	t.Helper()
	d, err := valueobject.ParseDailyTime(v)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMemoryMaintenanceDue(t *testing.T) {
	at := maintAt(t, "03:00")
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	m := NewMemoryMaintenance()
	if m.Status() != enum.MaintenanceNever || !m.LastOKAt().IsZero() || m.AttemptedDay() != "" {
		t.Fatalf("new state %+v", m)
	}
	if m.Due(day.Add(2*time.Hour), at) {
		t.Fatal("due before the scheduled time")
	}
	if !m.Due(day.Add(3*time.Hour), at) {
		t.Fatal("not due at the scheduled time")
	}
	// An attempt for today answers not due, however the day ends.
	m.Attempt(day.Add(3 * time.Hour))
	if m.Due(day.Add(5*time.Hour), at) || m.Due(day.Add(23*time.Hour), at) {
		t.Fatal("due again the same day after an attempt")
	}
	if !m.Due(day.AddDate(0, 0, 1).Add(3*time.Hour), at) {
		t.Fatal("not due the next day")
	}
}

func TestMemoryMaintenanceFinish(t *testing.T) {
	now := time.Date(2026, 3, 10, 3, 0, 0, 0, time.UTC)
	m := NewMemoryMaintenance()

	m.Finish(now, enum.MaintenanceSkipped, nil)
	if m.Status() != enum.MaintenanceSkipped || m.LastError() != "" || !m.LastOKAt().IsZero() {
		t.Fatalf("skipped %+v", m)
	}

	okAt := now.Add(time.Hour)
	m.Finish(okAt, enum.MaintenanceOK, nil)
	if m.Status() != enum.MaintenanceOK || !m.LastOKAt().Equal(okAt) || m.LastError() != "" {
		t.Fatalf("ok %+v", m)
	}

	// A later skip keeps the last good stamp.
	m.Finish(now.Add(2*time.Hour), enum.MaintenanceSkipped, nil)
	if !m.LastOKAt().Equal(okAt) {
		t.Fatal("a skip moved lastOKAt")
	}

	m.Finish(now.Add(3*time.Hour), enum.MaintenanceFailed, errors.New("boom"))
	if m.Status() != enum.MaintenanceFailed || m.LastError() != "boom" || !m.LastOKAt().Equal(okAt) {
		t.Fatalf("failed %+v", m)
	}

	long := strings.Repeat("x", 400)
	m.Finish(now, enum.MaintenanceFailed, errors.New(long))
	if got := len([]rune(m.LastError())); got != 300 {
		t.Fatalf("lastError is %d runes", got)
	}
}

func TestMemoryMaintenanceNextRun(t *testing.T) {
	at := maintAt(t, "03:00")
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	m := NewMemoryMaintenance()
	if got, want := m.NextRun(day.Add(2*time.Hour), at), day.Add(3*time.Hour); !got.Equal(want) {
		t.Fatalf("before: %v want %v", got, want)
	}
	if got, want := m.NextRun(day.Add(3*time.Hour), at), day.AddDate(0, 0, 1).Add(3*time.Hour); !got.Equal(want) {
		t.Fatalf("after: %v want %v", got, want)
	}
}

func TestMemoryMaintenanceHydration(t *testing.T) {
	m := NewMemoryMaintenance()
	at := time.Date(2026, 3, 10, 3, 0, 0, 0, time.UTC)
	m.SetAttempt("2026-03-10", at)
	m.SetLastOK(at.Add(time.Hour))
	m.SetResult(enum.MaintenanceFailed, "boom")
	if m.AttemptedDay() != "2026-03-10" || !m.AttemptedAt().Equal(at) ||
		!m.LastOKAt().Equal(at.Add(time.Hour)) || m.Status() != enum.MaintenanceFailed || m.LastError() != "boom" {
		t.Fatalf("hydrated %+v", m)
	}
}
