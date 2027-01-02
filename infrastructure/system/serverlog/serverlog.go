// Package serverlog keeps the server's own slog output in a bounded
// in-memory ring so the owner can read it back (the Telemetry page's
// server log) instead of mining stderr/journald. The ring sits
// innermost in the default handler chain as a tee: every record is
// forwarded to the real sink unchanged and copied into the ring with
// secret-shaped attr values redacted. Records older than the ring's
// capacity are overwritten; per-level counts since start are not.
//
// The package also owns the panic trail: OpenPanicFile keeps panic.log —
// recovered records appended by ReportPanic and the runtime's own crash
// output for fatal ones — next to the daily server log.
package serverlog

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// DefaultCapacity is the ring size main builds.
const DefaultCapacity = 5000

// Attr is one rendered log attribute: a dotted key and its text value.
type Attr struct {
	Key   string
	Value string
}

// Entry is one retained log record.
type Entry struct {
	Seq     uint64
	At      time.Time
	Level   slog.Level
	Message string
	Attrs   []Attr
}

// Query filters Entries: a minimum level, a case-insensitive substring
// over the message and attr keys/values, and a Seq cursor (Before > 0
// reads only Seq < Before; 0 is the newest page). Limit defaults to 100
// and is clamped to 500. MinLevel is literal — the zero value is
// slog.LevelInfo, so pass slog.LevelDebug to read everything.
type Query struct {
	MinLevel slog.Level
	Text     string
	Before   uint64
	Limit    int
}

// Counts tallies records by level since the ring was created; overwriting
// an entry never decrements them.
type Counts struct {
	Debug uint64
	Info  uint64
	Warn  uint64
	Error uint64
}

// Ring is a fixed-capacity circular buffer of log entries behind a mutex.
type Ring struct {
	mu        sync.Mutex
	buf       []Entry
	head      int // index the next entry overwrites (oldest once full)
	count     int // entries currently held
	nextSeq   uint64
	startedAt time.Time
	counts    Counts
}

// New creates an empty ring holding at most capacity entries; a
// non-positive capacity selects DefaultCapacity.
func New(capacity int) *Ring {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Ring{
		buf:       make([]Entry, capacity),
		nextSeq:   1,
		startedAt: time.Now(),
	}
}

// Started is when the ring was created — for the production ring, at
// process start.
func (r *Ring) Started() time.Time { return r.startedAt }

// Capacity is the ring's fixed size.
func (r *Ring) Capacity() int { return len(r.buf) }

// Counts answers the per-level tallies since start.
func (r *Ring) Counts() Counts {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts
}

func (r *Ring) appendEntry(e Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = r.nextSeq
	r.nextSeq++
	r.buf[r.head] = e
	r.head = (r.head + 1) % len(r.buf)
	if r.count < len(r.buf) {
		r.count++
	}
	switch {
	case e.Level < slog.LevelInfo:
		r.counts.Debug++
	case e.Level < slog.LevelWarn:
		r.counts.Info++
	case e.Level < slog.LevelError:
		r.counts.Warn++
	default:
		r.counts.Error++
	}
}

// Entries answers the newest-first page matching q. The returned next
// names the last entry's Seq when the page is full (pass it as Before
// for the next page), and is nil otherwise. The slice is never nil.
func (r *Ring) Entries(q Query) ([]Entry, *uint64) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	needle := strings.ToLower(q.Text)
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Entry{}
	for i := 0; i < r.count; i++ {
		// Newest first: walk back from the head.
		idx := (r.head - 1 - i + len(r.buf)*2) % len(r.buf)
		e := r.buf[idx]
		if q.Before > 0 && e.Seq >= q.Before {
			continue
		}
		if e.Level < q.MinLevel {
			continue
		}
		if needle != "" && !matches(e, needle) {
			continue
		}
		out = append(out, e)
		if len(out) == limit {
			break
		}
	}
	var next *uint64
	if len(out) == limit && len(out) > 0 {
		seq := out[len(out)-1].Seq
		next = &seq
	}
	return out, next
}

func matches(e Entry, needle string) bool {
	if strings.Contains(strings.ToLower(e.Message), needle) {
		return true
	}
	for _, a := range e.Attrs {
		if strings.Contains(strings.ToLower(a.Key), needle) || strings.Contains(strings.ToLower(a.Value), needle) {
			return true
		}
	}
	return false
}

// Handler returns the tee: a slog.Handler that appends every record to
// the ring and forwards it to next unchanged. Enabled delegates to next,
// so the ring sees exactly what the real sink sees.
func (r *Ring) Handler(next slog.Handler) slog.Handler {
	return teeHandler{ring: r, next: next}
}

type teeHandler struct {
	ring   *Ring
	next   slog.Handler
	attrs  []slog.Attr
	groups []string
}

func (h teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h teeHandler) Handle(ctx context.Context, record slog.Record) error {
	entry := Entry{
		At:      record.Time,
		Level:   record.Level,
		Message: record.Message,
		Attrs:   []Attr{},
	}
	prefix := ""
	if len(h.groups) > 0 {
		prefix = strings.Join(h.groups, ".") + "."
	}
	// Pre-bound attrs already carry the group prefix in effect when they
	// were bound (see WithAttrs); record attrs take the current groups.
	for _, a := range h.attrs {
		flattenAttrs(&entry, "", a)
	}
	record.Attrs(func(a slog.Attr) bool {
		flattenAttrs(&entry, prefix, a)
		return true
	})
	// Redact after flattening so a secret anywhere in a value is masked
	// before it can be read back; the forwarded record keeps its
	// original values (the next handler's own scrubbing, if any, is its
	// business — stderr output stays byte-identical).
	for i := range entry.Attrs {
		entry.Attrs[i].Value = redact.String(entry.Attrs[i].Value)
	}
	h.ring.appendEntry(entry)
	return h.next.Handle(ctx, record)
}

func (h teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	prefix := ""
	if len(h.groups) > 0 {
		prefix = strings.Join(h.groups, ".") + "."
	}
	bound := make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	bound = append(bound, h.attrs...)
	for _, a := range attrs {
		bound = append(bound, prefixedAttr(prefix, a))
	}
	return teeHandler{ring: h.ring, next: h.next.WithAttrs(attrs), attrs: bound, groups: h.groups}
}

func (h teeHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	groups := append([]string{}, h.groups...)
	groups = append(groups, name)
	return teeHandler{ring: h.ring, next: h.next.WithGroup(name), attrs: h.attrs, groups: groups}
}

// prefixedAttr rewrites a pre-bound attr's key with the group prefix in
// effect where it was bound, so Handle does not double-prefix it.
func prefixedAttr(prefix string, a slog.Attr) slog.Attr {
	if prefix == "" {
		return a
	}
	return slog.Attr{Key: prefix + a.Key, Value: a.Value}
}

// flattenAttrs renders one attr (groups flattened with dotted keys,
// values resolved and stringified) onto the entry.
func flattenAttrs(entry *Entry, prefix string, a slog.Attr) {
	key := prefix + a.Key
	value := a.Value.Resolve()
	if value.Kind() == slog.KindGroup {
		for _, sub := range value.Group() {
			flattenAttrs(entry, key+".", sub)
		}
		return
	}
	entry.Attrs = append(entry.Attrs, Attr{Key: key, Value: value.String()})
}
