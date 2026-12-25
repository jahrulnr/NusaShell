package aggregate

import (
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// fiveDays notes one chat per day for the five chat days ending at now's
// day, returning the activity with those notes loaded.
func fiveDays(t *testing.T, now time.Time, loc *time.Location) *OwnerActivity {
	t.Helper()
	act := NewOwnerActivity(now, loc)
	for i := 4; i >= 0; i-- {
		day := chatDayDate(now, loc).AddDate(0, 0, -i)
		at := time.Date(day.Year(), day.Month(), day.Day(), 9, 0, i, 0, loc)
		act.Note(at, "m_day_"+day.Format("0102"))
	}
	return act
}

// A chat day runs 04:00 to 04:00 local: 03:59 belongs to the day before,
// 04:00 to the day that just began — and a line renders its own calendar
// date, so a 03:59 chat shows tomorrow's date under yesterday's slot.
func TestOwnerActivityDayBoundary(t *testing.T) {
	jakarta := mustLoc(t, "Asia/Jakarta")
	// now Wed 2026-03-11 10:00 Jakarta → today's chat day is Mar 11.
	now := time.Date(2026, 3, 11, 10, 0, 0, 0, jakarta)
	act := NewOwnerActivity(now, jakarta)
	act.Note(time.Date(2026, 3, 7, 9, 0, 0, 0, jakarta), "m_d7")
	act.Note(time.Date(2026, 3, 8, 9, 0, 0, 0, jakarta), "m_d8")
	act.Note(time.Date(2026, 3, 10, 3, 59, 0, 0, jakarta), "m_late_night") // Mar 9's chat day
	act.Note(time.Date(2026, 3, 10, 4, 0, 0, 0, jakarta), "m_at4")         // Mar 10's chat day
	act.Note(time.Date(2026, 3, 11, 3, 59, 0, 0, jakarta), "m_next_late")  // still Mar 10's chat day
	act.Note(time.Date(2026, 3, 11, 5, 0, 0, 0, jakarta), "m_today")       // Mar 11's chat day

	block := act.Block()
	if block == "" {
		t.Fatal("six notes across five chat days produced no block")
	}
	// The 03:59 on Mar 10 is Mar 9's first chat and prints its own date.
	if !strings.Contains(block, "Tue 2026-03-10 03:59") {
		t.Fatalf("Mar 9's chat day missing its 03:59 chat:\n%s", block)
	}
	// Mar 10's chat day keeps 04:00 — the earlier instant — over the
	// 03:59 that morning-after belongs to the same day but is later.
	if !strings.Contains(block, "Tue 2026-03-10 04:00") {
		t.Fatalf("Mar 10's chat day did not keep 04:00:\n%s", block)
	}
	if strings.Contains(block, "2026-03-11 03:59") {
		t.Fatalf("the later 03:59 displaced the day's first chat:\n%s", block)
	}
	// Oldest chat day first.
	if strings.Index(block, "2026-03-07") > strings.Index(block, "2026-03-11") {
		t.Fatalf("days are not oldest-first:\n%s", block)
	}
}

// Below five chat days the block stays empty and Quoted answers nothing.
func TestOwnerActivityMinimumDays(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 3, 11, 12, 0, 0, 0, utc)
	act := NewOwnerActivity(now, utc)
	for i := 1; i <= 4; i++ {
		act.Note(now.AddDate(0, 0, -i), "m")
	}
	if b := act.Block(); b != "" {
		t.Fatalf("4 days produced a block:\n%s", b)
	}
	if id, ok := act.Quoted("2026-03-10 11:00"); ok || id != "" {
		t.Fatalf("Quoted answered %q,%v below the minimum", id, ok)
	}
	act.Note(now.AddDate(0, 0, -5), "m5")
	if act.Block() == "" {
		t.Fatal("5 days produced no block")
	}
}

// The block names the zone and renders each first chat in that zone's
// own wall time.
func TestOwnerActivityZone(t *testing.T) {
	jakarta := mustLoc(t, "Asia/Jakarta")
	now := time.Date(2026, 3, 11, 10, 0, 0, 0, jakarta)
	act := fiveDays(t, now, jakarta)
	block := act.Block()
	if !strings.Contains(block, "Asia/Jakarta") {
		t.Fatalf("block does not name the zone:\n%s", block)
	}
	if !strings.Contains(block, "(a day starts at 04:00)") {
		t.Fatalf("block does not state the day start:\n%s", block)
	}
}

// Start is 04:00 local of the first chat day; across a DST boundary
// time.Date still lands the right wall time and offset.
func TestOwnerActivityStartDST(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	// US DST begins 2026-03-08 02:00. now = Mar 20 → first chat day Mar 7,
	// still EST (-05:00); Mar 9 onward is EDT (-04:00).
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, ny)
	act := NewOwnerActivity(now, ny)
	start := act.Start()
	if start.Format("2006-01-02 15:04 -07:00") != "2026-03-07 04:00 -05:00" {
		t.Fatalf("Start = %s, want 2026-03-07 04:00 -05:00", start.Format("2006-01-02 15:04 -07:00"))
	}
	// Chats on Mar 9 (EDT) and the last four days render wall time.
	act.Note(time.Date(2026, 3, 9, 10, 30, 0, 0, ny), "m_mar9")
	for i := 0; i < 4; i++ {
		day := chatDayDate(now, ny).AddDate(0, 0, -i)
		act.Note(time.Date(day.Year(), day.Month(), day.Day(), 10, 30, 0, 0, ny), "m")
	}
	block := act.Block()
	if !strings.Contains(block, "Mon 2026-03-09 10:30") {
		t.Fatalf("Mar 9 line missing or wrong:\n%s", block)
	}
}

// Notes outside the window — before Start or not before now — are ignored,
// and the earliest message of a chat day wins.
func TestOwnerActivityNoteWindowAndEarliest(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 3, 11, 12, 0, 0, 0, utc)
	act := NewOwnerActivity(now, utc)
	act.Note(act.Start().Add(-time.Hour), "m_too_early")
	act.Note(now, "m_now")
	act.Note(now.Add(time.Hour), "m_future")
	if act.Block() != "" {
		t.Fatal("out-of-window notes counted")
	}
	// Earliest of a day wins: fill five days so Quoted can answer.
	for i := 4; i >= 1; i-- {
		day := chatDayDate(now, utc).AddDate(0, 0, -i)
		act.Note(time.Date(day.Year(), day.Month(), day.Day(), 8, 0, 0, 0, utc), "m_"+day.Format("0102"))
	}
	day := chatDayDate(now, utc)
	early := time.Date(day.Year(), day.Month(), day.Day(), 5, 0, 0, 0, utc)
	act.Note(early.Add(2*time.Hour), "m_late")
	act.Note(early, "m_early")
	act.Note(early.Add(time.Hour), "m_mid")
	line := early.Format("Mon 2006-01-02 15:04")
	if id, ok := act.Quoted(line); !ok || id != "m_early" {
		t.Fatalf("Quoted resolved %q,%v for %q, want m_early", id, ok, line)
	}
}

// Quoted is strict: the evidence must carry the line's full stamp and
// stay inside the line — a bare time, a partial stamp, or extra words
// all answer false.
func TestOwnerActivityQuotedStrictness(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 3, 11, 12, 0, 0, 0, utc)
	act := fiveDays(t, now, utc)
	line := "Wed 2026-03-11 09:00"

	if id, ok := act.Quoted(line); !ok || id == "" {
		t.Fatalf("exact line not quoted: %q %v", id, ok)
	}
	// Whitespace folds.
	if _, ok := act.Quoted("Wed   2026-03-11\n09:00"); !ok {
		t.Fatal("folded whitespace broke the quote")
	}
	// The stamp alone is contained in the line — a quote.
	if _, ok := act.Quoted("2026-03-11 09:00"); !ok {
		t.Fatal("stamp-only evidence refused")
	}
	for _, ev := range []string{
		"09:00",
		"Wed 2026-03-11",
		"chatted Wed 2026-03-11 09:00 sharp",
		"",
	} {
		if _, ok := act.Quoted(ev); ok {
			t.Fatalf("loose evidence %q quoted a line", ev)
		}
	}
}
