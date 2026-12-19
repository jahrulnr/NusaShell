package service

import (
	"context"
	"slices"
	"testing"
)

func TestSandboxScopeRoundTrip(t *testing.T) {
	if _, ok := SandboxFrom(context.Background()); ok {
		t.Fatal("a bare context must not carry a sandbox scope")
	}
	ctx := WithSandbox(context.Background(), SandboxScope{
		ReadOnly:  []string{"/ro"},
		ReadWrite: []string{"/rw"},
	})
	scope, ok := SandboxFrom(ctx)
	if !ok {
		t.Fatal("SandboxFrom found no bound scope")
	}
	if !slices.Equal(scope.ReadOnly, []string{"/ro"}) || !slices.Equal(scope.ReadWrite, []string{"/rw"}) {
		t.Fatalf("scope = %+v", scope)
	}
}

// The bound scope is a clone: mutating the caller's slices after binding
// must not reach what the turn runs under.
func TestSandboxScopeIsCopiedOnBind(t *testing.T) {
	ro := []string{"/ro"}
	rw := []string{"/rw"}
	ctx := WithSandbox(context.Background(), SandboxScope{ReadOnly: ro, ReadWrite: rw})
	ro[0], rw[0] = "/mutated", "/mutated"
	scope, _ := SandboxFrom(ctx)
	if scope.ReadOnly[0] != "/ro" || scope.ReadWrite[0] != "/rw" {
		t.Fatalf("bound scope aliases the caller's slices: %+v", scope)
	}
}
