package serverlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultKeepDays is how many daily server log files are kept: today and
// the six days before it.
const DefaultKeepDays = 7

const (
	dailyPrefix = "server-"
	dailySuffix = ".log"
	dayLayout   = "2006-01-02"
)

// DailyFile is the server's own text log on disk: one file per local day,
// <dir>/server-YYYY-MM-DD.log, opened with O_APPEND so a restart on the
// same day continues the file. Write rotates when the local day changes;
// open and every rotation delete daily files older than the keep window.
// It is an io.Writer for slog's TextHandler, and writes are serialized so
// the text handler and direct startup lines cannot interleave a record.
type DailyFile struct {
	dir      string
	keepDays int
	now      func() time.Time

	mu     sync.Mutex
	day    string
	f      *os.File
	closed bool
}

// OpenDailyFile prepares dir and opens today's server log for append.
// keepDays counts today as one of the kept days; 0 or less selects
// DefaultKeepDays. A nil now selects time.Now. Only files named
// server-YYYY-MM-DD.log with a valid date are ever pruned.
func OpenDailyFile(dir string, keepDays int, now func() time.Time) (*DailyFile, error) {
	if keepDays <= 0 {
		keepDays = DefaultKeepDays
	}
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("server log dir: %w", err)
	}
	d := &DailyFile{dir: dir, keepDays: keepDays, now: now}
	if err := d.openDay(now()); err != nil {
		return nil, err
	}
	return d, nil
}

// Write appends p to the current day's file, rotating first when the
// local date moved past the open file's day.
func (d *DailyFile) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, os.ErrClosed
	}
	now := d.now()
	if day := now.Format(dayLayout); d.f == nil || day != d.day {
		if err := d.openDay(now); err != nil {
			return 0, err
		}
	}
	return d.f.Write(p)
}

// Close releases the open file. Writes after Close fail with os.ErrClosed.
func (d *DailyFile) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if d.f == nil {
		return nil
	}
	err := d.f.Close()
	d.f = nil
	return err
}

// openDay opens now's file and swaps it in before closing the previous
// one, so a failed open leaves the old day's file usable. Callers hold
// d.mu (or are OpenDailyFile before the value is shared).
func (d *DailyFile) openDay(now time.Time) error {
	day := now.Format(dayLayout)
	path := filepath.Join(d.dir, dailyPrefix+day+dailySuffix)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("server log file: %w", err)
	}
	if d.f != nil {
		_ = d.f.Close()
	}
	d.f, d.day = f, day
	d.prune(now)
	return nil
}

// prune removes daily server log files dated before the keep window.
// Cleanup is best-effort: a file that cannot be removed now (a Windows
// tail holding it, for one) is retried on the next rotation and never
// blocks logging. Files with any other name are left alone.
func (d *DailyFile) prune(now time.Time) {
	cutoff := startOfDay(now).AddDate(0, 0, -(d.keepDays - 1))
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, dailyPrefix) || !strings.HasSuffix(name, dailySuffix) {
			continue
		}
		day := name[len(dailyPrefix) : len(name)-len(dailySuffix)]
		if len(day) != len(dayLayout) {
			continue
		}
		at, err := time.ParseInLocation(dayLayout, day, now.Location())
		if err != nil {
			continue
		}
		if at.Before(cutoff) {
			_ = os.Remove(filepath.Join(d.dir, name))
		}
	}
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}
