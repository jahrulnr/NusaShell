package toolmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// The pool caches one in-process connection per room and server across
// turns. Each call must still run under its own caller's contact rules:
// the same room calling first scoped, then unscoped, then differently
// scoped sees exactly each call's own ContactAccessFrom answer.
func TestPooledCallReadsItsOwnContactAccess(t *testing.T) {
	seen := make(chan string, 4)
	server := mcp.Server{
		Name: "probe", Version: "1",
		Tools: []mcp.Tool{{Name: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(ctx context.Context, name string, args json.RawMessage) (mcp.Result, error) {
			rules, scoped := dservice.ContactAccessFrom(ctx)
			seen <- fmt.Sprintf("scoped=%v tools=%v", scoped, rules.Tools)
			return mcp.TextResult("ok"), nil
		},
	}

	connects := 0
	pool := NewPool()
	defer pool.Close()
	s := Server{Name: "probe", Connect: func(ctx context.Context, convID string) (*mcp.Client, error) {
		connects++
		return mcp.Local(ctx, server, "test", "1")
	}}
	tools, err := Tools(context.Background(), s, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools = %d, want 1", len(tools))
	}

	rulesA := valueobject.AccessRules{Tools: []valueobject.AccessCategory{valueobject.AccessBrowser}}
	rulesB := valueobject.AccessRules{Tools: []valueobject.AccessCategory{valueobject.AccessNetwork}}
	var n int
	call := func(ctx context.Context) {
		t.Helper()
		n++
		tc, err := entity.NewToolCall(fmt.Sprintf("call_%d", n), tools[0].Schema().Name(), `{}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tools[0].Execute(ctx, tc, func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	ctxFor := func(rules *valueobject.AccessRules) context.Context {
		ctx := dservice.WithConversationID(context.Background(), "c_1")
		if rules != nil {
			ctx = dservice.WithContactAccess(ctx, *rules)
		}
		return ctx
	}

	call(ctxFor(&rulesA))
	call(ctxFor(nil))
	call(ctxFor(&rulesB))

	want := []string{
		"scoped=true tools=[browser]",
		"scoped=false tools=[]",
		"scoped=true tools=[network_egress]",
	}
	for i, w := range want {
		if got := <-seen; got != w {
			t.Fatalf("call %d handler saw %q, want %q", i+1, got, w)
		}
	}
	// The probe connection and the room's pooled one are the only opens:
	// every call above rode the same cached connection.
	if connects != 2 {
		t.Fatalf("connects = %d, want 2 (probe + one pooled)", connects)
	}
}
