package serverlog

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestDailyFileWritesPerDayAndAppendsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	loc := time.FixedZone("WIB", 7*3600)
	now := time.Date(2026, 12, 18, 23, 59, 0, 0, loc)
	clock := func() time.Time { return now }

	f, err := OpenDailyFile(dir, DefaultKeepDays, clock)
	if err != nil {
		t.Fatalf("OpenDailyFile: %v", err)
	}
	if _, err := f.Write([]byte("day one\n")); err != nil {
		t.Fatalf("write day one: %v", err)
	}
	first := filepath.Join(dir, "server-2026-12-18.log")
	if got := readLog(t, first); got != "day one\n" {
		t.Fatalf("first day file = %q", got)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(first)
		if err != nil {
			t.Fatalf("stat %s: %v", first, err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("server log mode = %o, want 600", got)
		}
	}

	now = time.Date(2026, 12, 19, 0, 0, 30, 0, loc)
	if _, err := f.Write([]byte("day two\n")); err != nil {
		t.Fatalf("write day two: %v", err)
	}
	second := filepath.Join(dir, "server-2026-12-19.log")
	if got := readLog(t, second); got != "day two\n" {
		t.Fatalf("second day file = %q", got)
	}
	if got := readLog(t, first); got != "day one\n" {
		t.Fatalf("first day file changed after rotation: %q", got)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A restart on the same day continues the day's file.
	g, err := OpenDailyFile(dir, DefaultKeepDays, clock)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = g.Close() }()
	if _, err := g.Write([]byte("day two again\n")); err != nil {
		t.Fatalf("write after reopen: %v", err)
	}
	if got := readLog(t, second); got != "day two\nday two again\n" {
		t.Fatalf("second day file after reopen = %q", got)
	}
}

func TestDailyFileKeepsSevenDaysAndLeavesOtherFiles(t *testing.T) {
	dir := t.TempDir()
	loc := time.FixedZone("WIB", 7*3600)
	for day := 1; day <= 18; day++ {
		name := "server-2026-12-" + twoDigit(day) + ".log"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	others := []string{
		"active.jsonl",
		"server-notes.log",
		"server-2026-13-40.log",
		"server-2026-12-12.log.bak",
		"notes.txt",
	}
	for _, name := range others {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, loc)
	clock := func() time.Time { return now }

	f, err := OpenDailyFile(dir, DefaultKeepDays, clock)
	if err != nil {
		t.Fatalf("OpenDailyFile: %v", err)
	}
	defer func() { _ = f.Close() }()

	// Today plus the six previous days stay: Dec 12..18.
	for day := 12; day <= 18; day++ {
		name := "server-2026-12-" + twoDigit(day) + ".log"
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should be kept: %v", name, err)
		}
	}
	for day := 1; day <= 11; day++ {
		name := "server-2026-12-" + twoDigit(day) + ".log"
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s should be pruned, stat err = %v", name, err)
		}
	}
	for _, name := range others {
		if got := readLog(t, filepath.Join(dir, name)); got != "keep\n" {
			t.Errorf("%s = %q, want untouched", name, got)
		}
	}

	// A later rotation prunes by the new day too.
	now = time.Date(2026, 12, 30, 8, 0, 0, 0, loc)
	if _, err := f.Write([]byte("later\n")); err != nil {
		t.Fatalf("write after 12 days: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, e := range entries {
		kept[e.Name()] = true
	}
	for day := 12; day <= 18; day++ {
		name := "server-2026-12-" + twoDigit(day) + ".log"
		if kept[name] {
			t.Errorf("%s should be pruned after rotation", name)
		}
	}
	if !kept["server-2026-12-30.log"] {
		t.Errorf("new day's file missing: %v", kept)
	}
	for _, name := range others {
		if !kept[name] {
			t.Errorf("%s was removed", name)
		}
	}
}

func TestDailyFileWriteAfterCloseFails(t *testing.T) {
	dir := t.TempDir()
	f, err := OpenDailyFile(dir, DefaultKeepDays, func() time.Time {
		return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatalf("OpenDailyFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := f.Write([]byte("late\n")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write after close err = %v, want os.ErrClosed", err)
	}
	if got := readLog(t, filepath.Join(dir, "server-2026-12-18.log")); strings.Contains(got, "late") {
		t.Fatalf("closed file was written: %q", got)
	}
}

func twoDigit(n int) string {
	return string([]byte{'0' + byte(n/10), '0' + byte(n%10)})
}
