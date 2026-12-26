package toolfile

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appfilesearch "github.com/jahrulnr/nusashell/application/filesearch"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

// searchRepo is a git worktree with ignored build output and
// dependencies beside the source.
func searchRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	for name, data := range map[string]string{
		".gitignore":              "node_modules/\nbuild/\n*.log\n",
		"main.go":                 "package main\n\nfunc main() { Serve() }\n",
		"server/serve.go":         "package server\n\n// Serve starts it.\nfunc Serve() {}\n",
		"web/app.ts":              "export const serve = () => Serve();\n",
		"node_modules/x/index.js": "function Serve() {}\n",
		"build/out.go":            "func Serve() {}\n",
		"debug.log":               "Serve failed\n",
		"assets/logo.png":         "\x89PNG\r\n\x1a\n\x00\x00Serve",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return root
}

func runSearch(t *testing.T, root, input string) string {
	t.Helper()
	tool, err := NewFileSearchTool(repoworkspace.NewLocal(), root)
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("s1", "search", input, enum.TooltypeOrigin)
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text
}

func TestSearchSkipsWhatGitIgnores(t *testing.T) {
	root := searchRepo(t)
	out := runSearch(t, root, `{"pattern":"Serve\\(\\)"}`)
	for _, want := range []string{"main.go:3: func main() { Serve() }", "server/serve.go:4: func Serve() {}", "web/app.ts:1:"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, noise := range []string{"node_modules", "build/", "debug.log", "logo.png"} {
		if strings.Contains(out, noise) {
			t.Errorf("ignored or binary %q searched:\n%s", noise, out)
		}
	}
	if !strings.HasSuffix(out, "[search: 3 matches in 5 files searched]") {
		t.Errorf("summary: %s", out)
	}
}

func TestSearchByGlobPathAndCase(t *testing.T) {
	root := searchRepo(t)
	if out := runSearch(t, root, `{"glob":"*.go"}`); out != "main.go\nserver/serve.go\n[search: 2 files]" {
		t.Fatalf("glob by name:\n%s", out)
	}
	if out := runSearch(t, root, `{"glob":"server/**"}`); out != "server/serve.go\n[search: 1 files]" {
		t.Fatalf("glob by path:\n%s", out)
	}
	if out := runSearch(t, root, `{"glob":"*.{ts,go}","pattern":"serve","ignore_case":true,"path":"web"}`); !strings.HasPrefix(out, "web/app.ts:1:") {
		t.Fatalf("path, braces and case:\n%s", out)
	}
	if out := runSearch(t, root, `{"pattern":"Serve","path":"server/serve.go"}`); !strings.HasPrefix(out, "server/serve.go:3: // Serve starts it.") {
		t.Fatalf("a file path searches that file:\n%s", out)
	}
	if out := runSearch(t, root, `{"pattern":"Serve","max_results":1}`); !strings.Contains(out, "[search: first 1 matches;") {
		t.Fatalf("limit:\n%s", out)
	}
	if out := runSearch(t, root, `{"pattern":"nothing-here"}`); out != "no matches" {
		t.Fatalf("no match: %s", out)
	}
}

// The regex and glob answers are frozen: meaning mode must not move a
// byte of them.
func TestSearchRegexGlobSnapshot(t *testing.T) {
	root := searchRepo(t)
	for _, tc := range []struct{ in, want string }{
		{`{"pattern":"Serve"}`, "main.go:3: func main() { Serve() }\nserver/serve.go:3: // Serve starts it.\nserver/serve.go:4: func Serve() {}\nweb/app.ts:1: export const serve = () => Serve();\n[search: 4 matches in 5 files searched]"},
		{`{"pattern":"serve","ignore_case":true}`, "main.go:3: func main() { Serve() }\nserver/serve.go:1: package server\nserver/serve.go:3: // Serve starts it.\nserver/serve.go:4: func Serve() {}\nweb/app.ts:1: export const serve = () => Serve();\n[search: 5 matches in 5 files searched]"},
		{`{"pattern":"Serve","path":"server"}`, "server/serve.go:3: // Serve starts it.\nserver/serve.go:4: func Serve() {}\n[search: 2 matches in 1 files searched]"},
		{`{"glob":"*.go"}`, "main.go\nserver/serve.go\n[search: 2 files]"},
		{`{"glob":"**/*.ts"}`, "web/app.ts\n[search: 1 files]"},
		{`{"glob":"*.go","path":"server"}`, "server/serve.go\n[search: 1 files]"},
		{`{"pattern":"zzz_no_match"}`, "no matches"},
		{`{"pattern":"Serve","max_results":2}`, "main.go:3: func main() { Serve() }\nserver/serve.go:3: // Serve starts it.\n[search: first 2 matches; narrow the pattern, glob or path for the rest]"},
	} {
		if got := runSearch(t, root, tc.in); got != tc.want {
			t.Errorf("input %s\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

// fakeMeaning is a FileMeaning stand-in that records the root, query and
// include decisions and answers a canned result.
type fakeMeaning struct {
	res       appfilesearch.Result
	err       error
	root      string
	query     string
	includeFn func(path string) bool
}

func (f *fakeMeaning) Meaning(_ context.Context, root, query string, include func(string) bool) (appfilesearch.Result, error) {
	f.root, f.query, f.includeFn = root, query, include
	if f.err != nil {
		return appfilesearch.Result{}, f.err
	}
	return f.res, nil
}

func runSearchMeaning(t *testing.T, root string, fm FileMeaning, input string) (string, *fakeMeaning) {
	t.Helper()
	tool, err := NewFileSearchTool(repoworkspace.NewLocal(), root)
	if err != nil {
		t.Fatal(err)
	}
	tool.UseFileMeaning(fm)
	call, _ := entity.NewToolCall("s1", "search", input, enum.TooltypeOrigin)
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text, fm.(*fakeMeaning)
}

func TestSearchMeaningRendersHits(t *testing.T) {
	root := searchRepo(t)
	fm := &fakeMeaning{res: appfilesearch.Result{
		State:    "on",
		Indexing: "complete",
		Hits: []appfilesearch.Hit{
			{Path: "server/serve.go", StartLine: 3, EndLine: 4, Score: 0.52, Text: "// Serve starts it.\nfunc Serve() {}"},
			{Path: "main.go", StartLine: 3, EndLine: 3, Score: 0.31, Text: "func main() { Serve() }"},
		},
	}}
	out, got := runSearchMeaning(t, root, fm, `{"pattern":"how does serving start","meaning":true}`)
	if got.root != root || got.query != "how does serving start" {
		t.Fatalf("seam got root=%q query=%q", got.root, got.query)
	}
	want := "meaning: on\nindexing: complete\nserver/serve.go:3-4  score 0.52\n// Serve starts it.\nfunc Serve() {}\n\nmain.go:3-3  score 0.31\nfunc main() { Serve() }\n"
	if out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
}

func TestSearchMeaningStates(t *testing.T) {
	root := searchRepo(t)
	for _, state := range []string{"off", "unavailable", "no_consent"} {
		fm := &fakeMeaning{res: appfilesearch.Result{State: state}}
		out, _ := runSearchMeaning(t, root, fm, `{"pattern":"q","meaning":true}`)
		want := "meaning: " + state + "\nno passages matched\n"
		if out != want {
			t.Errorf("state %s: out = %q, want %q", state, out, want)
		}
	}
}

// No seam wired answers off, and a meaning call without a pattern is a
// tool error before the seam sees it.
func TestSearchMeaningNoSeamAndNoPattern(t *testing.T) {
	root := searchRepo(t)
	tool, err := NewFileSearchTool(repoworkspace.NewLocal(), root)
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("s1", "search", `{"pattern":"q","meaning":true}`, enum.TooltypeOrigin)
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "meaning: off\nno passages matched\n" {
		t.Fatalf("no-seam out = %q", res.Text)
	}

	call, _ = entity.NewToolCall("s1", "search", `{"meaning":true,"glob":"*.go"}`, enum.TooltypeOrigin)
	if _, err := tool.Execute(context.Background(), call, nil); err == nil {
		t.Fatal("meaning without pattern succeeded")
	}
}

// A file path scopes the index to its folder and the include predicate
// admits only that file; glob keeps filtering on the workspace-relative
// path.
func TestSearchMeaningFilePathAndGlob(t *testing.T) {
	root := searchRepo(t)
	fm := &fakeMeaning{res: appfilesearch.Result{State: "on", Indexing: "complete"}}
	out, got := runSearchMeaning(t, root, fm, `{"pattern":"q","meaning":true,"path":"server/serve.go","glob":"*.go"}`)
	_ = out
	wantRoot := filepath.Join(root, "server")
	if got.root != wantRoot {
		t.Fatalf("index root = %q, want %q", got.root, wantRoot)
	}
	if got.includeFn == nil || !got.includeFn("serve.go") || got.includeFn("other.go") {
		t.Fatal("include did not scope to serve.go")
	}

	// glob *.ts rejects the .go file through the workspace-relative name
	fm2 := &fakeMeaning{res: appfilesearch.Result{State: "on"}}
	_, got2 := runSearchMeaning(t, root, fm2, `{"pattern":"q","meaning":true,"path":"server/serve.go","glob":"*.ts"}`)
	if got2.includeFn("serve.go") {
		t.Fatal("glob *.ts admitted serve.go")
	}
}

// A directory path keeps chunk paths relative to it and the glob sees
// the path-prefixed workspace-relative name.
func TestSearchMeaningDirPathPrefix(t *testing.T) {
	root := searchRepo(t)
	fm := &fakeMeaning{res: appfilesearch.Result{State: "on"}}
	_, got := runSearchMeaning(t, root, fm, `{"pattern":"q","meaning":true,"path":"server","glob":"server/*.go"}`)
	if got.root != filepath.Join(root, "server") {
		t.Fatalf("index root = %q", got.root)
	}
	if !got.includeFn("serve.go") || got.includeFn("app.ts") {
		t.Fatal("include wrong for dir scope")
	}
}

// A live database and its companions are skipped like any unreadable
// file: search never opens them, so their contents cannot match.
func TestSearchSkipsLiveDatabaseFiles(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db+"-wal", []byte("needle in the wal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("needle here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	out := runSearch(t, root, `{"pattern":"needle"}`)
	if !strings.Contains(out, "notes.txt") {
		t.Fatalf("notes.txt missing from\n%s", out)
	}
	if strings.Contains(out, "a.db") {
		t.Fatalf("live database file searched:\n%s", out)
	}
}

// The texts a remote prefilter may look for: every line the expression
// matches holds one of them, and "none" is always a safe answer.
func TestRequiredLiterals(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want string // joined with |
		fold bool
	}{
		{`func Serve\(`, "func Serve(", false},
		{`(?:foo|barbaz)+\d`, "foo|barbaz", false},
		{`a.*longer`, "longer", false},
		{`x?`, "", false},
		{`foo|\w+`, "", false},
		{`[abc]{3}`, "", false},
		{`(foo){0,2}`, "", false},
		{`(?i)serve`, "ERVE", true}, // S also folds with U+017F
		{`(?i)token`, "TO", true},   // K also folds with U+212A
		{`(?i)café`, "CAF", true},   // É is not an ASCII letter
		{`one\ntwo`, "", false},     // no line holds it
		{`(?:)`, "", false},
	} {
		got, fold := requiredLiterals(tc.expr)
		if joined := strings.Join(got, "|"); !strings.EqualFold(joined, tc.want) || (joined != "" && fold != tc.fold) {
			t.Errorf("requiredLiterals(%s) = %q fold %v, want %q fold %v", tc.expr, joined, fold, tc.want, tc.fold)
		}
	}
}

// More files than one scan batch still answer in walk order, and the count
// covers every file searched.
func TestSearchAcrossBatches(t *testing.T) {
	root := t.TempDir()
	for i := range searchBatch + 3 {
		body := "nothing\n"
		if i == 0 || i == searchBatch+2 {
			body = "needle\n"
		}
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%05d.txt", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := runSearch(t, root, `{"pattern":"needle"}`)
	want := fmt.Sprintf("f00000.txt:1: needle\nf%05d.txt:1: needle\n[search: 2 matches in %d files searched]", searchBatch+2, searchBatch+3)
	if out != want {
		t.Fatalf("got\n%s\nwant\n%s", out, want)
	}
}
