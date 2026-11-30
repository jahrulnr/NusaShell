package appprovider

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// One model's options change alone: the other model, the key reference,
// and the rest of the record stay as stored, and zero options clear them.
func TestSetMediaOptionsTouchesOneModel(t *testing.T) {
	app, _, _ := newApp(t)
	maxOut := 512
	if _, err := app.Upsert(t.Context(), ProviderInput{
		ID: "oa", Name: "OpenAI", Style: enum.StyleCompletion, Endpoint: "https://api.openai.com/v1",
		ApiKey: new("sk-literal"),
		Models: []ModelInput{
			{ID: "openai/tts-1", ModelType: enum.ModelTypeSpeech},
			{ID: "gpt-x", MaxOutputTokens: &maxOut},
		},
	}); err != nil {
		t.Fatal(err)
	}
	opts, err := valueobject.NewMediaOptions("", map[string]any{"voice": "nova"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.SetMediaOptions(t.Context(), "oa", "openai/tts-1", opts); err != nil {
		t.Fatal(err)
	}
	info, err := app.Get(t.Context(), "oa")
	if err != nil {
		t.Fatal(err)
	}
	if info.KeyRef != "secret:provider/oa/api_key" || info.Name != "OpenAI" {
		t.Fatalf("the record moved: %+v", info)
	}
	if got := info.Models[0].MediaOptions().Values()["voice"]; got != "nova" {
		t.Fatalf("voice = %v", got)
	}
	if info.Models[1].MaxOutputTokens() == nil || *info.Models[1].MaxOutputTokens() != 512 {
		t.Fatal("the other model lost its settings")
	}

	if err := app.SetMediaOptions(t.Context(), "oa", "openai/tts-1", valueobject.MediaOptions{}); err != nil {
		t.Fatal(err)
	}
	if info, _ := app.Get(t.Context(), "oa"); !info.Models[0].MediaOptions().IsZero() {
		t.Fatal("zero options did not clear")
	}

	if err := app.SetMediaOptions(t.Context(), "oa", "nope", opts); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown model: %v", err)
	}
	if err := app.SetMediaOptions(t.Context(), "none", "m", opts); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown provider: %v", err)
	}
}
