package symbol

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	svc "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// memRoot is a SymbolRoot over a mutable file map — tests mutate files
// between calls to exercise the change detector. walks counts visited
// files so probes can be proven to stop early; walkDelay simulates a
// slow remote walk.
type memRoot struct {
	mu        sync.Mutex
	files     map[string]string
	walks     atomic.Int64
	walkDelay time.Duration
}

func (r *memRoot) Walk(ctx context.Context, visit func(rel string, size int64) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rels := make([]string, 0, len(r.files))
	for rel := range r.files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.walkDelay > 0 {
			time.Sleep(r.walkDelay)
		}
		r.walks.Add(1)
		if err := visit(rel, int64(len(r.files[rel]))); err != nil {
			if err == fs.SkipAll {
				return nil
			}
			return err
		}
	}
	return nil
}

func (r *memRoot) ReadFile(_ context.Context, rel string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	body, ok := r.files[rel]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(body), nil
}

func (r *memRoot) write(rel, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[rel] = body
}

func (r *memRoot) remove(rel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, rel)
}

// countingIndex returns fixed symbols and records how many builds ran.
type countingIndex struct {
	calls atomic.Int64
	syms  []svc.Symbol
	done  chan struct{} // closed once the first Index returns
}

func (i *countingIndex) Index(context.Context, svc.SymbolRoot) ([]svc.Symbol, error) {
	i.calls.Add(1)
	select {
	case <-i.done:
	default:
		close(i.done)
	}
	return i.syms, nil
}

type mapStore struct {
	mu    sync.Mutex
	items map[string]svc.CachedIndex
}

func (s *mapStore) Load(key string) (svc.CachedIndex, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[key]
	return v, ok
}

func (s *mapStore) Save(key string, idx svc.CachedIndex) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]svc.CachedIndex{}
	}
	s.items[key] = idx
	return nil
}

func testManager(idx svc.SymbolIndex, store CacheStore) *Manager {
	return NewManager(
		func(Options) svc.SymbolIndex { return idx },
		func() Options { return Options{BudgetTokens: 2000, Workers: 1, MaxFileBytes: MaxFileBytes} },
		store,
	)
}

func opener(root svc.SymbolRoot) func(context.Context) (svc.SymbolRoot, error) {
	return func(context.Context) (svc.SymbolRoot, error) { return root, nil }
}

func waitBuild(t *testing.T, idx *countingIndex) {
	t.Helper()
	select {
	case <-idx.done:
	case <-time.After(5 * time.Second):
		t.Fatal("index build did not run")
	}
	// The done channel closes before state lands; give the goroutine a
	// moment to commit, then poll the observable state through Map.
	time.Sleep(20 * time.Millisecond)
}

func TestManagerServesBuildingThenMap(t *testing.T) {
	root := &memRoot{files: map[string]string{"main.go": "package main\n\nfunc main() {}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "main.go", Lang: "go", Kind: "function", Name: "main", Line: 3, Public: false}}}
	m := testManager(idx, nil)

	first := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(first, "is being built") {
		t.Fatalf("first serve should announce a build, got:\n%s", first)
	}
	waitBuild(t, idx)
	second := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.HasPrefix(second, "symbol map for /ws — declarations only") {
		t.Fatalf("expected rendered map, got:\n%s", second)
	}
	if !strings.Contains(second, "func main :3") && !strings.Contains(second, "main") {
		t.Fatalf("map missing symbol:\n%s", second)
	}
	third := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if third != second {
		t.Fatal("steady-state serves must be byte-identical for dedup")
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("unchanged files must not rebuild, got %d builds", idx.calls.Load())
	}
}

func TestManagerFileChangeTriggersRebuild(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\ntype A struct{}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Lang: "go", Kind: "type", Name: "A", Line: 3}}}
	m := testManager(idx, nil)

	m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	waitBuild(t, idx)
	m.Map(context.Background(), "ws", "/ws", opener(root), nil)

	root.write("b.go", "package b\n\nfunc B() {}\n")
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if strings.Contains(out, "is being built") {
		t.Fatalf("changed files must serve the stale map, not churn to 'being built':\n%s", out)
	}
	if !strings.Contains(out, "A :3") {
		t.Fatalf("the stale map should still serve while rebuilding:\n%s", out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for idx.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if idx.calls.Load() != 2 {
		t.Fatalf("hash change must trigger exactly one rebuild, got %d", idx.calls.Load())
	}
}

func TestManagerSingleFlight(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n"}}
	idx := &countingIndex{done: make(chan struct{})}
	m := testManager(idx, nil)
	// Two serves during the same build window share one build.
	m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(out, "is being built") {
		t.Fatalf("in-flight build should keep the marker, got:\n%s", out)
	}
	time.Sleep(100 * time.Millisecond)
	if n := idx.calls.Load(); n != 1 {
		t.Fatalf("concurrent serves must single-flight, got %d builds", n)
	}
}

func TestManagerDiskCacheServesWithoutBuild(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Lang: "go", Kind: "function", Name: "A", Line: 3, Public: true}}}
	store := &mapStore{}

	first := testManager(idx, store)
	first.Map(context.Background(), "ws", "/ws", opener(root), nil)
	waitBuild(t, idx)
	first.Map(context.Background(), "ws", "/ws", opener(root), nil)

	// A fresh manager (new process) serves the persisted map with no
	// rebuild at all.
	second := testManager(idx, store)
	out := second.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.HasPrefix(out, "symbol map for /ws — declarations only") {
		t.Fatalf("disk cache should serve the map immediately, got:\n%s", out)
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("warm cache must not rebuild, got %d builds", idx.calls.Load())
	}
}

func TestManagerStaleDiskCacheServesWhileRebuilding(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Lang: "go", Kind: "function", Name: "A", Line: 3, Public: true}}}
	store := &mapStore{}

	first := testManager(idx, store)
	first.Map(context.Background(), "ws", "/ws", opener(root), nil)
	waitBuild(t, idx)
	first.Map(context.Background(), "ws", "/ws", opener(root), nil)

	// Restart with the tree one file ahead of the persisted index: the
	// cache is still a servable stale baseline, and its inventory makes
	// the nonzero freshness count cheap instead of unavailable.
	root.write("b.go", "package b\n\nfunc B() {}\n")
	second := testManager(idx, store)
	out := second.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if strings.Contains(out, "is being built") || !strings.Contains(out, "A :3") {
		t.Fatalf("stale disk cache must serve while rebuilding, got:\n%s", out)
	}
	if line := freshnessOf(t, out); !strings.Contains(line, "1 file changed since") {
		t.Fatalf("stale disk cache must count the added file, got:\n%s", line)
	}
	deadline := time.Now().Add(5 * time.Second)
	for idx.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if idx.calls.Load() != 2 {
		t.Fatalf("stale disk cache must still trigger exactly one rebuild, got %d", idx.calls.Load())
	}
}

func TestManagerSkipsUnsupportedFiles(t *testing.T) {
	root := &memRoot{files: map[string]string{
		"a.go":        "package a\n\nfunc A() {}\n",
		"notes.weird": "not a source file\n",
	}}
	idx := &scopedIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Lang: "go", Kind: "function", Name: "A", Line: 3}}}
	m := testManager(idx, nil)
	m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	waitBuild(t, &idx.countingIndex)
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(out, "1 files skipped: unsupported language") {
		t.Fatalf("expected skip footer, got:\n%s", out)
	}
}

// boolp is the per-call includeTests override pointer.
func boolp(b bool) *bool { return &b }

// freshnessOf extracts line 2 of a successful render and checks its
// timestamp parses as RFC3339.
func freshnessOf(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[1], "index built ") {
		t.Fatalf("second line must be the freshness line, got:\n%s", out)
	}
	ts := strings.TrimPrefix(lines[1], "index built ")
	ts, rest, _ := strings.Cut(ts, ";")
	if _, err := time.Parse(time.RFC3339, ts); err != nil {
		t.Fatalf("freshness timestamp %q must parse as RFC3339: %v", ts, err)
	}
	if !strings.Contains(rest, "call symbol_map again to refresh") {
		t.Fatalf("freshness line must name the refresh call, got:\n%s", lines[1])
	}
	return lines[1]
}

// serveClean drives a manager to a committed clean render and returns it.
func serveClean(t *testing.T, m *Manager, root *memRoot, idx *countingIndex) string {
	t.Helper()
	m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	waitBuild(t, idx)
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.HasPrefix(out, "symbol map for /ws — declarations only") {
		t.Fatalf("expected clean map, got:\n%s", out)
	}
	return out
}

func TestManagerFreshnessLineStartsAtZero(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Kind: "function", Name: "A", Line: 3}}}
	m := testManager(idx, nil)
	out := serveClean(t, m, root, idx)
	if line := freshnessOf(t, out); !strings.Contains(line, "0 files changed since") {
		t.Fatalf("clean render must report 0 changed, got:\n%s", line)
	}
	// Steady serves stay byte-identical (clean hash, cached render).
	if again := m.Map(context.Background(), "ws", "/ws", opener(root), nil); again != out {
		t.Fatal("clean serves must be byte-identical for dedup")
	}
}

// gatedIndex lets the first build through and parks later builds until
// released, so a test can observe stale renders deterministically.
type gatedIndex struct {
	countingIndex
	entered chan struct{}
	release chan struct{}
}

func (i *gatedIndex) Index(ctx context.Context, _ svc.SymbolRoot) ([]svc.Symbol, error) {
	n := i.calls.Add(1)
	if n == 1 {
		close(i.done)
		return i.syms, nil
	}
	select {
	case i.entered <- struct{}{}:
	default:
	}
	select {
	case <-i.release:
		return i.syms, nil
	case <-ctx.Done():
		return i.syms, ctx.Err()
	}
}

func TestManagerStaleRenderReportsChangedCount(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	idx := &gatedIndex{
		countingIndex: countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Kind: "function", Name: "A", Line: 3}}},
		entered:       make(chan struct{}, 1),
		release:       make(chan struct{}),
	}
	m := testManager(idx, nil)
	clean := serveClean(t, m, root, &idx.countingIndex)
	if line := freshnessOf(t, clean); !strings.Contains(line, "0 files changed since") {
		t.Fatalf("baseline must be 0 changed, got:\n%s", line)
	}

	// Add a file: the stale render re-renders with count 1 (singular).
	root.write("b.go", "package b\n\nfunc B() {}\n")
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(out, "A :3") || strings.Contains(out, "is being built") {
		t.Fatalf("dirty probe must serve the stale map, got:\n%s", out)
	}
	if line := freshnessOf(t, out); !strings.Contains(line, "1 file changed since") {
		t.Fatalf("added file must count once (singular), got:\n%s", line)
	}
	select {
	case <-idx.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("rebuild did not start")
	}

	// Size-change an indexed file while the rebuild is parked: count 2.
	root.write("a.go", "package a\n\nfunc A() {}\n\nfunc A2() {}\n")
	out = m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if line := freshnessOf(t, out); !strings.Contains(line, "2 files changed since") {
		t.Fatalf("added + size-changed must count 2, got:\n%s", line)
	}

	// Remove the added file: only the size change remains.
	root.remove("b.go")
	out = m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if line := freshnessOf(t, out); !strings.Contains(line, "1 file changed since") {
		t.Fatalf("removing the added file must drop the count back to 1, got:\n%s", line)
	}

	close(idx.release)
}

func TestChangedCountUnits(t *testing.T) {
	indexed := map[string]int64{"a.go": 10, "b.go": 20, "c.go": 30}
	cases := []struct {
		name  string
		pr    probeResult
		want  int
		known bool
	}{
		{"unchanged", probeResult{fileSizes: map[string]int64{"a.go": 10, "b.go": 20, "c.go": 30}}, 0, true},
		{"added", probeResult{fileSizes: map[string]int64{"a.go": 10, "b.go": 20, "c.go": 30, "d.go": 5}}, 1, true},
		{"deleted", probeResult{fileSizes: map[string]int64{"a.go": 10, "b.go": 20}}, 1, true},
		{"size changed", probeResult{fileSizes: map[string]int64{"a.go": 10, "b.go": 21, "c.go": 30}}, 1, true},
		{"mixed", probeResult{fileSizes: map[string]int64{"a.go": 11, "d.go": 5}}, 4, true},
		{"nil indexed", probeResult{fileSizes: map[string]int64{"a.go": 10}}, 0, false},
		{"nil probe inventory", probeResult{}, 0, false},
		{"file cap truncated", probeResult{fileSizes: map[string]int64{"a.go": 10}, truncated: "file cap"}, 0, false},
		{"time cap truncated", probeResult{fileSizes: map[string]int64{"a.go": 10}, truncated: "time cap"}, 0, false},
	}
	for _, tc := range cases {
		got, known := changedCount(indexed, tc.pr)
		if tc.name == "nil indexed" {
			got, known = changedCount(nil, tc.pr)
		}
		if got != tc.want || known != tc.known {
			t.Errorf("%s: changedCount = (%d,%v), want (%d,%v)", tc.name, got, known, tc.want, tc.known)
		}
	}
}

func TestManagerNilInventoryDiskCacheOmitsCount(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	pr, err := probe(context.Background(), root, nil, MaxFileBytes, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	built := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	store := &mapStore{items: map[string]svc.CachedIndex{
		"ws": {
			Root: "/ws", FileHash: pr.hash, BuiltAt: built, // FileSizes deliberately nil (old record)
			Symbols: []svc.Symbol{{Path: "a.go", Kind: "function", Name: "A", Line: 3}},
			Files:   1, Total: 1,
		},
	}}
	idx := &countingIndex{done: make(chan struct{})}
	m := testManager(idx, store)
	out := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	line := freshnessOf(t, out)
	if strings.Contains(line, "changed since") || !strings.Contains(line, "index built 2026-01-02T") {
		t.Fatalf("nil inventory must omit only the count clause, got:\n%s", line)
	}
	if idx.calls.Load() != 0 {
		t.Fatal("disk cache hit must not rebuild")
	}
}

func TestManagerTestFilteringDefaultAndOverride(t *testing.T) {
	root := &memRoot{files: map[string]string{
		"main.go":      "package main\n\nfunc Prod() {}\n",
		"main_test.go": "package main\n\nfunc TestHelper() {}\n",
	}}
	syms := []svc.Symbol{
		{Path: "main.go", Kind: "function", Name: "Prod", Line: 3},
		{Path: "main_test.go", Kind: "function", Name: "TestHelper", Line: 3},
	}
	idx := &countingIndex{done: make(chan struct{}), syms: syms}
	m := testManager(idx, nil) // configured IncludeTests=false
	serveClean(t, m, root, idx)

	def := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(def, "Prod") || strings.Contains(def, "TestHelper") || strings.Contains(def, "main_test.go") {
		t.Fatalf("default render must hide test-file symbols, got:\n%s", def)
	}
	withTests := m.Map(context.Background(), "ws", "/ws", opener(root), boolp(true))
	if !strings.Contains(withTests, "TestHelper") {
		t.Fatalf("includeTests=true must render test symbols, got:\n%s", withTests)
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("override must render without a rebuild, got %d builds", idx.calls.Load())
	}
	// Per-mode caches do not bleed: explicit false and default hide again.
	if again := m.Map(context.Background(), "ws", "/ws", opener(root), boolp(false)); strings.Contains(again, "TestHelper") {
		t.Fatalf("explicit false must hide test symbols again, got:\n%s", again)
	}
	if again := m.Map(context.Background(), "ws", "/ws", opener(root), nil); again != def {
		t.Fatal("default render after override must be the cached default bytes")
	}
	// The indexed superset was never mutated by filtering.
	if len(idx.syms) != 2 {
		t.Fatalf("index superset mutated: %d symbols", len(idx.syms))
	}
}

// Test filtering is multi-language (enum.IsTestPath is the single
// vocabulary): test files across languages hide by default and render
// on override, while production names merely containing "test" stay.
func TestManagerTestFilteringMultiLanguage(t *testing.T) {
	files := map[string]string{
		"main.go":          "package main\n\nfunc ProdMain() {}\n",
		"web/tests/foo.ts": "export function TsInTestsDir() {}\n",
		"foo.test.ts":      "export function TsDotTest() {}\n",
		"foo_test.py":      "def py_test_sym():\n    pass\n",
		"FooTest.java":     "class FooTest {}\n",
		"Contest.java":     "class Contest {}\n",
		"contest.js":       "export function ProdContestJs() {}\n",
		"latest.py":        "def prod_latest():\n    pass\n",
		"attest.ts":        "export function ProdAttest() {}\n",
	}
	syms := []svc.Symbol{
		{Path: "main.go", Kind: "function", Name: "ProdMain", Line: 3},
		{Path: "web/tests/foo.ts", Kind: "function", Name: "TsInTestsDir", Line: 1},
		{Path: "foo.test.ts", Kind: "function", Name: "TsDotTest", Line: 1},
		{Path: "foo_test.py", Kind: "function", Name: "PyTestSym", Line: 1},
		{Path: "FooTest.java", Kind: "function", Name: "JavaTestSym", Line: 1},
		{Path: "Contest.java", Kind: "function", Name: "ProdContest", Line: 1},
		{Path: "contest.js", Kind: "function", Name: "ProdContestJs", Line: 1},
		{Path: "latest.py", Kind: "function", Name: "ProdLatest", Line: 1},
		{Path: "attest.ts", Kind: "function", Name: "ProdAttest", Line: 1},
	}
	root := &memRoot{files: files}
	idx := &countingIndex{done: make(chan struct{}), syms: syms}
	m := testManager(idx, nil)
	serveClean(t, m, root, idx)

	def := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	for _, prod := range []string{"ProdMain", "ProdContest", "ProdContestJs", "ProdLatest", "ProdAttest"} {
		if !strings.Contains(def, prod) {
			t.Fatalf("production symbol %s must render by default:\n%s", prod, def)
		}
	}
	for _, test := range []string{"TsInTestsDir", "TsDotTest", "PyTestSym", "JavaTestSym"} {
		if strings.Contains(def, test) {
			t.Fatalf("test symbol %s must hide by default:\n%s", test, def)
		}
	}
	withTests := m.Map(context.Background(), "ws", "/ws", opener(root), boolp(true))
	for _, test := range []string{"TsInTestsDir", "TsDotTest", "PyTestSym", "JavaTestSym"} {
		if !strings.Contains(withTests, test) {
			t.Fatalf("includeTests=true must render %s:\n%s", test, withTests)
		}
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("multi-language override must render without a rebuild, got %d builds", idx.calls.Load())
	}
}

// Scoping straight into a tests folder: relative symbol paths lost
// the `tests` segment, so the filter must evaluate basename/rel —
// default renders nothing, override shows the scoped declarations.
func TestManagerScopedTestsRootFiltering(t *testing.T) {
	root := &memRoot{files: map[string]string{
		"foo.ts":    "export function ScopedFoo() {}\n",
		"helper.ts": "export function ScopedHelper() {}\n",
	}}
	syms := []svc.Symbol{
		{Path: "foo.ts", Kind: "function", Name: "ScopedFoo", Line: 1},
		{Path: "helper.ts", Kind: "function", Name: "ScopedHelper", Line: 1},
	}
	idx := &countingIndex{done: make(chan struct{}), syms: syms}
	m := testManager(idx, nil)
	key, label := "/repo/web/tests", "/repo/web/tests"

	m.Map(context.Background(), key, label, opener(root), nil)
	waitBuild(t, idx)
	def := m.Map(context.Background(), key, label, opener(root), nil)
	if strings.Contains(def, "ScopedFoo") || strings.Contains(def, "ScopedHelper") {
		t.Fatalf("scoped tests root must hide its declarations by default:\n%s", def)
	}
	withTests := m.Map(context.Background(), key, label, opener(root), boolp(true))
	if !strings.Contains(withTests, "ScopedFoo") || !strings.Contains(withTests, "ScopedHelper") {
		t.Fatalf("override must show the scoped tests declarations:\n%s", withTests)
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("override must render without a rebuild, got %d builds", idx.calls.Load())
	}
}

// A default-scale (3000-token) render over 2000 files in 100 folders:
// the budget cuts most files, but the omission footer is aggregated —
// the whole record stays in the KB range with a bounded line count
// (the old per-file list alone was tens of KB / well over a thousand
// lines for this fixture shape).
func TestManagerLargeOmissionStaysBoundedAtDefaultBudget(t *testing.T) {
	root := &memRoot{files: map[string]string{}}
	var syms []svc.Symbol
	for d := range 100 {
		for f := range 20 {
			rel := fmt.Sprintf("d%03d/f%02d.go", d, f)
			root.files[rel] = "package x\n\nfunc Sym() {}\n"
			syms = append(syms, svc.Symbol{Path: rel, Kind: "function", Name: fmt.Sprintf("Sym%03d_%02d", d, f), Line: 3})
		}
	}
	idx := &countingIndex{done: make(chan struct{}), syms: syms}
	m := NewManager(
		func(Options) svc.SymbolIndex { return idx },
		func() Options {
			return Options{BudgetTokens: 3000, Workers: 1, MaxFileBytes: MaxFileBytes}
		},
		nil,
	)
	out := serveClean(t, m, root, idx)
	if !strings.Contains(out, "omitted by top-level folder") {
		t.Fatalf("large omission set must aggregate by folder:\n%.400s", out)
	}
	if !strings.Contains(out, "more folders (") {
		t.Fatalf("remainder folders must fold into one line:\n%.400s", out[strings.Index(out, "omitted (budget)"):])
	}
	if len(out) >= 15000 {
		t.Fatalf("default-budget record must stay < 15000 bytes, got %d", len(out))
	}
	if lines := strings.Count(out, "\n") + 1; lines >= 1200 {
		t.Fatalf("default-budget record must stay < 1200 lines, got %d", lines)
	}
}

func TestManagerConfiguredIncludeTestsDefault(t *testing.T) {
	root := &memRoot{files: map[string]string{
		"main.go":      "package main\n\nfunc Prod() {}\n",
		"main_test.go": "package main\n\nfunc TestHelper() {}\n",
	}}
	syms := []svc.Symbol{
		{Path: "main.go", Kind: "function", Name: "Prod", Line: 3},
		{Path: "main_test.go", Kind: "function", Name: "TestHelper", Line: 3},
	}
	idx := &countingIndex{done: make(chan struct{}), syms: syms}
	m := NewManager(
		func(Options) svc.SymbolIndex { return idx },
		func() Options {
			return Options{BudgetTokens: 2000, Workers: 1, MaxFileBytes: MaxFileBytes, IncludeTests: true}
		},
		nil,
	)
	serveClean(t, m, root, idx)
	if out := m.Map(context.Background(), "ws", "/ws", opener(root), nil); !strings.Contains(out, "TestHelper") {
		t.Fatalf("configured IncludeTests=true must be the default, got:\n%s", out)
	}
	if out := m.Map(context.Background(), "ws", "/ws", opener(root), boolp(false)); strings.Contains(out, "TestHelper") {
		t.Fatalf("explicit false must override the configured default, got:\n%s", out)
	}
}

// scopedIndex reports .go files only — notes.weird lands in the skip
// footer and outside the file hash.
type scopedIndex struct{ countingIndex }

func (i *scopedIndex) IndexesFile(rel string) bool { return strings.HasSuffix(rel, ".go") }

// IsBuilding is the provisional-render predicate the tool declares to the
// application: the first-build marker and the wait line that follows it
// are provisional, a real map and a skip verdict are final.
func TestIsBuilding(t *testing.T) {
	final := mapText("/ws", nil, probeResult{}, 0, 0, false, 0, false, time.Now(), 0, true)
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"first build", buildingText("/ws"), true},
		{"wait line", buildingText("/ws") + "\n… index still building — call again shortly", true},
		{"final map", final, false},
		{"skip verdict", skipText("/home/user", "is not a project root (no marker, >2000 files)"), false},
	}
	for _, tc := range cases {
		if got := IsBuilding(tc.text); got != tc.want {
			t.Errorf("%s: IsBuilding = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestManagerBudgetChangeRerendersWithoutRebuild(t *testing.T) {
	root := &memRoot{files: map[string]string{"a.go": "package a\n\nfunc A() {}\n"}}
	idx := &countingIndex{done: make(chan struct{}), syms: []svc.Symbol{{Path: "a.go", Kind: "function", Name: "A", Line: 3}}}
	budget := 1
	m := NewManager(
		func(Options) svc.SymbolIndex { return idx },
		func() Options { return Options{BudgetTokens: budget, Workers: 1, MaxFileBytes: MaxFileBytes} },
		nil,
	)
	small := serveClean(t, m, root, idx)
	if strings.Contains(small, "function    A") {
		t.Fatalf("tiny budget fixture must omit the symbol block, got:\n%s", small)
	}
	budget = 2000
	raised := m.Map(context.Background(), "ws", "/ws", opener(root), nil)
	if !strings.Contains(raised, "function    A") {
		t.Fatalf("live budget raise must re-render the same index, got:\n%s", raised)
	}
	if idx.calls.Load() != 1 {
		t.Fatalf("budget re-render must not rebuild the index, got %d builds", idx.calls.Load())
	}
	budget = 1
	if again := m.Map(context.Background(), "ws", "/ws", opener(root), nil); again != small {
		t.Fatal("returning to the small budget must serve its cached render")
	}
}
