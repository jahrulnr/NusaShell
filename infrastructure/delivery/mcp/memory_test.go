package deliverymcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

type oneRoom struct{}

func (oneRoom) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{ID: id, Environment: enum.EnvironmentLocal}, nil
}

func (oneRoom) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	return nil, nil
}

func (oneRoom) UpdatedSince(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

// An agent reaches memory only through this server: save, read the index
// with an empty recall, read a body by name, mark, forget.
func TestMemoryCatalogRoundTrip(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cat := Memory(appmemory.New(appmemory.Deps{Memories: repomemory.New(db), Rooms: oneRoom{}, Redact: redact.String}))
	for _, name := range []string{"save", "recall", "mark", "forget"} {
		if !cat.Has(name) {
			t.Fatalf("missing tool %s", name)
		}
	}
	ctx := context.Background()
	call := func(tool, args string) string {
		t.Helper()
		res, err := cat.Call(ctx, "c_1", tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return res.Content[0].Text
	}
	if out := call("save", `{"name":"tabs","type":"feedback","description":"Owner indents Go with tabs","body":"gofmt."}`); !strings.Contains(out, `"created": true`) {
		t.Fatalf("save: %s", out)
	}
	if out := call("recall", `{}`); !strings.Contains(out, "- tabs [global] — Owner indents Go with tabs") {
		t.Fatalf("index: %s", out)
	}
	if out := call("recall", `{"names":["tabs","nope"]}`); !strings.Contains(out, `"body": "gofmt."`) || !strings.Contains(out, `"nope"`) {
		t.Fatalf("by name: %s", out)
	}
	if out := call("recall", `{"names":["tabs"],"scope":"global"}`); !strings.Contains(out, `"body": "gofmt."`) {
		t.Fatalf("scoped recall: %s", out)
	}
	if out := call("mark", `{"name":"tabs","state":"stale","reason":"owner switched to spaces?"}`); out != `{"ok":true}` {
		t.Fatalf("mark: %s", out)
	}
	if out := call("recall", `{"names":["tabs"],"scope":"global"}`); !strings.Contains(out, `"status": "stale"`) {
		t.Fatalf("mark did not land: %s", out)
	}
	if out := call("forget", `{"name":"tabs","reason":"never true"}`); out != `{"ok":true}` {
		t.Fatalf("forget: %s", out)
	}
	if out := call("recall", `{"names":["tabs"],"scope":"global"}`); !strings.Contains(out, `"missing"`) || !strings.Contains(out, `"tabs"`) {
		t.Fatalf("forget did not land: %s", out)
	}
	if _, err := cat.Call(ctx, "c_1", "forget", json.RawMessage(`{"name":"tabs","reason":"again"}`)); err == nil {
		t.Fatal("forgot a forgotten memory")
	}
}

// keywordEmbedder gives memories that share a keyword a near-parallel
// vector, so the similar look finds them the way a real embedding model
// would; unrelated words stay orthogonal.
type keywordEmbedder struct{}

func (keywordEmbedder) Embed(_ context.Context, texts []string, _ dservice.EmbedPurpose) ([][]float32, string, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		l := strings.ToLower(t)
		out[i] = []float32{float32(strings.Count(l, "tab")) + 0.1, float32(strings.Count(l, "cat")) + 0.1, 1}
	}
	return out, "test/e", nil
}

// save answers a receipt: ok, created, scope, machine, and the similar
// memories by name and description only — never their bodies, which the
// caller reads back with recall.
func TestMemorySaveReceiptListsSimilarWithoutBodies(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cat := Memory(appmemory.New(appmemory.Deps{Memories: repomemory.New(db), Rooms: oneRoom{}, Redact: redact.String, Embed: keywordEmbedder{}}))
	call := func(tool, args string) string {
		t.Helper()
		res, err := cat.Call(context.Background(), "c_1", tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return res.Content[0].Text
	}
	call("save", `{"name":"tabs","type":"feedback","description":"Owner indents Go with tabs","body":"gofmt — use tabs."}`)
	call("save", `{"name":"cats","type":"user","description":"Owner has two cats","body":"Named Mochi and Kopi."}`)
	out := call("save", `{"name":"editor-style","type":"feedback","description":"Owner indents code with tabs","body":"gofmt — use tabs."}`)
	var receipt struct {
		OK      bool   `json:"ok"`
		Created bool   `json:"created"`
		Scope   string `json:"scope"`
		Machine string `json:"machine"`
		Similar []struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Scope       string `json:"scope"`
			Machine     string `json:"machine"`
			Description string `json:"description"`
			Body        string `json:"body"`
		} `json:"similar"`
	}
	if err := json.Unmarshal([]byte(out), &receipt); err != nil {
		t.Fatalf("save receipt is not JSON: %v\n%s", err, out)
	}
	if !receipt.OK || !receipt.Created || receipt.Scope == "" || receipt.Machine == "" {
		t.Fatalf("receipt = %+v\n%s", receipt, out)
	}
	if strings.Contains(out, `"body"`) {
		t.Fatalf("receipt carries a body:\n%s", out)
	}
	if len(receipt.Similar) != 1 || receipt.Similar[0].Name != "tabs" || receipt.Similar[0].Description != "Owner indents Go with tabs" {
		t.Fatalf("similar = %+v\n%s", receipt.Similar, out)
	}
	if receipt.Similar[0].Type != "feedback" || receipt.Similar[0].Scope == "" || receipt.Similar[0].Machine == "" {
		t.Fatalf("similar entry missing fields: %+v", receipt.Similar[0])
	}
}
