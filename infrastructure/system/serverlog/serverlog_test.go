package serverlog

import (
	"context"
	"log/slog"
	"strings"
	"testing"
)

// captureHandler is the tee's downstream: it records what it was handed
// so tests can prove forwarding and Enabled delegation.
type captureHandler struct {
	enabled bool
	records []capturedRecord
	attrs   []slog.Attr
	groups  []string
}

type capturedRecord struct {
	Level   slog.Level
	Message string
	Attrs   []slog.Attr
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return h.enabled }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	rec := capturedRecord{Level: r.Level, Message: r.Message}
	r.Attrs(func(a slog.Attr) bool {
		rec.Attrs = append(rec.Attrs, a)
		return true
	})
	h.records = append(h.records, rec)
	return nil
}

func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.attrs = append(append([]slog.Attr{}, h.attrs...), attrs...)
	return &clone
}

func (h *captureHandler) WithGroup(name string) slog.Handler {
	clone := *h
	clone.groups = append(append([]string{}, h.groups...), name)
	return &clone
}

func newLogger(capacity int, enabled bool) (*Ring, *captureHandler, *slog.Logger) {
	ring := New(capacity)
	next := &captureHandler{enabled: enabled}
	return ring, next, slog.New(ring.Handler(next))
}

func attrMap(e Entry) map[string]string {
	out := map[string]string{}
	for _, a := range e.Attrs {
		out[a.Key] = a.Value
	}
	return out
}

// Wrapping past capacity keeps the newest entries; counts since start
// are unaffected by the overwrite.
func TestRingWrapsKeepingNewestAndCounts(t *testing.T) {
	ring, _, log := newLogger(3, true)
	for i := 0; i < 5; i++ {
		log.Info("tick", "i", i)
	}
	if ring.Capacity() != 3 {
		t.Fatalf("capacity = %d, want 3", ring.Capacity())
	}
	entries, next := ring.Entries(Query{MinLevel: slog.LevelDebug, Limit: 3})
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3 (capacity)", len(entries))
	}
	if entries[0].Message != "tick" || attrMap(entries[0])["i"] != "4" {
		t.Fatalf("newest = %+v, want i=4", entries[0])
	}
	if entries[2].Seq != 3 || attrMap(entries[2])["i"] != "2" {
		t.Fatalf("oldest retained = %+v, want seq 3 i=2 (1,2 overwritten)", entries[2])
	}
	if next == nil || *next != 3 {
		t.Fatalf("next = %v, want 3 on a full page", next)
	}
	if c := ring.Counts(); c.Info != 5 {
		t.Fatalf("counts = %+v, want Info 5 despite overwrite", c)
	}
	if ring.Started().IsZero() {
		t.Fatal("started must be set")
	}
}

// The tee forwards every record to next unchanged while copying it into
// the ring, and Enabled delegates.
func TestTeeForwardsUnchanged(t *testing.T) {
	ring, next, log := newLogger(10, true)
	log.Warn("careful", "k", "v")
	if len(next.records) != 1 || next.records[0].Level != slog.LevelWarn || next.records[0].Message != "careful" {
		t.Fatalf("forwarded: %+v", next.records)
	}
	if len(next.records[0].Attrs) != 1 || next.records[0].Attrs[0].Key != "k" || next.records[0].Attrs[0].Value.String() != "v" {
		t.Fatalf("forwarded attrs: %+v", next.records[0].Attrs)
	}
	entries, _ := ring.Entries(Query{})
	if len(entries) != 1 || entries[0].Level != slog.LevelWarn {
		t.Fatalf("ring entries: %+v", entries)
	}
	// Disabled downstream: Enabled says no, and slog drops the record
	// before either sink sees it.
	_, next2, log2 := newLogger(10, false)
	if log2.Handler().Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("Enabled must delegate to next")
	}
	log2.Info("dropped")
	if len(next2.records) != 0 {
		t.Fatalf("disabled handler forwarded: %+v", next2.records)
	}
}

// WithAttrs pre-binds into every entry; WithGroup prefixes keys with
// "group." — including pre-bound attrs bound after the group, and not
// those bound before it.
func TestWithAttrsAndGroups(t *testing.T) {
	ring, _, base := newLogger(10, true)
	base.With("before", 1).WithGroup("g").With("after", 2).Info("grouped", "rec", 3)

	entries, _ := ring.Entries(Query{})
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	attrs := attrMap(entries[0])
	if attrs["before"] != "1" {
		t.Fatalf("pre-group attr = %q, want 1 (no prefix)", attrs["before"])
	}
	if attrs["g.after"] != "2" {
		t.Fatalf("post-group attr = %q, want 2 under g.", attrs["g.after"])
	}
	if attrs["g.rec"] != "3" {
		t.Fatalf("record attr = %q, want 3 under g.", attrs["g.rec"])
	}
	if _, leaked := attrs["g.before"]; leaked {
		t.Fatalf("before leaked under group: %v", attrs)
	}

	// A group-valued record attr flattens with dotted keys.
	ring2, _, log2 := newLogger(10, true)
	log2.Info("nested", slog.Group("db", slog.String("host", "h1"), slog.Int("port", 5432)))
	entries, _ = ring2.Entries(Query{})
	attrs = attrMap(entries[0])
	if attrs["db.host"] != "h1" || attrs["db.port"] != "5432" {
		t.Fatalf("group flatten: %v", attrs)
	}
	_ = ring
}

// Secret-shaped values are redacted in the ring.
func TestRedaction(t *testing.T) {
	ring, _, log := newLogger(10, true)
	log.Info("key given", "api_key", "sk-1234567890abcdefghij", "note", "the sk-1234567890abcdefghij leaked")
	entries, _ := ring.Entries(Query{})
	attrs := attrMap(entries[0])
	for k, v := range attrs {
		if strings.Contains(v, "sk-1234") {
			t.Fatalf("attr %q still carries the secret: %q", k, v)
		}
	}
	if attrs["api_key"] == "" {
		t.Fatalf("redacted value must remain visible as a mask: %v", attrs)
	}
}

// Level, text, and Seq-cursor filters, plus paging.
func TestFiltersAndPaging(t *testing.T) {
	ring, _, log := newLogger(100, true)
	log.Debug("alpha debug")
	log.Info("alpha info", "room", " kitchen")
	log.Warn("beta warn")
	log.Error("alpha error")

	// Level filter.
	entries, _ := ring.Entries(Query{MinLevel: slog.LevelWarn})
	if len(entries) != 2 || entries[0].Message != "alpha error" {
		t.Fatalf("warn+: %+v", entries)
	}
	// Text filter is case-insensitive over message and attr values.
	entries, _ = ring.Entries(Query{MinLevel: slog.LevelDebug, Text: "ALPHA"})
	if len(entries) != 3 {
		t.Fatalf("text ALPHA = %d, want 3", len(entries))
	}
	entries, _ = ring.Entries(Query{MinLevel: slog.LevelDebug, Text: "KITCHEN"})
	if len(entries) != 1 || entries[0].Message != "alpha info" {
		t.Fatalf("attr text: %+v", entries)
	}
	// Counts by level.
	if c := ring.Counts(); c.Debug != 1 || c.Info != 1 || c.Warn != 1 || c.Error != 1 {
		t.Fatalf("counts: %+v", c)
	}
	// Paging: limit 2, then Before the last.
	page1, next := ring.Entries(Query{MinLevel: slog.LevelDebug, Limit: 2})
	if len(page1) != 2 || page1[0].Seq <= page1[1].Seq {
		t.Fatalf("page1: %+v", page1)
	}
	if next == nil || *next != page1[1].Seq {
		t.Fatalf("next = %v, want %d", next, page1[1].Seq)
	}
	page2, _ := ring.Entries(Query{MinLevel: slog.LevelDebug, Limit: 2, Before: *next})
	if len(page2) != 2 || page2[0].Seq != page1[1].Seq-1 {
		t.Fatalf("page2: %+v", page2)
	}
	// The final page drains exactly: before the oldest, nothing.
	page3, next3 := ring.Entries(Query{MinLevel: slog.LevelDebug, Limit: 2, Before: page2[1].Seq})
	if len(page3) != 0 || next3 != nil {
		t.Fatalf("page3 = %+v next %v, want empty/nil", page3, next3)
	}
	if page3 == nil {
		t.Fatal("entries must be non-nil")
	}
	// Limit clamps: default 100, max 500.
	big, _ := ring.Entries(Query{MinLevel: slog.LevelDebug, Limit: 99999})
	if len(big) != 4 {
		t.Fatalf("clamped entries = %d", len(big))
	}
}
