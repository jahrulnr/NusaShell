package appprovider

import (
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A committed provider write is one broadcast, whether its catalog merge
// merged, merged nothing, or failed after the record was already written.
func TestUpsertAnnouncesACommittedSave(t *testing.T) {
	app, _, _ := newApp(t)
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}},
	}
	app.catalog = fakeCatalog{ids: []string{"a"}}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("events after save = %v, want [g]", events)
	}

	events = nil
	app.catalog = fakeCatalog{err: errors.New("boom")}
	out, err := app.Upsert(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.CatalogError != "boom" {
		t.Fatalf("outcome = %+v, want CatalogError boom", out)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("events after catalog failure = %v, want exactly [g]", events)
	}
}

// The merge notice means the catalog write committed. A refresh that finds
// the same catalog is not a provider change and must not refresh every tab.
func TestCatalogMergeAnnouncesOnlyWhenItSaved(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	app.catalog = fakeCatalog{ids: []string{"a", "b"}}
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })

	first := app.RefreshModels(t.Context())
	if len(first) != 1 || first[0].Error != "" || len(first[0].Added) != 1 || first[0].Added[0] != "b" {
		t.Fatalf("first refresh = %+v, want b added", first)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("events after saving merge = %v, want [g]", events)
	}

	second := app.RefreshModels(t.Context())
	if len(second) != 1 || second[0].Error != "" || len(second[0].Added) != 0 {
		t.Fatalf("second refresh = %+v, want a no-op", second)
	}
	if len(events) != 1 {
		t.Fatalf("no-op merge announced another change: %v", events)
	}
}

// A removal is a catalog change too: every picker must drop the provider
// without waiting for a reload.
func TestDeleteAnnouncesTheRemoval(t *testing.T) {
	app, _, _ := newApp(t)
	in := ProviderInput{
		ID: "g", Name: "n", Style: enum.StyleCompletion, Endpoint: "https://x",
		Models: []ModelInput{{ID: "a"}},
	}
	if _, err := app.Upsert(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	var events []string
	app.OnChange(func(providerID string) { events = append(events, providerID) })
	if err := app.Delete(t.Context(), "g"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0] != "g" {
		t.Fatalf("events after delete = %v, want [g]", events)
	}
}
