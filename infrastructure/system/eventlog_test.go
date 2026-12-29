package system

import (
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// wevtutil /f:xml emits bare <Event> fragments; the fixture mirrors what the
// System log holds around one boot boundary: a planned stop (6006+1074), an
// unexpected one (41+6008), and records outside the window.
const eventLogFixture = `<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="EventLog"/><EventID>6006</EventID><TimeCreated SystemTime="2026-11-29T00:58:11.000Z"/><EventRecordID>101</EventRecordID><Channel>System</Channel></System></Event>
<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="User32"/><EventID>1074</EventID><TimeCreated SystemTime="2026-11-29T00:57:59.000Z"/><EventRecordID>100</EventRecordID><Channel>System</Channel></System><EventData><Data Name="param1">C:\Windows\System32\winlogon.exe</Data></EventData></Event>
<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="Microsoft-Windows-Kernel-Power"/><EventID>41</EventID><TimeCreated SystemTime="2026-11-28T18:00:02.000Z"/><EventRecordID>99</EventRecordID><Channel>System</Channel></System></Event>
<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="EventLog"/><EventID>6008</EventID><TimeCreated SystemTime="2026-11-28T18:00:01.000Z"/><EventRecordID>98</EventRecordID><Channel>System</Channel></System></Event>
<Event xmlns="http://schemas.microsoft.com/win/2004/08/events/event"><System><Provider Name="Service Control Manager"/><EventID>7036</EventID><TimeCreated SystemTime="2026-11-29T00:59:00.000Z"/><EventRecordID>102</EventRecordID><Channel>System</Channel></System></Event>`

func TestDecodeEventLog(t *testing.T) {
	events, err := decodeEventLog([]byte(eventLogFixture))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Fatalf("decoded %d events, want 5", len(events))
	}
	if got := events[1].data("param1", -1); got != `C:\Windows\System32\winlogon.exe` {
		t.Fatalf("data(param1) = %q", got)
	}
	if got := events[0].data("missing", 0); got != "" {
		t.Fatalf("data(missing) = %q, want empty", got)
	}
}

func TestShutdownEnding(t *testing.T) {
	since := time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC)
	until := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	events, err := decodeEventLog([]byte(eventLogFixture))
	if err != nil {
		t.Fatal(err)
	}
	// Both boundaries are inside (since, until]: the unexpected pair wins
	// over the planned stop — the unsafe answer on contradictory records.
	if got := shutdownEnding(events, since, until); got != dservice.ShutdownUnexpected {
		t.Fatalf("ending = %s, want unexpected (both boundaries in window)", got)
	}
	// A window starting after the unexpected pair sees only the planned stop.
	later := time.Date(2026, 11, 28, 19, 0, 0, 0, time.UTC)
	if got := shutdownEnding(events, later, until); got != dservice.ShutdownPlanned {
		t.Fatalf("ending = %s, want planned", got)
	}
	// A window with no records is unknown, and so is an empty read.
	if got := shutdownEnding(events, until, until.Add(time.Hour)); got != dservice.ShutdownUnknown {
		t.Fatalf("ending = %s, want unknown", got)
	}
	if got := shutdownEnding(nil, since, until); got != dservice.ShutdownUnknown {
		t.Fatalf("empty ending = %s, want unknown", got)
	}
}
