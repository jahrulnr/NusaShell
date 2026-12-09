package apptelemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeCalls serves canned reports keyed by the window the app asks for
// and records every query it sees.
type fakeCalls struct {
	queries []drepo.UsageQuery
	lists   []drepo.ModelCallQuery
	rows    []valueobject.ModelCall
	delay   func(q drepo.UsageQuery) valueobject.UsageReport
}

func (f *fakeCalls) Record(context.Context, valueobject.ModelCall) error { return nil }

func (f *fakeCalls) List(_ context.Context, q drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	f.lists = append(f.lists, q)
	return f.rows, nil
}

func (f *fakeCalls) Usage(_ context.Context, q drepo.UsageQuery) (valueobject.UsageReport, error) {
	f.queries = append(f.queries, q)
	if f.delay != nil {
		return f.delay(q), nil
	}
	return valueobject.UsageReport{}, nil
}

func (f *fakeCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

// fakeConvs stands in for the conversation repository's metadata read:
// known ids answer their title, anything else is the repository's 404.
type fakeConvs struct {
	drepo.Conversation
	titles map[string]string
	calls  int
}

func (f *fakeConvs) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	f.calls++
	if title, ok := f.titles[id]; ok {
		return drepo.ConversationInfo{ID: id, Title: title}, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, errors.New("no meta"))
}

func testApp(calls *fakeCalls, convs *fakeConvs) *App {
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	app := New(Options{Calls: calls, Convs: convs})
	app.zone = loc
	// 2026-12-10 15:04:05 local — a Thursday afternoon, mid-bucket both ways.
	app.now = func() time.Time { return time.Date(2026, 12, 10, 15, 4, 5, 0, loc) }
	return app
}

// Each range name resolves to its span, bucket width, and local offset;
// the previous window is the equal span right before it.
func TestUsageRangeWindows(t *testing.T) {
	cases := []struct {
		rangeName string
		span      time.Duration
		bucket    time.Duration
		want      string
	}{
		{"", 7 * 24 * time.Hour, 24 * time.Hour, "7d"},
		{"7d", 7 * 24 * time.Hour, 24 * time.Hour, "7d"},
		{"24h", 24 * time.Hour, time.Hour, "24h"},
		{"30d", 30 * 24 * time.Hour, 24 * time.Hour, "30d"},
		{"90d", 90 * 24 * time.Hour, 24 * time.Hour, "90d"},
	}
	for _, tc := range cases {
		calls := &fakeCalls{delay: func(q drepo.UsageQuery) valueobject.UsageReport {
			return valueobject.UsageReport{Totals: valueobject.UsageTotals{Requests: 1}}
		}}
		app := testApp(calls, &fakeConvs{titles: map[string]string{}})
		view, err := app.Usage(t.Context(), tc.rangeName, drepo.ModelCallFilter{})
		if err != nil {
			t.Fatalf("%q: %v", tc.rangeName, err)
		}
		if view.Range != tc.want {
			t.Errorf("%q: range = %q, want %q", tc.rangeName, view.Range, tc.want)
		}
		if view.Bucket != tc.bucket {
			t.Errorf("%q: bucket = %v, want %v", tc.rangeName, view.Bucket, tc.bucket)
		}
		if got := view.To.Sub(view.From); got != tc.span {
			t.Errorf("%q: span = %v, want %v", tc.rangeName, got, tc.span)
		}
		if view.Zone != "Asia/Jakarta" {
			t.Errorf("%q: zone = %q", tc.rangeName, view.Zone)
		}
		if len(calls.queries) != 2 {
			t.Fatalf("%q: queries = %d, want main + previous", tc.rangeName, len(calls.queries))
		}
		main, prev := calls.queries[0], calls.queries[1]
		if !main.From.Equal(view.From) || !main.To.Equal(view.To) {
			t.Errorf("%q: main window %v..%v", tc.rangeName, main.From, main.To)
		}
		if !prev.To.Equal(main.From) || prev.From.Equal(main.From.Add(-tc.span)) == false {
			t.Errorf("%q: previous %v..%v, want the equal span before %v", tc.rangeName, prev.From, prev.To, main.From)
		}
		if main.Offset != 7*time.Hour {
			t.Errorf("%q: offset = %v, want 7h", tc.rangeName, main.Offset)
		}
		if main.TopThreads != 10 {
			t.Errorf("%q: top threads = %d, want 10", tc.rangeName, main.TopThreads)
		}
		// Buckets cover the whole window: first bucket starts at or
		// before From, last at or after To-bucket, all in the zone.
		if len(view.Buckets) == 0 {
			t.Fatalf("%q: no buckets", tc.rangeName)
		}
		if view.Buckets[0].After(view.From) {
			t.Errorf("%q: first bucket %v after from %v", tc.rangeName, view.Buckets[0], view.From)
		}
		last := view.Buckets[len(view.Buckets)-1]
		if last.Before(view.To.Add(-tc.bucket)) {
			t.Errorf("%q: last bucket %v before window end %v", tc.rangeName, last, view.To)
		}
		for _, b := range view.Buckets {
			if b.Location().String() != "Asia/Jakarta" && b.Location().String() != "test" && b.Location().String() != "Asia/Jakarta" {
				// FixedZone uses the given name; anything else is a leak.
				if _, off := b.Zone(); off != 7*3600 {
					t.Errorf("%q: bucket %v not in +07 zone", tc.rangeName, b)
				}
			}
		}
	}
}

func TestUsageBadRange(t *testing.T) {
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	for _, bad := range []string{"1y", "week", "7", "24H"} {
		if _, err := app.Usage(t.Context(), bad, drepo.ModelCallFilter{}); err == nil || apperror.As(err).StatusCode() != 400 {
			t.Errorf("range %q: err = %v, want 400", bad, err)
		}
		if _, err := app.Calls(t.Context(), bad, 0, 0, drepo.ModelCallFilter{}); err == nil || apperror.As(err).StatusCode() != 400 {
			t.Errorf("calls range %q: err = %v, want 400", bad, err)
		}
	}
}

// Day buckets start at local midnight: for a 7d window ending Dec 10
// 15:04 local, buckets run Dec 3 00:00 .. Dec 10 00:00 local (8 starts).
func TestUsageDayBucketsStartAtLocalMidnight(t *testing.T) {
	app := testApp(&fakeCalls{}, &fakeConvs{titles: map[string]string{}})
	view, err := app.Usage(t.Context(), "7d", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Buckets) != 8 {
		t.Fatalf("buckets = %d, want 8 (Dec 3..Dec 10 local midnights): %v", len(view.Buckets), view.Buckets)
	}
	first := view.Buckets[0]
	if first.Day() != 3 || first.Hour() != 0 || first.Minute() != 0 {
		t.Fatalf("first bucket = %v, want Dec 3 00:00 local", first)
	}
	last := view.Buckets[len(view.Buckets)-1]
	if last.Day() != 10 || last.Hour() != 0 {
		t.Fatalf("last bucket = %v, want Dec 10 00:00 local", last)
	}
	// 24h range: hourly buckets from 15:00 yesterday through 15:00 today.
	view24, err := app.Usage(t.Context(), "24h", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view24.Buckets) != 25 {
		t.Fatalf("24h buckets = %d, want 25: %v", len(view24.Buckets), view24.Buckets)
	}
	if h := view24.Buckets[0].Hour(); h != 15 {
		t.Fatalf("first 24h bucket hour = %d, want 15", h)
	}
}

// Threads resolve titles through the conversation repository; a room
// that no longer exists reads deleted with an empty title, and repeat
// lookups within one request hit the cache once.
func TestUsageThreadTitlesAndDeleted(t *testing.T) {
	calls := &fakeCalls{delay: func(q drepo.UsageQuery) valueobject.UsageReport {
		return valueobject.UsageReport{
			Series: []valueobject.UsageBucket{{Start: time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC)}},
			Threads: []valueobject.ThreadUsage{
				{ConversationID: "room-a"},
				{ConversationID: "room-gone"},
				{ConversationID: "room-a"},
			},
		}
	}}
	convs := &fakeConvs{titles: map[string]string{"room-a": "First room"}}
	app := testApp(calls, convs)
	view, err := app.Usage(t.Context(), "24h", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Threads) != 3 {
		t.Fatalf("threads = %d", len(view.Threads))
	}
	if view.Threads[0].Title != "First room" || view.Threads[0].Deleted {
		t.Fatalf("known room: %+v", view.Threads[0])
	}
	if view.Threads[1].Title != "" || !view.Threads[1].Deleted {
		t.Fatalf("deleted room: %+v", view.Threads[1])
	}
	if view.Threads[2].Title != "First room" {
		t.Fatalf("cached room: %+v", view.Threads[2])
	}
	if convs.calls != 2 {
		t.Fatalf("info lookups = %d, want 2 (one per distinct room)", convs.calls)
	}
	if view.Series == nil || view.Models == nil || view.Purposes == nil {
		t.Fatalf("empty breakdowns must be non-nil: %+v", view)
	}
	// Series starts ride in the view zone (repository answers UTC), so
	// they string-match the zone-rendered Buckets the client aligns by.
	if _, off := view.Series[0].Start.Zone(); off != 7*3600 {
		t.Fatalf("series start zone offset = %d, want +07 (start %v)", off, view.Series[0].Start)
	}
}

// Calls pages newest-first rows with titles, converts times into the
// local zone, and sets Next only on a full page.
func TestCallsNextAndTitles(t *testing.T) {
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) // 15:00 local
	mk := func(id int64, conv string) valueobject.ModelCall {
		return valueobject.ModelCall{ID: id, At: at, ConversationID: conv, Runtime: "harness", RuntimeID: "p1", Model: "m1", Purpose: "turn"}
	}
	calls := &fakeCalls{rows: []valueobject.ModelCall{mk(9, "room-a"), mk(8, "room-gone"), mk(7, "")}}
	convs := &fakeConvs{titles: map[string]string{"room-a": "First room"}}
	app := testApp(calls, convs)

	view, err := app.Calls(t.Context(), "24h", 0, 3, drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Calls) != 3 || view.Next == nil || *view.Next != 7 {
		t.Fatalf("full page next: %+v next=%v", view.Calls, view.Next)
	}
	if view.Calls[0].Title != "First room" || view.Calls[0].Deleted {
		t.Fatalf("titled call: %+v", view.Calls[0])
	}
	if !view.Calls[1].Deleted || view.Calls[1].Title != "" {
		t.Fatalf("deleted call: %+v", view.Calls[1])
	}
	if view.Calls[2].Title != "" || view.Calls[2].Deleted {
		t.Fatalf("roomless call: %+v", view.Calls[2])
	}
	if h := view.Calls[0].At.Hour(); h != 15 {
		t.Fatalf("call time hour = %d, want 15 (local zone)", h)
	}
	if convs.calls != 2 {
		t.Fatalf("info lookups = %d, want 2 (empty id never looks up)", convs.calls)
	}
	q := calls.lists[0]
	if q.Limit != 3 || !q.From.Equal(view.Calls[0].At.AddDate(0, 0, -1).Truncate(24*time.Hour).Add(15*time.Hour)) && q.From.IsZero() {
		t.Fatalf("list query: %+v", q)
	}
	if q.To.Sub(q.From) != 24*time.Hour {
		t.Fatalf("list window span = %v, want 24h", q.To.Sub(q.From))
	}

	// Short page: no next.
	calls.rows = []valueobject.ModelCall{mk(9, "room-a")}
	view, err = app.Calls(t.Context(), "24h", 0, 3, drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if view.Next != nil {
		t.Fatalf("short page next = %d, want nil", *view.Next)
	}
}
