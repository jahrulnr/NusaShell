package aggregate

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

var checkNow = time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)

func cronAuto(t *testing.T) *Automation {
	t.Helper()
	a, err := NewAutomation("", "Poll", "prompt", checkNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, checkNow); err != nil {
		t.Fatal(err)
	}
	return a
}

func scheduledAuto(t *testing.T, kind valueobject.ScheduleKind) *Automation {
	t.Helper()
	a := cronAuto(t)
	var s valueobject.Schedule
	var err error
	switch kind {
	case valueobject.ScheduleOnce:
		s, err = valueobject.NewOnceSchedule(checkNow.Add(time.Hour), "UTC")
	case valueobject.ScheduleWebhook:
		s, err = valueobject.NewWebhookSchedule("UTC")
	default:
		t.Fatalf("kind %q", kind)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, checkNow); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSetCheckOnlyOnRepeating(t *testing.T) {
	check := AutomationCheck{Kind: enum.WatchURL, Target: "https://example.com/feed", When: enum.WatchOnChange}
	for _, kind := range []valueobject.ScheduleKind{valueobject.ScheduleOnce, valueobject.ScheduleWebhook} {
		a := scheduledAuto(t, kind)
		if err := a.SetCheck(check); err == nil || !strings.Contains(err.Error(), "only a repeating automation takes a check") {
			t.Fatalf("%s accepted a check: %v", kind, err)
		}
	}
}

func TestSetCheckValidation(t *testing.T) {
	a := cronAuto(t)
	valid := AutomationCheck{Kind: enum.WatchTCP, Target: " 127.0.0.1:5432 ", When: enum.WatchOnFail}
	if err := a.SetCheck(valid); err != nil {
		t.Fatal(err)
	}
	got := a.Check()
	if got.Target != "127.0.0.1:5432" || got.Kind != enum.WatchTCP || got.When != enum.WatchOnFail {
		t.Fatalf("check = %+v", got)
	}
	for _, bad := range []AutomationCheck{
		{Kind: enum.WatchCheck("shell"), Target: "x", When: enum.WatchOnChange},
		{Kind: enum.WatchTCP, Target: "", When: enum.WatchOnChange},
		{Kind: enum.WatchTCP, Target: "host:notaport", When: enum.WatchOnChange},
		{Kind: enum.WatchURL, Target: "ftp://x", When: enum.WatchOnChange},
		{Kind: enum.WatchURL, Target: "https://ok.example", When: enum.WatchFire("sometimes")},
		{Kind: enum.WatchURL, Target: "https://ok.example", When: enum.WatchOnMatch},
		{Kind: enum.WatchURL, Target: "https://ok.example", When: enum.WatchOnChange, Pattern: "x"},
		{Kind: enum.WatchURL, Target: "https://ok.example", When: enum.WatchOnMatch, Pattern: "["},
	} {
		if err := a.SetCheck(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	// A valid match check passes.
	if err := a.SetCheck(AutomationCheck{Kind: enum.WatchURL, Target: "https://ok.example", When: enum.WatchOnMatch, Pattern: "HTTP 5\\d\\d"}); err != nil {
		t.Fatal(err)
	}
	// The zero value clears.
	if err := a.SetCheck(AutomationCheck{}); err != nil || !a.Check().IsZero() {
		t.Fatalf("clear: %v %+v", err, a.Check())
	}
}

func TestCheckKeyDiffersPerField(t *testing.T) {
	base := AutomationCheck{Kind: enum.WatchURL, Target: "https://a.example", When: enum.WatchOnChange}
	key := base.Key()
	if key == "" {
		t.Fatal("empty key")
	}
	for _, mutate := range []func(*AutomationCheck){
		func(c *AutomationCheck) { c.Kind = enum.WatchTCP },
		func(c *AutomationCheck) { c.Target = "https://b.example" },
		func(c *AutomationCheck) { c.When = enum.WatchOnFail },
		func(c *AutomationCheck) { c.Pattern = "x" },
	} {
		c := base
		mutate(&c)
		if c.Key() == key {
			t.Fatalf("key did not change for %+v", c)
		}
	}
	if base.Key() != key {
		t.Fatal("key is not stable")
	}
}

func judge(t *testing.T, when enum.WatchFire, pattern, baseline string, r valueobject.WatchResult) AutomationVerdict {
	t.Helper()
	a := cronAuto(t)
	a.check = AutomationCheck{Kind: enum.WatchURL, Target: "https://a.example", When: when, Pattern: pattern}
	return a.JudgeCheck(r, baseline)
}

func TestJudgeCheck(t *testing.T) {
	out := valueobject.WatchResult{Passed: true, Output: "answer one"}
	// change with no baseline starts a run.
	if v := judge(t, enum.WatchOnChange, "", "", out); v.Status != enum.AutomationCheckStarted || v.Digest == "" {
		t.Fatalf("first change look = %+v", v)
	}
	// The same answer against its baseline is idle.
	digest := judge(t, enum.WatchOnChange, "", "", out).Digest
	if v := judge(t, enum.WatchOnChange, "", digest, out); v.Status != enum.AutomationCheckIdle {
		t.Fatalf("same answer = %+v", v)
	}
	// A different answer starts a run with the new digest.
	other := valueobject.WatchResult{Passed: true, Output: "answer two"}
	v := judge(t, enum.WatchOnChange, "", digest, other)
	if v.Status != enum.AutomationCheckStarted || v.Digest == "" || v.Digest == digest {
		t.Fatalf("changed answer = %+v", v)
	}
	// match fires while the output matches, every look.
	if v := judge(t, enum.WatchOnMatch, "ERR", "", valueobject.WatchResult{Passed: true, Output: "ERR x"}); v.Status != enum.AutomationCheckStarted || v.Digest != "" {
		t.Fatalf("match = %+v", v)
	}
	if v := judge(t, enum.WatchOnMatch, "ERR", "", valueobject.WatchResult{Passed: true, Output: "ok"}); v.Status != enum.AutomationCheckIdle {
		t.Fatalf("match miss = %+v", v)
	}
	// fail fires while the check fails.
	if v := judge(t, enum.WatchOnFail, "", "", valueobject.WatchResult{Passed: false, Output: "refused"}); v.Status != enum.AutomationCheckStarted {
		t.Fatalf("fail = %+v", v)
	}
	if v := judge(t, enum.WatchOnFail, "", "", valueobject.WatchResult{Passed: true, Output: "ok"}); v.Status != enum.AutomationCheckIdle {
		t.Fatalf("pass = %+v", v)
	}
	// A check that could not look is broken with the clipped detail.
	long := strings.Repeat("x", MaxWatchDetail+50)
	v = judge(t, enum.WatchOnChange, "", "", valueobject.WatchResult{Err: long})
	if v.Status != enum.AutomationCheckBroken || !strings.HasSuffix(v.Detail, "…") || utf8.RuneCountInString(v.Detail) > MaxWatchDetail+1 {
		t.Fatalf("broken = %+v", v)
	}
}
