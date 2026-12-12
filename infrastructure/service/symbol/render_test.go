package symbol

import (
	"strings"
	"testing"

	svc "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func fn(path, name string, line int) svc.Symbol {
	return svc.Symbol{Path: path, Kind: "function", Name: name, Line: line}
}

// Budget omission names the wholly-cut files in render order after the
// count line, and still counts them.
func TestRenderOmissionNamesWhollyCutFiles(t *testing.T) {
	syms := []svc.Symbol{
		fn("a.go", "Aaa", 1),
		fn("b.go", "Bbb", 1),
		fn("c.go", "Ccc", 1),
	}
	// 10 tokens = 40 chars: only the first block fits.
	text, emitted := RenderDetail(syms, Policy{Budget: 10})
	if len(emitted) != 1 || emitted[0].Name != "Aaa" {
		t.Fatalf("expected only Aaa emitted, got %v\n%s", emitted, text)
	}
	want := "… 2 more files, 2 symbols omitted (budget); omitted files:\n  - b.go\n  - c.go\n"
	if !strings.Contains(text, want) {
		t.Fatalf("omission footer mismatch, want %q in:\n%s", want, text)
	}
}

// A file partly cut by MaxPerFile is not a budget omission: the file
// is already visible and its own "+N more" marker carries that partial
// cut. The omission list names files missing from the render entirely.
func TestRenderMaxPerFileCutIsNotBudgetOmission(t *testing.T) {
	syms := []svc.Symbol{
		fn("a.go", "A1", 1),
		fn("a.go", "A2", 2),
		fn("a.go", "A3", 3),
		fn("b.go", "B1", 1),
	}
	text, emitted := RenderDetail(syms, Policy{MaxPerFile: 1})
	if len(emitted) != 2 {
		t.Fatalf("expected A1+B1 emitted, got %v\n%s", emitted, text)
	}
	if strings.Contains(text, "omitted (budget)") || strings.Contains(text, "  - a.go") {
		t.Fatalf("MaxPerFile cut must not be reported as a budget omission:\n%s", text)
	}
	if !strings.Contains(text, "… +2 more") {
		t.Fatalf("partial file must keep its in-file cut marker:\n%s", text)
	}
}

// More omissions than MaxOmissionEntries across more top-level folders
// than the cap: the footer aggregates by folder (first-omission order,
// at most MaxOmissionEntries entries) and folds the remainder into one
// line — bounded, never one line per file.
func TestRenderOmissionAggregatesLargeSetsByFolder(t *testing.T) {
	syms := []svc.Symbol{fn("aaa/first.go", "First", 1)}
	for i := range 16 {
		dir := "b" + string(rune('a'+i)) // ba..bp
		syms = append(syms, fn(dir+"/f.go", "Omitted"+dir, 1))
	}
	// Only the first block fits the 40-char budget.
	text, emitted := RenderDetail(syms, Policy{Budget: 10})
	if len(emitted) != 1 || emitted[0].Name != "First" {
		t.Fatalf("expected only First emitted, got %v\n%s", emitted, text)
	}
	idx := strings.Index(text, "… 16 more files, 16 symbols omitted (budget); omitted by top-level folder:")
	if idx < 0 {
		t.Fatalf("large omission set must use folder aggregation:\n%s", text)
	}
	footer := text[idx:]
	if !strings.Contains(footer, "  - ba/ — 1 file, 1 symbol\n") {
		t.Fatalf("first omitted folder must be named first:\n%s", footer)
	}
	if n := strings.Count(footer, "\n  - "); n != MaxOmissionEntries {
		t.Fatalf("group entries must be capped at %d, got %d:\n%s", MaxOmissionEntries, n, footer)
	}
	if !strings.Contains(footer, "  … and 4 more folders (4 files, 4 symbols)\n") {
		t.Fatalf("remainder must fold into one closing line:\n%s", footer)
	}
	// Explicit bound: header + cap entries + remainder line, and a
	// byte ceiling the old per-file list (16 lines for 16 files here,
	// unbounded in general) could not guarantee.
	if lines := strings.Count(strings.TrimSuffix(footer, "\n"), "\n") + 1; lines > MaxOmissionEntries+2 {
		t.Fatalf("footer lines %d exceed bound %d:\n%s", lines, MaxOmissionEntries+2, footer)
	}
	if len(footer) > 900 {
		t.Fatalf("footer bytes %d exceed explicit 900-byte bound:\n%s", len(footer), footer)
	}
}

// Root-level omitted files aggregate under `(root)` in the large-set
// shape, in first-omission order after the named folders.
func TestRenderOmissionRootGroup(t *testing.T) {
	syms := []svc.Symbol{fn("aaa/f.go", "First", 1), fn("r1.go", "Root1", 1), fn("r2.go", "Root2", 1)}
	for i := range 11 {
		dir := "d" + string(rune('a'+i)) + "/f.go" // da..dk, lexical before r*.go
		syms = append(syms, fn(dir, "Omitted", 1))
	}
	text, _ := RenderDetail(syms, Policy{Budget: 10})
	if !strings.Contains(text, "… 13 more files, 13 symbols omitted (budget); omitted by top-level folder:") {
		t.Fatalf("13 omissions must use folder aggregation:\n%s", text)
	}
	if !strings.Contains(text, "  - (root) — 2 files, 2 symbols\n") {
		t.Fatalf("root files must aggregate under (root):\n%s", text)
	}
	if strings.Contains(text, "more folders") {
		t.Fatalf("12 groups fit the cap exactly; no remainder line expected:\n%s", text)
	}
}

// No omission, no footer.
func TestRenderNoOmissionNoFooter(t *testing.T) {
	text, _ := RenderDetail([]svc.Symbol{fn("a.go", "Aaa", 1)}, Policy{Budget: 1000})
	if strings.Contains(text, "omitted") {
		t.Fatalf("complete render must not claim omissions:\n%s", text)
	}
}
