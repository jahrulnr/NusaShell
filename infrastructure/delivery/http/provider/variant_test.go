package provider

import (
	"encoding/json"
	"testing"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// An aggregator provider's parseable catalog id projects a variant
// object; the same id on a plain provider carries no variant key at all.
func TestModelVariantDTO(t *testing.T) {
	agg, err := entity.NewModel("cu/claude-opus-5-5-high")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := entity.NewModel("cu/claude-opus-5-5-high")
	if err != nil {
		t.Fatal(err)
	}
	r := router(Deps{Reads: &fakeReader{infos: []appprovider.ProviderInfo{
		{ID: "omni", Aggregator: enum.AggregatorOmniRoute, Models: []entity.Model{agg}},
		{ID: "or", Models: []entity.Model{plain}},
	}}})

	rec := do(r, "GET", "/api/providers/omni")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var omni struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &omni); err != nil {
		t.Fatal(err)
	}
	if len(omni.Models) != 1 {
		t.Fatalf("models = %v", omni.Models)
	}
	variant, ok := omni.Models[0]["variant"].(map[string]any)
	if !ok {
		t.Fatalf("aggregator entry must carry variant: %v", omni.Models[0])
	}
	if variant["route"] != "cu" || variant["effort"] != "high" {
		t.Fatalf("variant = %v", variant)
	}
	if _, ok := variant["fast"]; ok {
		t.Fatalf("fast must be omitted when false: %v", variant)
	}

	rec = do(r, "GET", "/api/providers/or")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var or struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &or); err != nil {
		t.Fatal(err)
	}
	if len(or.Models) != 1 {
		t.Fatalf("models = %v", or.Models)
	}
	if _, ok := or.Models[0]["variant"]; ok {
		t.Fatalf("non-aggregator entry must not carry variant: %v", or.Models[0])
	}
}
