package aggregate

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// maintenanceErrorMax bounds the failure text the state row keeps.
const maintenanceErrorMax = 300

// MemoryMaintenance is the nightly pass's state: when it last tried, and
// when it last finished with a result.
type MemoryMaintenance struct {
	attemptedDay string // local date, YYYY-MM-DD; "" = never attempted
	attemptedAt  time.Time
	lastOKAt     time.Time // zero = never finished ok
	lastStatus   enum.MaintenanceStatus
	lastError    string
}

// NewMemoryMaintenance is a pass that never ran.
func NewMemoryMaintenance() *MemoryMaintenance {
	return &MemoryMaintenance{lastStatus: enum.MaintenanceNever}
}

// Due reports whether the pass should run now: the scheduled time has
// come on this local day and no attempt was recorded for it. The caller
// has already checked the schedule is on.
func (m *MemoryMaintenance) Due(now time.Time, at valueobject.DailyTime) bool {
	return !now.Before(at.On(now)) && m.attemptedDay != now.Format("2006-01-02")
}

// Attempt records that the pass is trying today, before it runs, so a
// crash mid-pass still counts the day as tried.
func (m *MemoryMaintenance) Attempt(now time.Time) {
	m.attemptedDay = now.Format("2006-01-02")
	m.attemptedAt = now
}

// Finish records how the pass ended. ok stamps lastOKAt; skipped and
// failed keep it — the last good run is still the last good run.
func (m *MemoryMaintenance) Finish(now time.Time, status enum.MaintenanceStatus, err error) {
	switch status {
	case enum.MaintenanceOK:
		m.lastOKAt, m.lastStatus, m.lastError = now, status, ""
	case enum.MaintenanceSkipped:
		m.lastStatus, m.lastError = status, ""
	case enum.MaintenanceFailed:
		m.lastStatus = status
		m.lastError = ""
		if err != nil {
			m.lastError = err.Error()
			if r := []rune(m.lastError); len(r) > maintenanceErrorMax {
				m.lastError = string(r[:maintenanceErrorMax])
			}
		}
	}
}

// NextRun answers the next instant the pass is due: today's time when it
// has not come yet, tomorrow's once it has.
func (m *MemoryMaintenance) NextRun(now time.Time, at valueobject.DailyTime) time.Time {
	if today := at.On(now); now.Before(today) {
		return today
	}
	return at.On(now.AddDate(0, 0, 1))
}

func (m *MemoryMaintenance) LastOKAt() time.Time            { return m.lastOKAt }
func (m *MemoryMaintenance) Status() enum.MaintenanceStatus { return m.lastStatus }
func (m *MemoryMaintenance) LastError() string              { return m.lastError }
func (m *MemoryMaintenance) AttemptedAt() time.Time         { return m.attemptedAt }
func (m *MemoryMaintenance) AttemptedDay() string           { return m.attemptedDay }

// SetAttempt hydrates the attempt stamp.
func (m *MemoryMaintenance) SetAttempt(day string, at time.Time) {
	m.attemptedDay, m.attemptedAt = day, at
}

// SetLastOK hydrates the last finished-ok stamp.
func (m *MemoryMaintenance) SetLastOK(at time.Time) { m.lastOKAt = at }

// SetResult hydrates the last outcome.
func (m *MemoryMaintenance) SetResult(status enum.MaintenanceStatus, lastErr string) {
	m.lastStatus, m.lastError = status, lastErr
}
