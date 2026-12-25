package appmedia

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// rerankers records each call and scores each document by its position.
type rerankers struct {
	calls int
	model string
	query string
	docs  []string
}

func (r *rerankers) Rerank(_ context.Context, _ *aggregate.Provider, _ string, m entity.Model, query string, docs []string) ([]float64, error) {
	r.calls, r.model, r.query, r.docs = r.calls+1, m.ID(), query, docs
	out := make([]float64, len(docs))
	for i := range docs {
		out[i] = float64(len(docs) - i)
	}
	return out, nil
}

// rerankCatalog is an OpenRouter-style provider with a rerank model, a chat
// model and an untyped model the rerank role must refuse by type, and no model
// called "gone".
func rerankCatalog(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	rr, _ := entity.NewModel("cohere/rerank-4")
	rr.SetModelType(enum.ModelTypeRerank)
	chat, _ := entity.NewModel("chat")
	chat.SetModelType(enum.ModelTypeText)
	untyped, _ := entity.NewModel("untyped")
	p.SetModels([]entity.Model{rr, chat, untyped})
	return &p
}

func httpStatus(err error) int {
	if ae, ok := errors.AsType[*apperror.AppError](err); ok {
		return ae.StatusCode()
	}
	return 0
}

// Rerank sends only when the owner's switch is on and the role names a rerank
// model. Every other state answers nothing and sends nothing; a role that names
// the wrong kind of model is refused, as the other media roles refuse it.
func TestRerankRunsOnlyWithTheSwitchAndATypedRole(t *testing.T) {
	var roles Roles
	rr := &rerankers{}
	app := New(providers{prov: rerankCatalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{Rerank: rr}, testCredentials{}, nil, nil)
	ctx := context.Background()
	docs := []string{"alpha", "beta"}
	valid := Assignment{ProviderID: "or", ModelID: "cohere/rerank-4"}

	roles.Rerank = valid
	if scores, err := app.Rerank(ctx, "q", docs); scores != nil || err != nil || rr.calls != 0 {
		t.Fatalf("switch off: %v %v, calls %d", scores, err, rr.calls)
	}
	roles.RerankEnabled = true
	for _, as := range []Assignment{{}, {ProviderID: "or"}, {ModelID: "cohere/rerank-4"}} {
		roles.Rerank = as
		if scores, err := app.Rerank(ctx, "q", docs); scores != nil || err != nil || rr.calls != 0 {
			t.Fatalf("role %+v: %v %v, calls %d", as, scores, err, rr.calls)
		}
	}
	roles.Rerank = Assignment{ProviderID: "or", ModelID: "gone"}
	if _, err := app.Rerank(ctx, "q", docs); httpStatus(err) != 404 || rr.calls != 0 {
		t.Fatalf("missing model: %v (calls %d)", err, rr.calls)
	}
	roles.Rerank = Assignment{ProviderID: "or", ModelID: "chat"}
	if _, err := app.Rerank(ctx, "q", docs); httpStatus(err) != 400 || rr.calls != 0 {
		t.Fatalf("text model in the rerank role: %v (calls %d)", err, rr.calls)
	}
	roles.Rerank = Assignment{ProviderID: "or", ModelID: "untyped"}
	if _, err := app.Rerank(ctx, "q", docs); httpStatus(err) != 400 || rr.calls != 0 {
		t.Fatalf("untyped model in the rerank role: %v (calls %d)", err, rr.calls)
	}

	roles.Rerank = valid
	scores, err := app.Rerank(ctx, "q", docs)
	if err != nil || !reflect.DeepEqual(scores, []float64{2, 1}) || rr.calls != 1 || rr.model != "cohere/rerank-4" || rr.query != "q" || !reflect.DeepEqual(rr.docs, docs) {
		t.Fatalf("switch on: %v %v, calls %d, model %q", scores, err, rr.calls, rr.model)
	}
}

// Settings are read on each call, and once per call: a change applies to the
// next recall, and the switch checked is the one the model resolves from.
func TestRerankReadsSettingsOnEachCall(t *testing.T) {
	var roles Roles
	reads := 0
	roles.Rerank = Assignment{ProviderID: "or", ModelID: "cohere/rerank-4"}
	rr := &rerankers{}
	app := New(providers{prov: rerankCatalog(t)}, func() (Roles, error) { reads++; return roles, nil }, Adapters{Rerank: rr}, testCredentials{}, nil, nil)
	ctx := context.Background()
	docs := []string{"alpha", "beta"}

	if _, err := app.Rerank(ctx, "q", docs); err != nil || rr.calls != 0 || reads != 1 {
		t.Fatalf("off: %v, calls %d, reads %d", err, rr.calls, reads)
	}
	roles.RerankEnabled = true
	if _, err := app.Rerank(ctx, "q", docs); err != nil || rr.calls != 1 || reads != 2 {
		t.Fatalf("switched on: %v, calls %d, reads %d", err, rr.calls, reads)
	}
	roles.RerankEnabled = false
	if _, err := app.Rerank(ctx, "q", docs); err != nil || rr.calls != 1 {
		t.Fatalf("switched off: %v, calls %d", err, rr.calls)
	}
	roles.RerankEnabled = true
	roles.Rerank = Assignment{ProviderID: "or", ModelID: "chat"}
	if _, err := app.Rerank(ctx, "q", docs); httpStatus(err) != 400 || rr.calls != 1 {
		t.Fatalf("reassigned to a text model: %v, calls %d", err, rr.calls)
	}
}

// A build with no rerank adapter sends nothing, whatever the settings say.
func TestRerankWithoutAnAdapterSendsNothing(t *testing.T) {
	roles := Roles{RerankEnabled: true, Rerank: Assignment{ProviderID: "or", ModelID: "cohere/rerank-4"}}
	app := New(providers{prov: rerankCatalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{}, testCredentials{}, nil, nil)
	if scores, err := app.Rerank(context.Background(), "q", []string{"a", "b"}); scores != nil || err != nil {
		t.Fatalf("no adapter: %v %v", scores, err)
	}
}
