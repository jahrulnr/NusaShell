package valueobject

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The four raw room facts live behind RoomMarks and its methods: a
// caller outside the domain and the storage codec asks the role or the
// marks for the decision, never a field. This walk fails on a selector
// Resident, WatchOf, SidekickOf, CriticOf, or Sandboxed whose operand is a Marks
// value — X.Marks, X.Marks(), or an identifier named marks.
func TestRoomMarksFieldsStayBehindTheValue(t *testing.T) {
	root := marksModuleRoot(t)
	var bad []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "infrastructure/domain/") ||
			rel == "infrastructure/delivery/http/conversation/dto.go" || // renders the wire fields from i.Marks.*
			rel == "application/job/input.go" || // the stored input document keeps its released keys
			strings.HasPrefix(rel, "infrastructure/repository/conversation/") {
			return nil
		}
		bad = append(bad, roomMarkViolations(t, rel, path)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("a raw room mark is read outside the domain:\n%s\nask the role or the marks for the decision; add a method in infrastructure/domain when none fits", strings.Join(bad, "\n"))
	}
}

// roomMarkViolations lists the line of every raw mark one file reads.
func roomMarkViolations(t *testing.T, rel, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	var bad []string
	for _, sel := range rawMarkReads(file) {
		bad = append(bad, rel+":"+strconv.Itoa(fset.Position(sel.Pos()).Line)+": "+sel.Sel.Name)
	}
	return bad
}

// rawMarkReads is the check itself: every selector that reaches a raw mark
// field through a RoomMarks value.
func rawMarkReads(file *ast.File) []*ast.SelectorExpr {
	var reads []*ast.SelectorExpr
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Resident", "WatchOf", "SidekickOf", "CriticOf", "Sandboxed":
			if marksOperand(sel.X) {
				reads = append(reads, sel)
			}
		}
		return true
	})
	return reads
}

// marksOperand reports whether x is a RoomMarks value: X.Marks, the
// call X.Marks(), or an identifier named marks.
func marksOperand(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name == "marks"
	case *ast.SelectorExpr:
		return v.Sel.Name == "Marks"
	case *ast.CallExpr:
		if sel, ok := v.Fun.(*ast.SelectorExpr); ok {
			return sel.Sel.Name == "Marks"
		}
	}
	return false
}

// The check bites: the same walker run over source snippets answers
// good and bad.
func TestRoomMarksSourceCheckCatchesViolations(t *testing.T) {
	for _, tc := range []struct {
		name    string
		src     string
		violate int
	}{
		{"field through Marks()", `package p
func f(conv *C) { _ = conv.Marks().Sandboxed }`, 1},
		{"field through Marks value", `package p
func f(info I) { _ = info.Marks.SidekickOf }`, 1},
		{"field through marks ident", `package p
func f(marks M) { _ = marks.Resident }`, 1},
		{"field through marks call ident", `package p
func f() { _ = marks().WatchOf }`, 0}, // marks() is a call, not the value
		{"role method", `package p
func f(conv *C) { _ = conv.Role() }`, 0},
		{"marks method", `package p
func f(conv *C) { _ = conv.Marks().Confined() }`, 0},
		{"other type's field", `package p
func f(au A) { _ = au.Sandboxed() }`, 0},
		{"doc field", `package p
func f(doc D) { _ = doc.SidekickOf }`, 0},
		{"parent call", `package p
func f(marks M) { _ = marks.Parent() }`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "snippet.go", tc.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			got := len(rawMarkReads(file))
			if got != tc.violate {
				t.Fatalf("violations = %d, want %d", got, tc.violate)
			}
		})
	}
}

func marksModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
