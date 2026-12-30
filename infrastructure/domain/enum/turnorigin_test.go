package enum

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestParseTurnOriginKindBoard(t *testing.T) {
	got, ok := ParseTurnOriginKind("board")
	if !ok || got != TurnOriginBoard {
		t.Fatalf("ParseTurnOriginKind(board) = %v, %v", got, ok)
	}
}

// Every declared origin kind is classified as machine or not: the table
// below is the whole set, checked against the constants turnorigin.go
// declares, so a new kind fails here until someone says which side it is on.
func TestEveryTurnOriginIsClassified(t *testing.T) {
	machine := map[TurnOriginKind]bool{
		TurnOriginWeb:          false,
		TurnOriginChannel:      false,
		TurnOriginAutomation:   false,
		TurnOriginConversation: false,
		TurnOriginBoard:        false,
		TurnOriginCompletion:   true,
		TurnOriginEvent:        true,
		TurnOriginContinue:     true,
		TurnOriginAgent:        true,
	}
	for kind := range machine {
		if _, ok := ParseTurnOriginKind(kind.String()); !ok {
			t.Fatalf("origin kind %q is not accepted by ParseTurnOriginKind", kind)
		}
		if got := kind.Machine(); got != machine[kind] {
			t.Fatalf("origin kind %q Machine() = %v, want %v", kind, got, machine[kind])
		}
	}
	if (TurnOriginKind("")).Machine() {
		t.Fatal("the empty origin kind is a machine kind")
	}

	file, err := parser.ParseFile(token.NewFileSet(), "turnorigin.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := vs.Type.(*ast.Ident)
			if !ok || ident.Name != "TurnOriginKind" {
				continue
			}
			for _, expr := range vs.Values {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				declared[v] = true
			}
		}
	}
	for v := range declared {
		if _, ok := machine[TurnOriginKind(v)]; !ok {
			t.Fatalf("turn origin kind %q has no Machine() classification — add it to the table", v)
		}
	}
	for kind := range machine {
		if !declared[kind.String()] {
			t.Fatalf("table key %q names no declared TurnOriginKind constant", kind)
		}
	}
}
