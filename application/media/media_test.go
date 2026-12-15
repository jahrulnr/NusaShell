package appmedia

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type providers struct {
	drepo.Provider
	prov *aggregate.Provider
}

func (p providers) Load(_ context.Context, id string) (*aggregate.Provider, error) {
	if p.prov == nil || id != p.prov.ID() {
		return nil, apperror.New(404, "provider not found", nil)
	}
	return p.prov, nil
}

// testCredentials resolves bearer material the way the production seam
// does for these fixtures — the stored api key or oauth access token,
// never a refresh.
type testCredentials struct{}

func (testCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	if t, ok := c.OAuth(); ok {
		return appprovider.Bearer{Token: t.AccessToken, AccountID: t.Account.ID}, nil
	}
	return appprovider.Bearer{}, nil
}

type images struct {
	got   entity.Model
	req   dservice.ImageRequest
	calls int
}

func (i *images) GenerateImage(_ context.Context, _ *aggregate.Provider, _ string, m entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	i.got, i.req, i.calls = m, req, i.calls+1
	return []dservice.Media{{MediaType: "image/png", Data: []byte("png")}}, nil
}

type videos struct{ calls int }

func (v *videos) GenerateVideo(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ dservice.VideoRequest, _ dservice.VideoProgress) (dservice.Media, error) {
	v.calls++
	return dservice.Media{MediaType: "video/mp4"}, nil
}

func catalog(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	textOnly, _ := entity.NewModel("recraft")
	textOnly.SetModelType(enum.ModelTypeImage)
	textOnly.SetInputModalities([]enum.Modality{enum.ModalityText})
	edit, _ := entity.NewModel("nano")
	edit.SetModelType(enum.ModelTypeImage)
	chat, _ := entity.NewModel("chat")
	chat.SetModelType(enum.ModelTypeText)
	veo, _ := entity.NewModel("veo")
	veo.SetModelType(enum.ModelTypeVideo)
	veo.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	p.SetModels([]entity.Model{textOnly, edit, chat, veo})
	return &p
}

func TestImageRoleResolution(t *testing.T) {
	var roles Roles
	img := &images{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{Image: img}, testCredentials{})
	ctx := context.Background()
	ref := dservice.Media{MediaType: "image/png", Data: []byte("x")}
	status := func(err error) int {
		var ae *apperror.AppError
		if !errors.As(err, &ae) {
			return 0
		}
		return ae.StatusCode()
	}

	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); status(err) != 409 || !strings.Contains(err.Error(), "Settings → Models") {
		t.Fatalf("unassigned: %v", err)
	}
	roles.Image = Assignment{ProviderID: "or", ModelID: "gone"}
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); status(err) != 404 {
		t.Fatalf("missing model: %v", err)
	}
	roles.Image = Assignment{ProviderID: "or", ModelID: "chat"}
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); status(err) != 400 {
		t.Fatalf("chat model: %v", err)
	}
	roles.Image = Assignment{ProviderID: "or", ModelID: "recraft"}
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p", References: []dservice.Media{ref}}); status(err) != 400 {
		t.Fatalf("text-only model took references: %v", err)
	}
	if img.calls != 0 {
		t.Fatalf("adapter called %d times before a valid request", img.calls)
	}
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); err != nil || img.got.ID() != "recraft" {
		t.Fatalf("t2i: %v, model %q", err, img.got.ID())
	}
	roles.Image = Assignment{ProviderID: "or", ModelID: "nano"}
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p", References: []dservice.Media{ref}}); err != nil || img.got.ID() != "nano" {
		t.Fatalf("i2i: %v", err)
	}
	if _, err := app.Speak(ctx, dservice.SpeechRequest{Text: "x"}); status(err) != 501 {
		t.Fatalf("missing adapter: %v", err)
	}
}

func TestVideoChecksInputKinds(t *testing.T) {
	vid := &videos{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) {
		return Roles{Video: Assignment{ProviderID: "or", ModelID: "veo"}}, nil
	}, Adapters{Video: vid}, testCredentials{})
	frame := &dservice.Media{MediaType: "image/png"}
	if _, err := app.GenerateVideo(context.Background(), dservice.VideoRequest{Prompt: "p", FirstFrame: frame}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := app.GenerateVideo(context.Background(), dservice.VideoRequest{Prompt: "p", References: []dservice.Media{{MediaType: "audio/mpeg"}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "audio") || vid.calls != 1 {
		t.Fatalf("audio into an image-only model: %v (calls %d)", err, vid.calls)
	}
}

type capabilities struct {
	caps  valueobject.MediaCapabilities
	err   error
	reads int
}

func (c *capabilities) MediaCapabilities(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, media enum.ModelType, _ bool) (valueobject.MediaCapabilities, error) {
	c.reads++
	return c.caps, c.err
}

// Saved options are checked against the provider's capabilities before the
// paid call: what passes is sent, anything that cannot be sent stops the
// request instead of being dropped, and a model with none reads nothing.
func TestImageOptionsAreCheckedBeforeSpend(t *testing.T) {
	prov := catalog(t)
	gpt, _ := entity.NewModel("openai/gpt-image-2")
	gpt.SetModelType(enum.ModelTypeImage)
	plain, _ := entity.NewModel("plain")
	plain.SetModelType(enum.ModelTypeImage)
	prov.SetModels([]entity.Model{gpt, plain})
	setOptions := func(endpoint string, values map[string]any, po map[string]map[string]any) {
		t.Helper()
		o, err := valueobject.NewMediaOptions(endpoint, values, po)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := prov.Model("openai/gpt-image-2")
		m.SetMediaOptions(o)
		prov.SetModels([]entity.Model{m, plain})
	}
	img := &images{}
	caps := &capabilities{caps: valueobject.MediaCapabilities{Aggregated: true, Endpoints: []valueobject.MediaEndpoint{{
		Slug: "openai", Tag: "openai",
		Options: []valueobject.MediaOptionDescriptor{
			{Key: "quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "high"}},
			{Key: "resolution", Kind: valueobject.MediaOptionEnum, Values: []string{"1K", "2K"}},
		},
		ProviderOptions: []valueobject.MediaOptionDescriptor{{Key: "moderation", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low"}}},
	}}}}
	model := "plain"
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: model}}, nil
	}, Adapters{Image: img, Options: caps}, testCredentials{})
	ctx := context.Background()

	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); err != nil || caps.reads != 0 || !img.req.Options.IsZero() {
		t.Fatalf("no options: err %v, reads %d, options %#v", err, caps.reads, img.req.Options)
	}

	model = "openai/gpt-image-2"
	setOptions("openai", map[string]any{"quality": "high", "resolution": "2K"}, map[string]map[string]any{"openai": {"moderation": "low"}})
	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); err != nil {
		t.Fatal(err)
	}
	want := valueobject.MediaRequestOptions{Pin: "openai", Slug: "openai", Values: map[string]any{"quality": "high"},
		ProviderOptions: map[string]any{"moderation": "low"}}
	if !reflect.DeepEqual(img.req.Options, want) {
		t.Errorf("sent %#v, want %#v — a size the call asks for drops the resolution default", img.req.Options, want)
	}

	calls := img.calls
	setOptions("openai", nil, map[string]map[string]any{"openai": {"moderation": "strict"}})
	_, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"})
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "moderation") || img.calls != calls {
		t.Errorf("unsendable option: %v, calls %d→%d", err, calls, img.calls)
	}
	caps.err = apperror.New(502, "could not read the model's generation options", nil)
	setOptions("openai", nil, map[string]map[string]any{"openai": {"moderation": "low"}})
	_, err = app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"})
	if apperror.As(err).StatusCode() != 502 || !strings.Contains(err.Error(), "nothing was sent") || img.calls != calls {
		t.Errorf("unreadable capabilities: %v, calls %d→%d", err, calls, img.calls)
	}

	noCheck := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: model}}, nil
	}, Adapters{Image: img}, testCredentials{})
	if _, err := noCheck.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); err == nil || img.calls != calls {
		t.Errorf("options sent with no way to check them: %v", err)
	}
}

func TestCapabilitiesNamesTheMedia(t *testing.T) {
	caps := &capabilities{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) { return Roles{}, nil }, Adapters{Options: caps}, testCredentials{})
	ctx := context.Background()
	if media, _, err := app.Capabilities(ctx, "or", "veo", false); err != nil || media != enum.ModelTypeVideo {
		t.Errorf("veo: %q %v", media, err)
	}
	if _, _, err := app.Capabilities(ctx, "or", "chat", false); apperror.As(err).StatusCode() != 400 {
		t.Errorf("chat model: %v", err)
	}
	if _, _, err := app.Capabilities(ctx, "or", "gone", false); apperror.As(err).StatusCode() != 404 {
		t.Errorf("missing model: %v", err)
	}
}

// Roster answers each role as a request would find it: the model it runs, or
// the reason a request would fail. A failed capability read is that role's
// note, never the roster's error.
func TestRosterAnswersEachRole(t *testing.T) {
	caps := &capabilities{caps: valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{{Options: []valueobject.MediaOptionDescriptor{{Key: "aspect_ratio", Kind: valueobject.MediaOptionEnum, Values: []string{"1:1"}}}}}}}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "nano"}, Video: Assignment{ProviderID: "or", ModelID: "gone"}}, nil
	}, Adapters{Image: &images{}, Video: &videos{}, Options: caps}, testCredentials{})
	roster, err := app.Roster(context.Background())
	if err != nil || len(roster) != 4 {
		t.Fatalf("roster = %+v, %v", roster, err)
	}
	img, vid, speech := roster[0], roster[1], roster[2]
	if img.Role != enum.ModelTypeImage || img.Problem != "" || img.ModelID != "nano" || img.Capabilities == nil || img.Capabilities.Endpoints[0].Options[0].Key != "aspect_ratio" {
		t.Fatalf("image = %+v", img)
	}
	if !strings.Contains(vid.Problem, "no longer in provider") || vid.Capabilities != nil {
		t.Fatalf("video = %+v, want the missing model named", vid)
	}
	if !strings.Contains(speech.Problem, "not available in this build") {
		t.Fatalf("speech = %+v, want the missing adapter named", speech)
	}
	if caps.reads != 1 {
		t.Fatalf("capabilities read %d times, want once for the one ready model", caps.reads)
	}

	caps.err = apperror.New(502, "the provider did not answer", nil)
	roster, err = app.Roster(context.Background())
	if err != nil || roster[0].Problem != "" || roster[0].Capabilities != nil || !strings.Contains(roster[0].CapabilitiesProblem, "did not answer") {
		t.Fatalf("failed read = %+v, %v", roster[0], err)
	}
}

type speaker struct{ req dservice.SpeechRequest }

func (s *speaker) Speak(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.SpeechRequest) (dservice.Media, error) {
	s.req = req
	return dservice.Media{MediaType: "audio/mpeg"}, nil
}

type transcriber struct{ req dservice.TranscriptionRequest }

func (s *transcriber) Transcribe(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.TranscriptionRequest) (string, error) {
	s.req = req
	return "words", nil
}

// A speech or speech-to-text model's saved defaults fill only what the
// call left empty, after the same fail-closed check generation options
// get: a default the model does not take stops the call.
func TestAudioDefaultsFillWhatTheCallLeftEmpty(t *testing.T) {
	prov := catalog(t)
	tts, _ := entity.NewModel("tts")
	tts.SetModelType(enum.ModelTypeSpeech)
	stt, _ := entity.NewModel("stt")
	stt.SetModelType(enum.ModelTypeTranscription)
	set := func(m *entity.Model, values map[string]any) {
		t.Helper()
		o, err := valueobject.NewMediaOptions("", values, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.SetMediaOptions(o)
		prov.SetModels([]entity.Model{tts, stt})
	}
	set(&tts, map[string]any{"voice": "nova", "instructions": "calm", "speed": 1.5})
	set(&stt, map[string]any{"language": "id", "prompt": "NusaShell"})
	f := func(v float64) *float64 { return &v }
	caps := &capabilities{caps: valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{{Options: []valueobject.MediaOptionDescriptor{
		{Key: "voice", Kind: valueobject.MediaOptionString}, {Key: "instructions", Kind: valueobject.MediaOptionString},
		{Key: "speed", Kind: valueobject.MediaOptionNumber, Min: f(0.25), Max: f(4)},
		{Key: "language", Kind: valueobject.MediaOptionString}, {Key: "prompt", Kind: valueobject.MediaOptionString},
	}}}}}
	sp, tr := &speaker{}, &transcriber{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Speech: Assignment{ProviderID: "or", ModelID: "tts"}, Transcription: Assignment{ProviderID: "or", ModelID: "stt"}}, nil
	}, Adapters{Speech: sp, Transcription: tr, Options: caps}, testCredentials{})
	ctx := context.Background()

	if _, err := app.Speak(ctx, dservice.SpeechRequest{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if sp.req.Voice != "nova" || sp.req.Instructions != "calm" || sp.req.Speed == nil || *sp.req.Speed != 1.5 {
		t.Fatalf("defaults not applied: %+v", sp.req)
	}
	if _, err := app.Speak(ctx, dservice.SpeechRequest{Text: "hi", Voice: "alloy", Speed: f(1)}); err != nil {
		t.Fatal(err)
	}
	if sp.req.Voice != "alloy" || *sp.req.Speed != 1 || sp.req.Instructions != "calm" {
		t.Fatalf("the call's own values must win: %+v", sp.req)
	}
	if _, err := app.Transcribe(ctx, dservice.TranscriptionRequest{Audio: dservice.Media{Data: []byte("a")}}); err != nil {
		t.Fatal(err)
	}
	if tr.req.Language != "id" || tr.req.Prompt != "NusaShell" {
		t.Fatalf("transcription defaults not applied: %+v", tr.req)
	}

	set(&tts, map[string]any{"speed": 9.0})
	sp.req = dservice.SpeechRequest{}
	_, err := app.Speak(ctx, dservice.SpeechRequest{Text: "hi"})
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "Settings → Models → Audio") || sp.req.Text != "" {
		t.Fatalf("an out-of-range default must stop the call: %v, sent %+v", err, sp.req)
	}
}
