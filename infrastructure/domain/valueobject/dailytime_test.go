package valueobject

import (
	"testing"
	"time"
)

func TestParseDailyTime(t *testing.T) {
	for _, v := range []string{"00:00", "03:00", "23:59"} {
		d, err := ParseDailyTime(v)
		if err != nil || d.String() != v {
			t.Fatalf("%q: %v %q", v, err, d)
		}
	}
	for _, v := range []string{"", "3:00", "24:00", "23:60", "ab:cd", "03:0", " 3:00", "03:00 "} {
		if _, err := ParseDailyTime(v); err == nil {
			t.Fatalf("%q accepted", v)
		}
	}
}

func TestParseMaintainAt(t *testing.T) {
	if _, on, err := ParseMaintainAt("off"); on || err != nil {
		t.Fatal("off did not answer off")
	}
	d, on, err := ParseMaintainAt("03:30")
	if !on || err != nil || d.String() != "03:30" {
		t.Fatalf("03:30: %v %v %q", on, err, d)
	}
	if _, on, err := ParseMaintainAt("3:00"); on || err == nil {
		t.Fatal("3:00 accepted")
	}
}

func TestDailyTimeOn(t *testing.T) {
	// A DST-free zone keeps the wall clock honest.
	loc := time.FixedZone("TEST", 7*3600)
	day := time.Date(2026, 3, 10, 15, 45, 0, 0, loc)
	d, err := ParseDailyTime("03:00")
	if err != nil {
		t.Fatal(err)
	}
	got := d.On(day)
	want := time.Date(2026, 3, 10, 3, 0, 0, 0, loc)
	if !got.Equal(want) || got.Location() != loc {
		t.Fatalf("On = %v, want %v", got, want)
	}
	// On reads the day it is given, not today.
	other := d.On(day.AddDate(0, 0, 1))
	if other.Day() != 11 || other.Hour() != 3 {
		t.Fatalf("next day On = %v", other)
	}
}
