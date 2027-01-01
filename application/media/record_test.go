package appmedia

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

// meteredModel answers every port and reports usage the way the adapters do.
type meteredModel struct{ usage dservice.CallUsage }

func (m meteredModel) Embed(ctx context.Context, _ *aggregate.Provider, _ string, _ entity.Model, texts []string, _ dservice.EmbedPurpose) ([][]float32, error) {
	dservice.CallMeterOf(ctx).Add(m.usage)
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = []float32{1}
	}
	return out, nil
}

func (m meteredModel) Rerank(ctx context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ string, documents []string) ([]float64, error) {
	dservice.CallMeterOf(ctx).Add(m.usage)
	return make([]float64, len(documents)), nil
}

func (m meteredModel) Speak(ctx context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ dservice.SpeechRequest) (dservice.Media, error) {
	dservice.CallMeterOf(ctx).Add(m.usage)
	return dservice.Media{MediaType: "audio/wav", Data: coremedia.WAV(make([]byte, 48000), 24000, 1)}, nil
}

func ptr[T any](v T) *T { return &v }

// Embedding, rerank, and speech calls reach the ledger with what they are
// billed by: the tokens the provider reported, one search, or the characters
// read and the seconds they play.
func TestEveryPricedCallIsRecorded(t *testing.T) {
	prov, err := aggregate.NewProvider("p", "", "http://127.0.0.1:11434/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	var models []entity.Model
	for id, kind := range map[string]enum.ModelType{"emb": enum.ModelTypeEmbedding, "rank": enum.ModelTypeRerank, "tts": enum.ModelTypeSpeech} {
		m, _ := entity.NewModel(id)
		m.SetModelType(kind)
		models = append(models, m)
	}
	prov.SetModels(models)
	rec := &recCalls{}
	app := New(providers{prov: &prov}, func() (Roles, error) {
		return Roles{
			Embedding: Assignment{"p", "emb"}, Speech: Assignment{"p", "tts"},
			Rerank: Assignment{"p", "rank"}, RerankEnabled: true,
		}, nil
	}, Adapters{
		Embedding: meteredModel{dservice.CallUsage{Input: ptr(120), Total: ptr(120)}},
		Rerank:    meteredModel{dservice.CallUsage{Searches: 2, CostUSD: ptr(0.004)}},
		Speech:    meteredModel{},
	}, testCredentials{}, rec, nil)

	ctx := dservice.WithConversationID(context.Background(), "room")
	if _, _, err := app.Embed(ctx, []string{"a"}, dservice.EmbedQuery); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.EmbedFor(ctx, "", "", []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Rerank(ctx, "q", []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.RerankFor(ctx, "", "", "q", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Speak(ctx, dservice.SpeechRequest{Text: "hålo"}); err != nil {
		t.Fatal(err)
	}
	if len(rec.rows) != 5 {
		t.Fatalf("recorded %d calls, want 5", len(rec.rows))
	}
	for i, purpose := range []enum.CallPurpose{
		enum.CallPurposeEmbedding, enum.CallPurposeEmbedding, enum.CallPurposeRerank, enum.CallPurposeRerank, enum.CallPurposeSpeech,
	} {
		if row := rec.rows[i]; row.Purpose != purpose || row.ConversationID != "room" || !row.EstimateEligible {
			t.Fatalf("row %d = %+v, want purpose %s", i, row, purpose)
		}
	}
	if row := rec.rows[0]; row.Input != 120 || row.CostUSD != nil || row.RawUsage.Total == nil {
		t.Fatalf("embedding row = %+v, want 120 reported tokens and no price yet", row)
	}
	if row := rec.rows[2]; row.Units.Searches != 2 || row.CostUSD == nil || *row.CostUSD != 0.004 || row.CostEstimated {
		t.Fatalf("rerank row = %+v, want the provider's own count and price", row)
	}
	if row := rec.rows[4]; row.Units.Characters != 4 || row.Units.Seconds != 1 || row.RawUsage.Input != nil {
		t.Fatalf("speech row = %+v, want 4 characters over 1 second and no tokens", row)
	}
}

// A provider's own per-token price for an embedding model prices the call at
// once, with no public list involved.
func TestEmbeddingUsesTheProvidersPrice(t *testing.T) {
	prov := catalog(t)
	m, _ := entity.NewModel("emb")
	m.SetModelType(enum.ModelTypeEmbedding)
	card, err := valueobject.NewPricing(0.02, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	m.SetPricing(card)
	prov.SetModels([]entity.Model{m})
	rec := &recCalls{}
	app := New(providers{prov: prov}, func() (Roles, error) { return Roles{Embedding: Assignment{"or", "emb"}}, nil },
		Adapters{Embedding: meteredModel{dservice.CallUsage{Input: ptr(1_000_000)}}}, testCredentials{}, rec, nil)
	if _, _, err := app.Embed(context.Background(), []string{"a"}, dservice.EmbedQuery); err != nil {
		t.Fatal(err)
	}
	if c := rec.rows[0].CostUSD; c == nil || *c != 0.02 || rec.rows[0].CostEstimated {
		t.Fatalf("row = %+v, want cost 0.02", rec.rows[0])
	}
}

type offlineEngine struct{ dservice.OfflineTranscriber }

func (offlineEngine) Transcribe(context.Context, dservice.OfflineTranscriptionRequest) (string, error) {
	return "halo", nil
}

// Speech on this machine is recorded under the names of the engines that ran.
func TestOfflineSpeechIsRecorded(t *testing.T) {
	rec := &recCalls{}
	stt := RecordTranscriber(offlineEngine{}, rec, func() string { return "ggml-large-v3-turbo" })
	audio := dservice.Media{MediaType: "audio/wav", Data: coremedia.WAV(make([]byte, 96000), 24000, 1)}
	if _, err := stt.Transcribe(context.Background(), dservice.OfflineTranscriptionRequest{Audio: audio}); err != nil {
		t.Fatal(err)
	}
	app := New(nil, func() (Roles, error) { return Roles{}, nil }, Adapters{Offline: &offlineFor{}}, testCredentials{}, rec, nil)
	if _, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"}); err != nil {
		t.Fatal(err)
	}
	if len(rec.rows) != 2 {
		t.Fatalf("recorded %d calls, want 2", len(rec.rows))
	}
	if row := rec.rows[0]; row.RuntimeID != OfflineRuntimeID || row.Model != "whisper-large-v3-turbo" || row.Units.Seconds != 2 {
		t.Fatalf("transcription row = %+v", row)
	}
	if row := rec.rows[1]; row.RuntimeID != OfflineRuntimeID || row.Model != "id_ID-news" || row.Units.Characters != 4 {
		t.Fatalf("speech row = %+v", row)
	}
}
