package appmedia

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type forEmbed struct {
	vectors [][]float32
	calls   int
}

func (f *forEmbed) Embed(context.Context, *aggregate.Provider, string, entity.Model, []string, dservice.EmbedPurpose) ([][]float32, error) {
	f.calls++
	return f.vectors, nil
}

type forRerank struct {
	scores []float64
	calls  int
}

func (f *forRerank) Rerank(context.Context, *aggregate.Provider, string, entity.Model, string, []string) ([]float64, error) {
	f.calls++
	return f.scores, nil
}

type forTranscribe struct{ calls int }

func (f *forTranscribe) Transcribe(context.Context, *aggregate.Provider, string, entity.Model, dservice.TranscriptionRequest) (string, error) {
	f.calls++
	return "spoken", nil
}

type forDescription struct {
	calls  int
	prompt string
}

func (f *forDescription) Describe(_ context.Context, _ *aggregate.Provider, _, _ string, _ entity.Model, _ dservice.Media, prompt string) (string, error) {
	f.calls++
	f.prompt = prompt
	return "described", nil
}

func forCatalog(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	models := []struct {
		id    string
		kind  enum.ModelType
		input []enum.Modality
	}{
		{"embed", enum.ModelTypeEmbedding, nil}, {"rank", enum.ModelTypeRerank, nil}, {"image", enum.ModelTypeImage, nil},
		{"video", enum.ModelTypeVideo, []enum.Modality{enum.ModalityVideo}}, {"speech", enum.ModelTypeSpeech, nil}, {"music", enum.ModelTypeMusic, nil},
		{"transcribe", enum.ModelTypeTranscription, nil}, {"chat", enum.ModelTypeText, []enum.Modality{enum.ModalityText, enum.ModalityImage}},
		{"novideo", enum.ModelTypeText, []enum.Modality{enum.ModalityText, enum.ModalityImage}},
		{"both", enum.ModelTypeTextSpeech, []enum.Modality{enum.ModalityText}},
	}
	for _, spec := range models {
		m, err := entity.NewModel(spec.id)
		if err != nil {
			t.Fatal(err)
		}
		m.SetModelType(spec.kind)
		m.SetInputModalities(spec.input)
		p.SetModels(append(p.Models(), m))
	}
	return &p
}

func statusFor(err error) int { return httpStatus(err) }

func TestEmbeddingModelNamesTheRoleWithoutCallingTheAdapter(t *testing.T) {
	prov := providers{prov: forCatalog(t)}
	emb := &forEmbed{}
	// A failing credential resolver proves the lookup never reaches the
	// bearer path: any credential call would surface its error.
	app := New(prov, func() (Roles, error) {
		return Roles{Embedding: Assignment{ProviderID: "or", ModelID: "embed"}}, nil
	}, Adapters{Embedding: emb}, failingCredentials{err: errors.New("no bearer")}, nil, nil)

	model, err := app.EmbeddingModel(context.Background())
	if err != nil || model != "or/embed" {
		t.Fatalf("EmbeddingModel = %q, %v; want or/embed", model, err)
	}
	if emb.calls != 0 {
		t.Fatalf("adapter calls = %d, want 0: the lookup must not embed", emb.calls)
	}

	// Unset role: "" and no error.
	unset := New(prov, func() (Roles, error) { return Roles{}, nil }, Adapters{Embedding: emb}, testCredentials{}, nil, nil)
	model, err = unset.EmbeddingModel(context.Background())
	if err != nil || model != "" {
		t.Fatalf("unset EmbeddingModel = %q, %v; want \"\"", model, err)
	}

	// A role naming a non-embedding model is a broken assignment: error.
	wrong := New(prov, func() (Roles, error) {
		return Roles{Embedding: Assignment{ProviderID: "or", ModelID: "chat"}}, nil
	}, Adapters{Embedding: emb}, testCredentials{}, nil, nil)
	if model, err = wrong.EmbeddingModel(context.Background()); err == nil || model != "" {
		t.Fatalf("wrong-type EmbeddingModel = %q, %v; want an error", model, err)
	}

	// No embedding adapter in this build: "" and no error.
	noAdapter := New(prov, func() (Roles, error) {
		return Roles{Embedding: Assignment{ProviderID: "or", ModelID: "embed"}}, nil
	}, Adapters{}, testCredentials{}, nil, nil)
	model, err = noAdapter.EmbeddingModel(context.Background())
	if err != nil || model != "" {
		t.Fatalf("adapterless EmbeddingModel = %q, %v; want \"\"", model, err)
	}
	if emb.calls != 0 {
		t.Fatalf("adapter calls = %d, want 0 across all lookups", emb.calls)
	}
}

func TestForMethodsRequireConfiguredRoles(t *testing.T) {
	p := providers{prov: forCatalog(t)}
	roles := func() (Roles, error) { return Roles{}, nil }
	app := New(p, roles, Adapters{Embedding: &forEmbed{}, Rerank: &forRerank{}, Image: &images{}, Video: &videos{}, Speech: &speechFor{}, Music: &musician{}, Transcription: &forTranscribe{}, Description: &forDescription{}}, testCredentials{}, nil, nil)
	checks := []struct {
		name string
		run  func() error
	}{
		{"embed", func() error { _, _, e := app.EmbedFor(context.Background(), "", "", []string{"x"}); return e }},
		{"rerank", func() error { _, _, e := app.RerankFor(context.Background(), "", "", "q", []string{"x"}); return e }},
		{"image", func() error {
			_, _, e := app.GenerateImageFor(context.Background(), "", "", dservice.ImageRequest{})
			return e
		}},
		{"video", func() error {
			_, _, e := app.GenerateVideoFor(context.Background(), "", "", dservice.VideoRequest{}, nil)
			return e
		}},
		{"speech", func() error {
			_, _, e := app.SpeakFor(context.Background(), "", "", dservice.SpeechRequest{})
			return e
		}},
		{"music", func() error {
			_, _, e := app.GenerateMusicFor(context.Background(), "", "", dservice.MusicRequest{})
			return e
		}},
		{"vision", func() error {
			_, e := app.Describe(context.Background(), "", "", DescribeRequest{Input: dservice.Media{MediaType: "image/png"}, Prompt: "p"})
			return e
		}},
		{"transcription", func() error {
			_, e := app.Describe(context.Background(), "", "", DescribeRequest{Input: dservice.Media{MediaType: "audio/mpeg"}})
			return e
		}},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusFor(tc.run()); got != 409 {
				t.Fatalf("status %d, want 409", got)
			}
		})
	}
}

type speechFor struct{}

func (*speechFor) Speak(context.Context, *aggregate.Provider, string, entity.Model, dservice.SpeechRequest) (dservice.Media, error) {
	return dservice.Media{MediaType: "audio/mpeg"}, nil
}

func TestExplicitCallsDoNotReadRoleAndValidateType(t *testing.T) {
	p := providers{prov: forCatalog(t)}
	reads := 0
	img := &images{}
	app := New(p, func() (Roles, error) { reads++; return Roles{}, errors.New("roles must not be read") }, Adapters{Image: img}, testCredentials{}, nil, nil)
	if _, _, err := app.GenerateImageFor(context.Background(), "or", "image", dservice.ImageRequest{}); err != nil {
		t.Fatalf("explicit call: %v", err)
	}
	if reads != 0 {
		t.Fatalf("roles read %d times", reads)
	}
	if _, _, err := app.GenerateImageFor(context.Background(), "or", "chat", dservice.ImageRequest{}); statusFor(err) != 400 {
		t.Fatalf("wrong type status: %v", err)
	}
	if _, _, err := app.GenerateImageFor(context.Background(), "or", "", dservice.ImageRequest{}); statusFor(err) != 400 {
		t.Fatalf("half-set IDs: %v", err)
	}
}

func TestExplicitModelErrorsUseProviderModelAndCorrectArticle(t *testing.T) {
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) {
		return Roles{}, errors.New("roles must not be read")
	}, Adapters{Embedding: &forEmbed{}, Image: &images{}, Video: &videos{}}, testCredentials{}, nil, nil)

	if _, _, err := app.EmbedFor(context.Background(), "or", "image", []string{"x"}); err == nil || err.Error() != "image on or is not an embedding model" {
		t.Fatalf("embedding wrong-type error = %v", err)
	}
	if _, _, err := app.GenerateVideoFor(context.Background(), "or", "chat", dservice.VideoRequest{}, nil); err == nil || err.Error() != "chat on or is not a video model" {
		t.Fatalf("video wrong-type error = %v", err)
	}
	if _, _, err := app.GenerateImageFor(context.Background(), "or", "missing", dservice.ImageRequest{}); err == nil || err.Error() != "the model missing is no longer in provider or's catalog" {
		t.Fatalf("missing model error = %v", err)
	}
}

func TestRerankForIgnoresMemorySwitchAndOrdersTies(t *testing.T) {
	rr := &forRerank{scores: []float64{1, 3, 3, -1}}
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) { return Roles{RerankEnabled: false}, nil }, Adapters{Rerank: rr}, testCredentials{}, nil, nil)
	got, model, err := app.RerankFor(context.Background(), "or", "rank", "q", []string{"a", "b", "c", "d"})
	want := []RankedDocument{{1, 3}, {2, 3}, {0, 1}, {3, -1}}
	if err != nil || model != "or/rank" || !reflect.DeepEqual(got, want) || rr.calls != 1 {
		t.Fatalf("got %#v %q %v calls=%d", got, model, err, rr.calls)
	}
}

func TestForMethodsRejectInvalidAdapterResults(t *testing.T) {
	ctx := context.Background()
	p := providers{prov: forCatalog(t)}
	for _, scores := range [][]float64{{1}, {math.NaN(), 1}} {
		app := New(p, func() (Roles, error) { return Roles{}, nil }, Adapters{Rerank: &forRerank{scores: scores}}, testCredentials{}, nil, nil)
		if _, _, err := app.RerankFor(ctx, "or", "rank", "q", []string{"a", "b"}); err == nil {
			t.Fatalf("scores %v accepted", scores)
		}
	}
	app := New(p, func() (Roles, error) { return Roles{}, nil }, Adapters{Embedding: &forEmbed{vectors: [][]float32{{1}}}}, testCredentials{}, nil, nil)
	if _, _, err := app.EmbedFor(ctx, "or", "embed", []string{"a", "b"}); err == nil {
		t.Fatal("vector count mismatch accepted")
	}
}

func TestDescribeRejectsImageInputUnsupportedByVisionModel(t *testing.T) {
	p := forCatalog(t)
	model, err := entity.NewModel("text-only")
	if err != nil {
		t.Fatal(err)
	}
	model.SetModelType(enum.ModelTypeText)
	model.SetInputModalities([]enum.Modality{enum.ModalityText})
	p.SetModels(append(p.Models(), model))
	desc := &forDescription{}
	app := New(providers{prov: p}, func() (Roles, error) {
		return Roles{Vision: Assignment{ProviderID: "or", ModelID: "text-only"}, ReadingConsent: true}, nil
	}, Adapters{Description: desc}, testCredentials{}, nil, nil)
	_, err = app.Describe(context.Background(), "", "", DescribeRequest{Input: dservice.Media{MediaType: "image/png"}, Prompt: "describe"})
	if statusFor(err) != 409 || err.Error() != "the vision model text-only on or does not accept image input" || desc.calls != 0 {
		t.Fatalf("error=%v adapter calls=%d", err, desc.calls)
	}
}

type offlineFor struct{ calls int }

func (o *offlineFor) SpeakOffline(context.Context, dservice.SpeechRequest) (dservice.Media, error) {
	o.calls++
	return dservice.Media{MediaType: "audio/mpeg", Data: []byte("offline")}, nil
}

func (o *offlineFor) SpeakReady() (bool, string) { return true, "" }
func (o *offlineFor) VoiceID() string            { return "id_ID-news" }

func TestSpeakForReportsOfflineIdentity(t *testing.T) {
	offline := &offlineFor{}
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) { return Roles{}, nil }, Adapters{Offline: offline}, testCredentials{}, nil, nil)
	out, identity, err := app.SpeakFor(context.Background(), "", "", dservice.SpeechRequest{Text: "hello"})
	if err != nil || identity != "offline" || string(out.Data) != "offline" || offline.calls != 1 {
		t.Fatalf("media=%+v identity=%q err=%v calls=%d", out, identity, err, offline.calls)
	}
}

func TestSpeakForReportsCloudIdentity(t *testing.T) {
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) {
		return Roles{Speech: Assignment{ProviderID: "or", ModelID: "speech"}}, nil
	}, Adapters{Speech: &speechFor{}}, testCredentials{}, nil, nil)
	_, identity, err := app.SpeakFor(context.Background(), "", "", dservice.SpeechRequest{Text: "hello"})
	if err != nil || identity != "or/speech" {
		t.Fatalf("identity=%q err=%v", identity, err)
	}
}

// A text-speech model serves the speech surface explicitly — the same
// ServesType answer the role assignment reads — while it stays off the
// media kinds it does not declare.
func TestSpeakForAcceptsTextSpeechModel(t *testing.T) {
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) {
		return Roles{}, errors.New("roles must not be read")
	}, Adapters{Speech: &speechFor{}}, testCredentials{}, nil, nil)
	out, identity, err := app.SpeakFor(context.Background(), "or", "both", dservice.SpeechRequest{Text: "hi"})
	if err != nil || identity != "or/both" || out.MediaType != "audio/mpeg" {
		t.Fatalf("media=%+v identity=%q err=%v", out, identity, err)
	}
	if _, _, err := app.GenerateImageFor(context.Background(), "or", "both", dservice.ImageRequest{}); statusFor(err) != 400 {
		t.Fatalf("text-speech as image: %v", err)
	}
}

func TestDescribeAudioRecordsOneModelCall(t *testing.T) {
	calls := &recCalls{}
	app := New(providers{prov: forCatalog(t)}, func() (Roles, error) {
		return Roles{Transcription: Assignment{ProviderID: "or", ModelID: "transcribe"}, ReadingConsent: true}, nil
	}, Adapters{Transcription: &forTranscribe{}}, testCredentials{}, calls, nil)
	if _, err := app.Describe(context.Background(), "", "", DescribeRequest{Input: dservice.Media{MediaType: "audio/mpeg", Data: []byte("audio")}}); err != nil {
		t.Fatal(err)
	}
	if len(calls.rows) != 1 || calls.rows[0].Purpose != enum.CallPurposeTranscription || calls.rows[0].DurationMS < 0 {
		t.Fatalf("model calls = %#v, want one transcription record", calls.rows)
	}
}

func TestDescribeValidationConsentAndImage(t *testing.T) {
	ctx := context.Background()
	p := providers{prov: forCatalog(t)}
	desc := &forDescription{}
	trans := &forTranscribe{}
	roles := Roles{Vision: Assignment{ProviderID: "or", ModelID: "chat"}, Transcription: Assignment{ProviderID: "or", ModelID: "transcribe"}}
	app := New(p, func() (Roles, error) { return roles, nil }, Adapters{Description: desc, Transcription: trans}, testCredentials{}, nil, nil)
	if _, err := app.Describe(ctx, "", "", DescribeRequest{Input: dservice.Media{MediaType: "audio/mpeg"}, Prompt: "summarize"}); statusFor(err) != 400 {
		t.Fatalf("audio prompt: %v", err)
	}
	if _, err := app.Describe(ctx, "or", "novideo", DescribeRequest{Input: dservice.Media{MediaType: "video/mp4"}, Prompt: "describe"}); statusFor(err) != 409 {
		t.Fatalf("video input capability: %v", err)
	}
	roles.ReadingConsent = false
	if _, err := app.Describe(ctx, "", "", DescribeRequest{Input: dservice.Media{MediaType: "image/png"}, Prompt: "describe"}); statusFor(err) != 409 || desc.calls != 0 {
		t.Fatalf("consent gate: %v calls=%d", err, desc.calls)
	}
	roles.ReadingConsent = true
	got, err := app.Describe(ctx, "", "", DescribeRequest{Input: dservice.Media{MediaType: "image/png", Data: []byte("image")}, Prompt: "look"})
	if err != nil || got.Text != "described" || got.Model != "or/chat" || desc.calls != 1 || desc.prompt != "look" {
		t.Fatalf("description %#v %v calls=%d", got, err, desc.calls)
	}
}
