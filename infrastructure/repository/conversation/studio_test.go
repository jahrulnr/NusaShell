package repoconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestStudioRoundtrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv, err := aggregate.NewConversation("studio")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetStudio(enum.ModelTypeImage); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("img")
	opts, err := valueobject.NewMediaOptions("openai", map[string]any{"quality": "high"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetStudioOptions(opts); err != nil {
		t.Fatal(err)
	}
	params, err := valueobject.NewStudioParams("16:9", "1024x1024", "", 2, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetStudioParams(params); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Studio() != enum.ModelTypeImage || got.StudioOptions().Values()["quality"] != "high" {
		t.Fatalf("studio roundtrip = kind %s options %#v", got.Studio(), got.StudioOptions().Values())
	}
	if got.StudioParams().AspectRatio() != "16:9" || got.StudioParams().Size() != "1024x1024" || got.StudioParams().Count() != 2 {
		t.Fatalf("params roundtrip = %#v", got.StudioParams())
	}
	info, err := repo.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Kind() != enum.RuntimeStudio || info.Studio != enum.ModelTypeImage || info.StudioParams.Count() != 2 {
		t.Fatalf("info runtime = %s kind %s params %#v", info.Kind(), info.Studio, info.StudioParams)
	}
}
