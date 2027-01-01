package appprovider

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func local(endpoint string, models ...ManagedModel) ManagedProvider {
	return ManagedProvider{ID: dservice.LlamaProviderID, Name: "This computer", Endpoint: endpoint, Models: models}
}

func TestManagedProviderFollowsWhatIsInstalled(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	key, err := app.ManagedKey(ctx, dservice.LlamaProviderID)
	if err != nil || len(key) < 32 {
		t.Fatalf("key %q, %v", key, err)
	}
	if again, _ := app.ManagedKey(ctx, dservice.LlamaProviderID); again != key {
		t.Fatal("the key changed by itself")
	}
	chat := ManagedModel{ID: "chat", Name: "Chat", Type: enum.ModelTypeText, ContextWindow: 32768}
	embed := ManagedModel{ID: "embed", Name: "Embed", Type: enum.ModelTypeEmbedding, ContextWindow: 512, Hints: map[string]string{"embedding.query_prefix": "query: "}}
	if err := app.SyncManaged(ctx, local("http://127.0.0.1:9947/v1", chat, embed)); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(ctx, dservice.LlamaProviderID)
	if err != nil || len(info.Models) != 2 {
		t.Fatalf("%+v, %v", info, err)
	}
	for _, m := range info.Models {
		if m.ID() == "chat" && (!ModelListedInPicker(m) || m.OutputLimit() != 8192 || m.CompactionInputAllowance() <= 0) {
			t.Fatalf("a 32K chat model is listed %v, with %d for a reply and %d for a thread", ModelListedInPicker(m), m.OutputLimit(), m.CompactionInputAllowance())
		}
	}
	// The same state again writes and announces nothing.
	said := 0
	app.OnChange(func(string) { said++ })
	if err := app.SyncManaged(ctx, local("http://127.0.0.1:9947/v1", chat, embed)); err != nil || said != 0 {
		t.Fatalf("announced %d times, %v", said, err)
	}
	// Another port and one model less.
	if err := app.SyncManaged(ctx, local("http://127.0.0.1:5000/v1", chat)); err != nil || said != 1 {
		t.Fatalf("announced %d times, %v", said, err)
	}
	info, _ = app.Get(ctx, dservice.LlamaProviderID)
	if info.Endpoint != "http://127.0.0.1:5000/v1" || len(info.Models) != 1 {
		t.Fatalf("%+v", info)
	}
	if err := app.RemoveManaged(ctx, dservice.LlamaProviderID); err != nil {
		t.Fatal(err)
	}
	if err := app.RemoveManaged(ctx, dservice.LlamaProviderID); err != nil {
		t.Fatalf("removing what is gone: %v", err)
	}
}

func TestAManagedProviderKeepsItsAddressAndModels(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := t.Context()
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || apperror.As(err).Code() != "provider_managed" {
			t.Errorf("%s: %v", what, err)
		}
	}
	in := ProviderInput{ID: dservice.LlamaProviderID, Name: "Mine", Endpoint: "https://example.com/v1", Style: enum.StyleCompletion, Models: []ModelInput{{ID: "chat"}}}
	_, err := app.UpsertRecord(ctx, in)
	refused("writing it before llama.cpp is here", err)
	if err := app.SyncManaged(ctx, local("http://127.0.0.1:9947/v1", ManagedModel{ID: "chat", Name: "Chat", Type: enum.ModelTypeText, ContextWindow: 32768})); err != nil {
		t.Fatal(err)
	}
	if _, err := app.UpsertRecord(ctx, in); err != nil {
		t.Fatal(err)
	}
	info, _ := app.Get(ctx, dservice.LlamaProviderID)
	if info.Name != "Mine" || info.Endpoint != "http://127.0.0.1:9947/v1" {
		t.Fatalf("after an edit: %q at %s", info.Name, info.Endpoint)
	}
	in.Models = nil
	_, err = app.UpsertRecord(ctx, in)
	refused("dropping a model", err)
	refused("deleting it", app.Delete(ctx, dservice.LlamaProviderID))
}
