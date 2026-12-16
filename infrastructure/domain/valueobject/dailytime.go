package valueobject

import (
	"fmt"
	"time"
)

// DailyTime is a wall-clock time of day in the host's local zone.
type DailyTime struct{ minutes int } // minutes after local midnight, 0 to 1439

// ParseDailyTime reads "HH:MM" (24-hour). Anything else is an error.
func ParseDailyTime(v string) (DailyTime, error) {
	if len(v) != 5 || v[2] != ':' || v[0] < '0' || v[0] > '9' || v[1] < '0' || v[1] > '9' ||
		v[3] < '0' || v[3] > '9' || v[4] < '0' || v[4] > '9' {
		return DailyTime{}, fmt.Errorf("a daily time is HH:MM, got %q", v)
	}
	hour, minute := int(v[0]-'0')*10+int(v[1]-'0'), int(v[3]-'0')*10+int(v[4]-'0')
	if hour > 23 || minute > 59 {
		return DailyTime{}, fmt.Errorf("a daily time is HH:MM, got %q", v)
	}
	return DailyTime{minutes: hour*60 + minute}, nil
}

// ParseMaintainAt reads the maintain setting: "off" answers on=false with
// no error; a time answers on=true.
func ParseMaintainAt(v string) (t DailyTime, on bool, err error) {
	if v == "off" {
		return DailyTime{}, false, nil
	}
	t, err = ParseDailyTime(v)
	return t, err == nil, err
}

// On answers today's instant of the time in now's location.
func (t DailyTime) On(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), t.minutes/60, t.minutes%60, 0, 0, day.Location())
}

// String returns HH:MM.
func (t DailyTime) String() string {
	return fmt.Sprintf("%02d:%02d", t.minutes/60, t.minutes%60)
}
