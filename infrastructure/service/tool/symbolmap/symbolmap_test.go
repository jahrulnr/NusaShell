package toolsymbolmap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/symbol"
	"github.com/jahrulnr/nusashell/infrastructure/service/symbol/regex"
)

// testTool wires the tool against a temp workspace and the zero-dep regex
// adapter — the manager's engine choice is not what the tool contract
// pins.
func testTool(t *testing.T, dir string) dservice.Tool {
	t.Helper()
	return testToolOpts(t, dir, false)
}

func testToolOpts(t *testing.T, dir string, includeTests bool) dservice.Tool {
	t.Helper()
	maps := symbol.NewManager(
		func(o symbol.Options) dservice.SymbolIndex { return regex.New(o.MaxFileBytes) },
		func() symbol.Options {
			return symbol.Options{BudgetTokens: 2000, Workers: 1, MaxFileBytes: symbol.MaxFileBytes, IncludeTests: includeTests}
		},
		nil,
	)
	tool, err := New(repoworkspace.NewLocal(), dir, maps)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

// execTool runs one symbol_map call and returns its text.
func execTool(t *testing.T, tool dservice.Tool, ctx context.Context, input string) string {
	t.Helper()
	call, err := entity.NewToolCall("call_test", "symbol_map", input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text
}

func writeNested(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The schema is dual-use: the harness injects it as a record each pass
// and the agent may call it for a bound extra folder's map on demand.
func TestSchemaIsSystemRecord(t *testing.T) {
	tool := testTool(t, t.TempDir())
	s := tool.Schema()
	if s.Name() != "symbol_map" || !s.CallableBySystem() || !s.CallableByAgent() {
		t.Fatalf("symbol_map must serve system and agent, got %+v", s)
	}
	if s.Permission() != enum.ToolPermissionGeneral {
		t.Fatalf("want general permission, got %s", s.Permission())
	}
	params := string(s.Parameters())
	if !strings.Contains(params, `"include_tests"`) ||
		!strings.Contains(params, "any directory inside one of them") {
		t.Fatalf("schema must expose include_tests and descendant scope, got:\n%s", params)
	}
	if !strings.Contains(s.Description(), "subdirectories") ||
		!strings.Contains(s.Description(), "include_tests") {
		t.Fatalf("description must name descendant scope and include_tests, got:\n%s", s.Description())
	}
}

// A bare {"path": <extra>} call is the on-demand mode: it must wait for
// and return that folder's map, and a repeat call must serve the cached
// bytes without another build.
func TestExecuteOnDemandBoundFolder(t *testing.T) {
	ws, extra := t.TempDir(), t.TempDir()
	writeFile(t, ws, "main.go", "package main\n\nfunc main() {}\n")
	writeFile(t, extra, "x.go", "package x\n\nfunc OnDemand() {}\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	ctx = dservice.WithExtraFolders(ctx, []string{extra})
	call, err := entity.NewToolCall("call_test", "symbol_map", `{"path":"`+extra+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "is being built") {
		t.Fatalf("on-demand must wait for the map, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "OnDemand") {
		t.Fatalf("on-demand map missing the extra folder's symbol:\n%s", res.Text)
	}
	t.Logf("first on-demand call: %s", time.Since(start).Round(time.Millisecond))
	start = time.Now()
	res2, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Text != res.Text || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("cached call should be identical and cheap (%s)", time.Since(start))
	}
}

// An agent calling the exact workspace root is still on-demand: the
// injection/record distinction is the call type, not whether the input
// happened to carry the harness's folders field.
func TestExecuteAgentExactWorkspaceWaitsForMap(t *testing.T) {
	ws := t.TempDir()
	writeNested(t, ws, "main.go", "package main\n\nfunc ExactRootSym() {}\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	out := execTool(t, tool, ctx, `{"path":"`+ws+`"}`)
	if strings.Contains(out, "is being built") {
		t.Fatalf("agent exact-root call must wait for the map, got:\n%s", out)
	}
	if !strings.Contains(out, "ExactRootSym") {
		t.Fatalf("agent exact-root call must render the workspace map, got:\n%s", out)
	}
}

// A path outside the conversation's bound folders is refused with a
// list of what's allowed — the tool never maps arbitrary roots.
func TestExecuteRejectsUnboundPath(t *testing.T) {
	ws, extra := t.TempDir(), t.TempDir()
	writeFile(t, ws, "main.go", "package main\n")
	writeFile(t, extra, "x.go", "package x\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	ctx = dservice.WithExtraFolders(ctx, []string{extra})
	call, err := entity.NewToolCall("call_test", "symbol_map", `{"path":"/etc"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "not a folder bound") || !strings.Contains(res.Text, extra) {
		t.Fatalf("rejection must name the bound folders, got:\n%s", res.Text)
	}
}

// A descendant of the workspace is accepted and scoped: the map is
// keyed on the subtree itself, so root-only and sibling symbols stay out.
func TestExecuteDescendantInsideWorkspaceScoped(t *testing.T) {
	ws := t.TempDir()
	writeNested(t, ws, "root.go", "package main\n\nfunc RootOnly() {}\n")
	writeNested(t, ws, "sub/deep.go", "package sub\n\nfunc DeepSym() {}\n")
	writeNested(t, ws, "sibling/other.go", "package sibling\n\nfunc SiblingSym() {}\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	sub := filepath.Join(ws, "sub")
	out := execTool(t, tool, ctx, `{"path":"`+sub+`"}`)
	if strings.Contains(out, "is being built") {
		t.Fatalf("descendant on-demand must wait for its map, got:\n%s", out)
	}
	if !strings.Contains(out, "DeepSym") ||
		strings.Contains(out, "RootOnly") || strings.Contains(out, "SiblingSym") {
		t.Fatalf("descendant map must be scoped to the subtree, got:\n%s", out)
	}
	if !strings.Contains(out, "symbol map for "+sub+" ") {
		t.Fatalf("descendant map must be labeled with the subtree path, got:\n%.200s", out)
	}
}

// A descendant of an extra (bound) folder is likewise accepted and scoped.
func TestExecuteDescendantInsideExtraScoped(t *testing.T) {
	ws, extra := t.TempDir(), t.TempDir()
	writeNested(t, ws, "main.go", "package main\n\nfunc main() {}\n")
	writeNested(t, extra, "top.go", "package extra\n\nfunc ExtraRoot() {}\n")
	writeNested(t, extra, "nested/deep.go", "package nested\n\nfunc ExtraDeep() {}\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	ctx = dservice.WithExtraFolders(ctx, []string{extra})
	sub := filepath.Join(extra, "nested")
	out := execTool(t, tool, ctx, `{"path":"`+sub+`"}`)
	if !strings.Contains(out, "ExtraDeep") || strings.Contains(out, "ExtraRoot") {
		t.Fatalf("extra descendant map must be scoped, got:\n%s", out)
	}
}

// The exact-prefix sibling trap: root ".../app" must not authorize
// ".../application" — the Rel-based check refuses it and names the roots.
func TestExecuteRejectsPrefixSibling(t *testing.T) {
	base := t.TempDir()
	app := filepath.Join(base, "app")
	application := filepath.Join(base, "application")
	writeNested(t, app, "main.go", "package main\n\nfunc main() {}\n")
	writeNested(t, application, "x.go", "package application\n\nfunc Trap() {}\n")
	tool := testTool(t, app)
	ctx := dservice.WithWorkspaceDir(context.Background(), app)
	out := execTool(t, tool, ctx, `{"path":"`+application+`"}`)
	if !strings.Contains(out, "not a folder bound") || !strings.Contains(out, app) {
		t.Fatalf("prefix sibling must be refused naming bound roots, got:\n%s", out)
	}
	if strings.Contains(out, "Trap") {
		t.Fatalf("refusal must not leak the sibling's symbols, got:\n%s", out)
	}
}

// Test files are hidden by default; a per-call include_tests shows them
// on the same index, and explicit false overrides a configured true.
func TestExecuteIncludeTestsOverride(t *testing.T) {
	ws := t.TempDir()
	writeNested(t, ws, "sub/prod.go", "package sub\n\nfunc ProdSym() {}\n")
	writeNested(t, ws, "sub/prod_test.go", "package sub\n\nfunc TestHelperSym() {}\n")
	sub := filepath.Join(ws, "sub")

	tool := testTool(t, ws) // configured IncludeTests=false
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	def := execTool(t, tool, ctx, `{"path":"`+sub+`"}`)
	if !strings.Contains(def, "ProdSym") || strings.Contains(def, "TestHelperSym") {
		t.Fatalf("default must hide test-file symbols, got:\n%s", def)
	}
	withTests := execTool(t, tool, ctx, `{"path":"`+sub+`","include_tests":true}`)
	if !strings.Contains(withTests, "TestHelperSym") {
		t.Fatalf("include_tests:true must show test symbols, got:\n%s", withTests)
	}

	toolTrue := testToolOpts(t, ws, true)
	shown := execTool(t, toolTrue, ctx, `{"path":"`+sub+`"}`)
	if !strings.Contains(shown, "TestHelperSym") {
		t.Fatalf("configured include_tests must show test symbols by default, got:\n%s", shown)
	}
	hidden := execTool(t, toolTrue, ctx, `{"path":"`+sub+`","include_tests":false}`)
	if strings.Contains(hidden, "TestHelperSym") {
		t.Fatalf("explicit include_tests:false must override configured true, got:\n%s", hidden)
	}
}

// Test filtering is multi-language: JS/TS `.test.` and Python `_test.py`
// hide by default beside Go, while a production `contest.js` stays.
func TestExecuteIncludeTestsMultiLanguage(t *testing.T) {
	ws := t.TempDir()
	writeNested(t, ws, "sub/prod.go", "package sub\n\nfunc ProdSym() {}\n")
	writeNested(t, ws, "sub/app.test.ts", "export function TsTestSym() {}\n")
	writeNested(t, ws, "sub/foo_test.py", "def py_test_sym():\n    pass\n")
	writeNested(t, ws, "sub/contest.js", "export function ProdContestJs() {}\n")
	sub := filepath.Join(ws, "sub")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)

	def := execTool(t, tool, ctx, `{"path":"`+sub+`"}`)
	if !strings.Contains(def, "ProdSym") || !strings.Contains(def, "ProdContestJs") {
		t.Fatalf("production symbols must render by default:\n%s", def)
	}
	if strings.Contains(def, "TsTestSym") || strings.Contains(def, "py_test_sym") {
		t.Fatalf("multi-language test symbols must hide by default:\n%s", def)
	}
	withTests := execTool(t, tool, ctx, `{"path":"`+sub+`","include_tests":true}`)
	if !strings.Contains(withTests, "TsTestSym") || !strings.Contains(withTests, "py_test_sym") {
		t.Fatalf("include_tests:true must render multi-language test symbols:\n%s", withTests)
	}
}

// Scoping directly into a tests folder: relative paths lose the
// `tests` segment, but the basename still classifies them as test
// material by default; include_tests:true shows them.
func TestExecuteScopedTestsFolderFiltering(t *testing.T) {
	ws := t.TempDir()
	writeNested(t, ws, "web/prod.ts", "export function WebProd() {}\n")
	writeNested(t, ws, "web/tests/foo.ts", "export function ScopedTestSym() {}\n")
	testsDir := filepath.Join(ws, "web", "tests")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)

	def := execTool(t, tool, ctx, `{"path":"`+testsDir+`"}`)
	if strings.Contains(def, "ScopedTestSym") || strings.Contains(def, "WebProd") {
		t.Fatalf("scoped tests folder must hide its declarations by default:\n%s", def)
	}
	withTests := execTool(t, tool, ctx, `{"path":"`+testsDir+`","include_tests":true}`)
	if !strings.Contains(withTests, "ScopedTestSym") {
		t.Fatalf("include_tests:true must show scoped tests declarations:\n%s", withTests)
	}
}

// The hydration pass stays non-blocking: a system-shaped call on a cold
// workspace returns "being built" immediately rather than parking on
// the build like the on-demand path does.
func TestExecuteSystemCallNeverBlocks(t *testing.T) {
	dir := t.TempDir()
	for i := range 50 {
		writeFile(t, dir, fmt.Sprintf("f%02d.go", i), "package x\n")
	}
	tool := testTool(t, dir)
	ctx := dservice.WithWorkspaceDir(context.Background(), dir)
	call, err := entity.NewToolCall("call_test", "symbol_map", `{"path":"`+dir+`"}`, enum.TooltypeInjection)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("system call blocked %s on a cold build", time.Since(start))
	}
	if !strings.Contains(res.Text, "is being built") {
		t.Fatalf("cold system call should announce the build, got:\n%.200s", res.Text)
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The hydration gate is the application's rule, not the tool's: a folder
// the gate keeps out of a room's orientation record still maps when the
// model asks for it by path. Here the extra folder carries no project
// marker at all — the on-demand call answers with its map anyway.
func TestOnDemandMapWorksForGatedRoot(t *testing.T) {
	ws, gated := t.TempDir(), t.TempDir()
	writeFile(t, ws, "main.go", "package main\n\nfunc main() {}\n")
	writeFile(t, gated, "draft.go", "package draft\n\nfunc Draft() {}\n")
	tool := testTool(t, ws)
	ctx := dservice.WithWorkspaceDir(context.Background(), ws)
	ctx = dservice.WithExtraFolders(ctx, []string{gated})
	call, err := entity.NewToolCall("call_test", "symbol_map", `{"path":"`+gated+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "is being built") || !strings.Contains(res.Text, "Draft") {
		t.Fatalf("on-demand must map a gated root, got:\n%s", res.Text)
	}
}

func TestExecuteYieldsMapAfterBuild(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := testTool(t, dir)
	call, err := entity.NewToolCall("call_test", "symbol_map", "{}", enum.TooltypeInjection)
	if err != nil {
		t.Fatal(err)
	}
	// First render announces the build; the record then lands once the
	// background index commits.
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "is being built") {
		t.Fatalf("first execute should announce the build, got:\n%s", res.Text)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err = tool.Execute(context.Background(), call, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(res.Text, "symbol map for "+dir+" — declarations only") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(res.Text, "function    main :3") {
		t.Fatalf("map should list main(), got:\n%s", res.Text)
	}
}

// TestProbeLatency measures one Map call against a real directory —
// point SYMBOLMAP_PROBE_DIR at a big, marker-less root (a home dir) to
// verify the guard keeps a turn's cost trivial. Skipped unless the env
// var names a directory.
func TestProbeLatency(t *testing.T) {
	dir := os.Getenv("SYMBOLMAP_PROBE_DIR")
	if dir == "" {
		t.Skip("set SYMBOLMAP_PROBE_DIR to measure")
	}
	tool := testTool(t, dir)
	call, err := entity.NewToolCall("call_test", "symbol_map", "{}", enum.TooltypeInjection)
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for i, elapsed := 0, time.Duration(0); i < 3; i++ {
		start := time.Now()
		res, err := tool.Execute(context.Background(), call, nil)
		if err != nil {
			t.Fatal(err)
		}
		elapsed = time.Since(start)
		text = res.Text
		t.Logf("pass %d: %s — %s", i+1, elapsed, firstLine(text))
	}
	_ = text
}

func firstLine(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return before
	}
	return s
}
