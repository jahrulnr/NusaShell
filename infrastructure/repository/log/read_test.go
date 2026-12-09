package repolog

import (
	"os"
	"path/filepath"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// seedRotated writes n records with a tiny MaxLines so rotation seals
// real gzip archives, then returns the logger and the write order.
func seedRotated(t *testing.T) *Logger {
	t.Helper()
	dir := t.TempDir()
	l, err := New(dir, Options{MaxLines: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	kinds := []string{"provider.request", "provider.response", "provider.error", "send.ok", "provider.stream", "provider.response", "turn.done"}
	for i, kind := range kinds {
		if err := l.Append(t.Context(), kind, map[string]any{"n": i, "note": "needle"}); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// Read answers newest-first across the live file and the sealed gzip
// archives, after a real rotation.
func TestReadAcrossRotation(t *testing.T) {
	l := seedRotated(t)
	// 7 records at 3 per file: segs 0,1 sealed (3+3), active holds 1.
	var segCount int
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".gz" {
			segCount++
		}
	}
	if segCount != 2 {
		t.Fatalf("sealed segments = %d, want 2 (files %v)", segCount, entries)
	}

	recs, err := l.Read(t.Context(), drepo.LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 7 {
		t.Fatalf("records = %d, want 7", len(recs))
	}
	wantKinds := []string{"turn.done", "provider.response", "provider.stream", "send.ok", "provider.error", "provider.response", "provider.request"}
	for i, want := range wantKinds {
		if recs[i].Kind != want {
			t.Fatalf("record %d kind = %q, want %q (all: %v)", i, recs[i].Kind, want, recs)
		}
	}
	for i := 1; i < len(recs); i++ {
		if recs[i].At.After(recs[i-1].At) {
			t.Fatalf("not newest-first at %d: %v after %v", i, recs[i].At, recs[i-1].At)
		}
	}
	if len(recs[0].Data) == 0 {
		t.Fatal("data payload must ride the record")
	}
}

// Kind prefix ("provider."), exact kind, text, and Before filters.
func TestReadFilters(t *testing.T) {
	l := seedRotated(t)

	prefix, err := l.Read(t.Context(), drepo.LogQuery{Kind: "provider."})
	if err != nil {
		t.Fatal(err)
	}
	if len(prefix) != 5 {
		t.Fatalf("prefix page = %d, want 5 provider.* records", len(prefix))
	}
	for _, r := range prefix {
		if r.Kind[:9] != "provider." {
			t.Fatalf("prefix leaked %q", r.Kind)
		}
	}

	exact, err := l.Read(t.Context(), drepo.LogQuery{Kind: "provider.response"})
	if err != nil {
		t.Fatal(err)
	}
	if len(exact) != 2 {
		t.Fatalf("exact page = %d, want 2", len(exact))
	}

	// Text matches against the raw line, case-insensitively.
	text, err := l.Read(t.Context(), drepo.LogQuery{Text: "NEEDLE"})
	if err != nil {
		t.Fatal(err)
	}
	if len(text) != 7 {
		t.Fatalf("text page = %d, want 7 (every seeded line carries it)", len(text))
	}
	none, err := l.Read(t.Context(), drepo.LogQuery{Text: "absent-phrase"})
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("absent text = %d records, want 0", len(none))
	}

	// Paging with Before (strictly older), limit 3 at a time.
	all, err := l.Read(t.Context(), drepo.LogQuery{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	older, err := l.Read(t.Context(), drepo.LogQuery{Limit: 3, Before: all[len(all)-1].At})
	if err != nil {
		t.Fatal(err)
	}
	if len(older) != 3 || !older[0].At.Before(all[len(all)-1].At) {
		t.Fatalf("before page: %v (cursor %v)", older, all[len(all)-1].At)
	}
}

// Kinds counts every retained record across active + archives, count desc.
func TestKinds(t *testing.T) {
	l := seedRotated(t)
	kinds, err := l.Kinds(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{
		"provider.response": 2,
		"provider.request":  1,
		"provider.error":    1,
		"provider.stream":   1,
		"send.ok":           1,
		"turn.done":         1,
	}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %+v, want %v", kinds, want)
	}
	total := 0
	for _, k := range kinds {
		if want[k.Kind] != k.Count {
			t.Fatalf("kind %q count %d, want %d", k.Kind, k.Count, want[k.Kind])
		}
		total += k.Count
	}
	if total != 7 {
		t.Fatalf("total counted = %d, want 7", total)
	}
	for i := 1; i < len(kinds); i++ {
		if kinds[i].Count > kinds[i-1].Count {
			t.Fatalf("kinds not count-desc: %+v", kinds)
		}
	}
}

// A corrupt line inside the active file is skipped, not fatal.
func TestReadSkipsCorruptLine(t *testing.T) {
	dir := t.TempDir()
	l, err := New(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.Append(t.Context(), "good.one", map[string]any{"n": 1}); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(t.Context(), "good.two", map[string]any{"n": 2}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, activeFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"ts\":\"not-a-time\",\"kind\":\"bogus\"}\nnot json at all\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	recs, err := l.Read(t.Context(), drepo.LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 {
		t.Fatalf("records = %d, want 2 (corrupt lines skipped): %v", len(recs), recs)
	}
}
