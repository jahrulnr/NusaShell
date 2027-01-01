package appmedia

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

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
	key   string
	acct  string
	calls int
}

func (i *images) GenerateImage(_ context.Context, _ *aggregate.Provider, key, accountID string, m entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	i.got, i.req, i.key, i.acct, i.calls = m, req, key, accountID, i.calls+1
	return []dservice.Media{{MediaType: "image/png", Data: []byte("png")}}, nil
}

// staticCredentials answers one bearer, standing in for a refreshed
// sign-in whose token and account id differ from the stored key.
type staticCredentials struct{ bearer appprovider.Bearer }

func (c staticCredentials) CredentialFor(context.Context, *aggregate.Provider, string) (appprovider.Bearer, error) {
	return c.bearer, nil
}

// failingCredentials refuses every resolution.
type failingCredentials struct{ err error }

func (f failingCredentials) CredentialFor(context.Context, *aggregate.Provider, string) (appprovider.Bearer, error) {
	return appprovider.Bearer{}, f.err
}

type videos struct{ calls int }

func (v *videos) GenerateVideo(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ dservice.VideoRequest, _ dservice.VideoProgress) (dservice.Media, error) {
	v.calls++
	return dservice.Media{MediaType: "video/mp4"}, nil
}

type musician struct {
	req   dservice.MusicRequest
	key   string
	model entity.Model
	calls int
}

func (m *musician) Generate(_ context.Context, _ *aggregate.Provider, key string, model entity.Model, req dservice.MusicRequest) (dservice.MusicResult, error) {
	m.req, m.key, m.model, m.calls = req, key, model, m.calls+1
	return dservice.MusicResult{Audio: []byte("mp3"), MediaType: "audio/mpeg"}, nil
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
	lyria, _ := entity.NewModel("lyria")
	lyria.SetModelType(enum.ModelTypeMusic)
	lyria.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	lyria.SetOutputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	both, _ := entity.NewModel("both")
	both.SetModelType(enum.ModelTypeTextSpeech)
	both.SetInputModalities([]enum.Modality{enum.ModalityText})
	both.SetOutputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	p.SetModels([]entity.Model{textOnly, edit, chat, veo, lyria, both})
	return &p
}

func TestImageRoleResolution(t *testing.T) {
	var roles Roles
	img := &images{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{Image: img}, testCredentials{}, nil, nil)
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
	}, Adapters{Video: vid}, testCredentials{}, nil, nil)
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
	}, Adapters{Image: img, Options: caps}, testCredentials{}, nil, nil)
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
	}, Adapters{Image: img}, testCredentials{}, nil, nil)
	if _, err := noCheck.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); err == nil || img.calls != calls {
		t.Errorf("options sent with no way to check them: %v", err)
	}
}

func TestCapabilitiesNamesTheMedia(t *testing.T) {
	caps := &capabilities{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) { return Roles{}, nil }, Adapters{Options: caps}, testCredentials{}, nil, nil)
	ctx := context.Background()
	if media, _, err := app.Capabilities(ctx, "or", "veo", false); err != nil || media != enum.ModelTypeVideo {
		t.Errorf("veo: %q %v", media, err)
	}
	if media, _, err := app.Capabilities(ctx, "or", "both", false); err != nil || media != enum.ModelTypeSpeech {
		t.Errorf("text-speech: %q %v, want its media surface to be speech", media, err)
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
	}, Adapters{Image: &images{}, Video: &videos{}, Options: caps}, testCredentials{}, nil, nil)
	roster, err := app.Roster(context.Background())
	if err != nil || len(roster) != 5 {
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

	roster, err = app.Roster(context.Background())
	if err != nil || len(roster) != 5 {
		t.Fatalf("roster = %+v, %v", roster, err)
	}
	music := roster[4]
	if !strings.Contains(music.Problem, "not available in this build") {
		t.Fatalf("music = %+v, want the missing adapter named", music)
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
	}, Adapters{Speech: sp, Transcription: tr, Options: caps}, testCredentials{}, nil, nil)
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

// The whole bearer reaches the adapter: a refreshed sign-in's token and
// account id ride beside the provider, not just the stored key.
func TestImageBearerReachesAdapter(t *testing.T) {
	img := &images{}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "nano"}}, nil
	}, Adapters{Image: img}, staticCredentials{bearer: appprovider.Bearer{Token: "t2", AccountID: "acct"}}, nil, nil)
	if _, err := app.GenerateImage(context.Background(), dservice.ImageRequest{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if img.key != "t2" || img.acct != "acct" {
		t.Fatalf("adapter saw key %q account %q", img.key, img.acct)
	}
}

// A credential that cannot be resolved makes the role unavailable: the
// roster carries the reason as the role's Problem with the rest of the
// role still filled, and a request fails before the adapter is called.
func TestImageRoleProblemWhenBearerFails(t *testing.T) {
	img := &images{}
	creds := failingCredentials{err: apperror.New(401, "sign in again to use this provider", nil)}
	app := New(providers{prov: catalog(t)}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "nano"}}, nil
	}, Adapters{Image: img, Options: &capabilities{}}, creds, nil, nil)
	ctx := context.Background()

	roster, err := app.Roster(ctx)
	if err != nil || len(roster) != 5 {
		t.Fatalf("roster = %+v, %v", roster, err)
	}
	r := roster[0]
	if r.Problem != "sign in again to use this provider" || r.CapabilitiesProblem != "" || r.ModelID != "nano" {
		t.Fatalf("image role = %+v — the sign-in failure is the role's Problem, not a capabilities note", r)
	}

	if _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); apperror.As(err).Error() != "sign in again to use this provider" {
		t.Fatalf("generate err %v", err)
	}
	if img.calls != 0 {
		t.Fatalf("adapter called %d times without a credential", img.calls)
	}
}

// The music role's refusal is its own copy: unassigned reads as off with
// the Settings pointer, a wrong-type model fails the role check, and a
// set role runs the request through the adapter.
func TestMusicRoleResolution(t *testing.T) {
	mus := &musician{}
	var roles Roles
	app := New(providers{prov: catalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{Music: mus}, testCredentials{}, nil, nil)
	ctx := context.Background()

	if _, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p"}); err == nil ||
		apperror.As(err).Error() != "Music generation is off. Set the Music model in Settings → Models." {
		t.Fatalf("unassigned: %v", err)
	}
	roles.Music = Assignment{ProviderID: "or", ModelID: "chat"}
	if _, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("chat model: %v", err)
	}
	roles.Music = Assignment{ProviderID: "or", ModelID: "lyria"}
	got, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p", Lyrics: "la", DurationSeconds: 30})
	if err != nil || got.MediaType != "audio/mpeg" || mus.calls != 1 {
		t.Fatalf("generate: %v %+v calls %d", err, got, mus.calls)
	}
	if mus.req.Prompt != "p" || mus.req.Lyrics != "la" || mus.req.DurationSeconds != 30 || mus.model.ID() != "lyria" {
		t.Fatalf("adapter saw %+v model %q", mus.req, mus.model.ID())
	}

	noAdapter := New(providers{prov: catalog(t)}, func() (Roles, error) { return roles, nil }, Adapters{}, testCredentials{}, nil, nil)
	if _, err := noAdapter.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p"}); apperror.As(err).StatusCode() != 501 {
		t.Fatalf("missing adapter: %v", err)
	}
}

// A music model's saved duration fills only a call that left it empty,
// behind the same fail-closed capability check the other media options get.
func TestMusicDurationDefaultFillsEmpty(t *testing.T) {
	prov := catalog(t)
	lyria, _ := prov.Model("lyria")
	o, err := valueobject.NewMediaOptions("", map[string]any{"duration": 90}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lyria.SetMediaOptions(o)
	prov.SetModels([]entity.Model{lyria})
	caps := &capabilities{caps: valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{{Options: []valueobject.MediaOptionDescriptor{
		{Key: "duration", Kind: valueobject.MediaOptionInteger, Min: new(float64(1)), Max: new(float64(180))},
	}}}}}
	mus := &musician{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Music: Assignment{ProviderID: "or", ModelID: "lyria"}}, nil
	}, Adapters{Music: mus, Options: caps}, testCredentials{}, nil, nil)
	ctx := context.Background()

	if _, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if mus.req.DurationSeconds != 90 {
		t.Fatalf("saved duration not applied: %+v", mus.req)
	}
	if _, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p", DurationSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	if mus.req.DurationSeconds != 30 {
		t.Fatalf("the call's own duration must win: %+v", mus.req)
	}
}

// A reference image needs a model that declares image input; one that
// takes text only refuses before the paid call.
func TestMusicReferenceImageNeedsImageInput(t *testing.T) {
	prov := catalog(t)
	textOnly, _ := entity.NewModel("lyria-text")
	textOnly.SetModelType(enum.ModelTypeMusic)
	textOnly.SetInputModalities([]enum.Modality{enum.ModalityText})
	textOnly.SetOutputModalities([]enum.Modality{enum.ModalityAudio})
	prov.SetModels([]entity.Model{textOnly})
	mus := &musician{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Music: Assignment{ProviderID: "or", ModelID: "lyria-text"}}, nil
	}, Adapters{Music: mus}, testCredentials{}, nil, nil)

	if _, err := app.GenerateMusic(context.Background(), dservice.MusicRequest{Prompt: "p", ReferenceImage: []byte("png")}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("reference image on a text-only model: %v", err)
	}
	if mus.calls != 0 {
		t.Fatalf("adapter called %d times", mus.calls)
	}
}

// studioProvider carries one model per studio kind, each declaring the
// input modalities its references need.
func studioProvider(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := entity.NewModel("img")
	img.SetModelType(enum.ModelTypeImage)
	img.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	vid, _ := entity.NewModel("vid")
	vid.SetModelType(enum.ModelTypeVideo)
	vid.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityAudio})
	mus, _ := entity.NewModel("mus")
	mus.SetModelType(enum.ModelTypeMusic)
	mus.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	p.SetModels([]entity.Model{img, vid, mus})
	return &p
}

// studioReport supports every call-owned field and reference the studio
// tests send — the documented evidence a *With call is checked against.
func studioReport() valueobject.StudioCapabilities {
	one, four, maxDur := 1.0, 4.0, 600.0
	return valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{
			"aspectRatio": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "aspect_ratio", Kind: valueobject.MediaOptionEnum, Values: []string{"16:9", "1:1"},
			}},
			"size": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "size", Kind: valueobject.MediaOptionEnum, Values: []string{"1024x1024", "512x512"},
			}},
			"resolution": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "resolution", Kind: valueobject.MediaOptionString,
			}},
			"count": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "n", Kind: valueobject.MediaOptionInteger, Min: &one, Max: &four,
			}},
			"duration": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "duration", Kind: valueobject.MediaOptionInteger, Min: &one, Max: &maxDur,
			}},
			"generateAudio": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "generate_audio", Kind: valueobject.MediaOptionBoolean,
			}},
		},
		References: map[string]valueobject.StudioReferenceCapability{
			"image":      {Status: valueobject.StudioCapabilitySupported, MaxCount: 16},
			"firstFrame": {Status: valueobject.StudioCapabilitySupported, MaxCount: 1},
			"lastFrame":  {Status: valueobject.StudioCapabilitySupported, MaxCount: 1},
			"audio":      {Status: valueobject.StudioCapabilitySupported, MaxCount: 4},
		},
	}
}

func studioCapsValue(report valueobject.StudioCapabilities) valueobject.MediaCapabilities {
	return valueobject.MediaCapabilities{
		Endpoints: []valueobject.MediaEndpoint{{Name: "Direct", Studio: report}}, // the implicit empty-slug endpoint
	}
}

func imageRefs(n int) []dservice.Media {
	refs := make([]dservice.Media, n)
	for i := range refs {
		refs[i] = dservice.Media{MediaType: "image/png", Data: []byte("x")}
	}
	return refs
}

// An explicitly bound image call revalidates its call-owned fields and
// references against fresh capability evidence before the paid call:
// documented values pass, anything else refuses without reaching the
// adapter — while a request asking only for defaults never reads
// capabilities at all, and the role path is untouched.
func TestStudioImageWithCapabilityGate(t *testing.T) {
	prov := studioProvider(t)
	img := &images{}
	caps := &capabilities{caps: studioCapsValue(studioReport())}
	app := New(providers{prov: prov}, func() (Roles, error) { return Roles{}, nil },
		Adapters{Image: img, Options: caps}, testCredentials{}, nil, nil)
	ctx := context.Background()
	status := func(err error) int { return apperror.As(err).StatusCode() }

	// Documented size, count, and the full sixteen references pass.
	if _, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", AspectRatio: "16:9", Size: "1024x1024", Count: 2, References: imageRefs(16)}); err != nil {
		t.Fatalf("documented request: %v", err)
	}
	if img.calls != 1 {
		t.Fatalf("image calls = %d", img.calls)
	}

	// An out-of-enum size and a seventeenth reference both refuse before
	// the adapter — the capability read happens per call, so a report
	// that changed since the picker read it cannot slip through.
	for name, req := range map[string]dservice.ImageRequest{
		"size outside the enum": {Prompt: "p", Size: "2048x2048"},
		"seventeen references":  {Prompt: "p", References: imageRefs(17)},
		"unknown aspect ratio":  {Prompt: "p", AspectRatio: "21:9"},
	} {
		calls := img.calls
		_, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{}, req)
		if status(err) != 400 || !strings.Contains(err.Error(), "studio capabilities do not permit this request") || img.calls != calls {
			t.Errorf("%s: err %v, calls %d→%d", name, err, calls, img.calls)
		}
	}

	// Unsupported evidence refuses with its own text; unknown — an
	// absent report or a missing key — is unverified, not denied, so the
	// explicitly supplied values reach the provider unchanged.
	noSize := studioReport()
	noSize.Parameters["size"] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	caps.caps = studioCapsValue(noSize)
	calls := img.calls
	if _, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); status(err) != 400 ||
		!strings.Contains(err.Error(), "studio parameter size is unsupported") || img.calls != calls {
		t.Errorf("unsupported size: %v, calls %d→%d", err, calls, img.calls)
	}
	caps.caps = studioCapsValue(valueobject.StudioCapabilities{})
	calls = img.calls
	if _, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", Size: "2048x2048", AspectRatio: "21:9", References: imageRefs(3)}); err != nil || img.calls != calls+1 {
		t.Errorf("unknown evidence: %v, calls %d→%d", err, calls, img.calls)
	}
	caps.caps = studioCapsValue(studioReport())

	// A parameter the constructor itself refuses maps to its own error.
	if _, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", Count: 9}); status(err) != 400 ||
		!strings.Contains(err.Error(), "invalid studio parameters") {
		t.Errorf("invalid params: %v", err)
	}

	// An endpoint the report does not serve is not a capability
	// question: capability validation lets the values through as
	// unverified, and the pin itself fails the saved-options check
	// before the adapter.
	pinned, err := valueobject.NewMediaOptions("bedrock", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls = img.calls
	if _, err := app.GenerateImageWith(ctx, "or", "img", pinned,
		dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); status(err) != 409 ||
		!strings.Contains(err.Error(), "endpoint bedrock no longer serves this model") || img.calls != calls {
		t.Errorf("unserved endpoint: %v, calls %d→%d", err, calls, img.calls)
	}

	// A capability read that fails propagates; nothing is dispatched.
	caps.err = apperror.New(502, "the provider did not answer", nil)
	calls = img.calls
	if _, err := app.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); status(err) != 502 || img.calls != calls {
		t.Errorf("read failure: %v, calls %d→%d", err, calls, img.calls)
	}
	caps.err = nil

	// An unknown binding fails before any capability work.
	if _, err := app.GenerateImageWith(ctx, "gone", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); status(err) != 404 {
		t.Errorf("unknown provider: %v", err)
	}

	// Defaults skip the capability read entirely — even with no Options
	// adapter at all — and the role path never sees the studio check.
	bare := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "img"}}, nil
	}, Adapters{Image: img}, testCredentials{}, nil, nil)
	if _, err := bare.GenerateImageWith(ctx, "or", "img", valueobject.MediaOptions{},
		dservice.ImageRequest{Prompt: "p"}); err != nil {
		t.Fatalf("defaults without a capability service: %v", err)
	}
	reads := caps.reads
	if _, err := bare.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p", Size: "not-an-option"}); err != nil {
		t.Fatalf("role path: %v", err)
	}
	if caps.reads != reads {
		t.Fatalf("role path read capabilities %d extra times", caps.reads-reads)
	}
}

// The video call maps its typed fields and references onto the same
// gate: frames count as references, audio references are the only ones
// req.References may carry, and an explicit false generateAudio counts
// as a set value.
func TestStudioVideoWithCapabilityGate(t *testing.T) {
	prov := studioProvider(t)
	vid := &videos{}
	caps := &capabilities{caps: studioCapsValue(studioReport())}
	app := New(providers{prov: prov}, func() (Roles, error) { return Roles{}, nil },
		Adapters{Video: vid, Options: caps}, testCredentials{}, nil, nil)
	ctx := context.Background()

	off := false
	frame := &dservice.Media{MediaType: "image/png", Data: []byte("x")}
	audioRef := dservice.Media{MediaType: "audio/mpeg", Data: []byte("x")}
	if _, err := app.GenerateVideoWith(ctx, "or", "vid", valueobject.MediaOptions{},
		dservice.VideoRequest{Prompt: "p", AspectRatio: "16:9", Resolution: "1080p", Duration: 8,
			GenerateAudio: &off, FirstFrame: frame, LastFrame: frame,
			References: []dservice.Media{audioRef, audioRef}}, nil); err != nil {
		t.Fatalf("documented video request: %v", err)
	}
	if vid.calls != 1 {
		t.Fatalf("video calls = %d", vid.calls)
	}

	// A non-audio entry in References refuses before the capability read
	// and before the adapter, with its own exact error.
	reads := caps.reads
	calls := vid.calls
	_, err := app.GenerateVideoWith(ctx, "or", "vid", valueobject.MediaOptions{},
		dservice.VideoRequest{Prompt: "p", References: []dservice.Media{{MediaType: "image/png", Data: []byte("x")}}}, nil)
	if err == nil || err.Error() != "studio video references must be audio" || vid.calls != calls || caps.reads != reads {
		t.Fatalf("non-audio reference: %v (calls %d→%d, reads %d→%d)", err, calls, vid.calls, reads, caps.reads)
	}

	// An absent capability is unverified, not denied: explicit false
	// reaches the provider like any staged value. Unsupported refuses,
	// and an unset field never asks.
	noAudio := studioReport()
	delete(noAudio.Parameters, "generateAudio")
	caps.caps = studioCapsValue(noAudio)
	calls = vid.calls
	if _, err := app.GenerateVideoWith(ctx, "or", "vid", valueobject.MediaOptions{},
		dservice.VideoRequest{Prompt: "p", GenerateAudio: &off}, nil); err != nil || vid.calls != calls+1 {
		t.Errorf("explicit false without evidence: %v, calls %d→%d", err, calls, vid.calls)
	}
	noAudio.Parameters["generateAudio"] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	caps.caps = studioCapsValue(noAudio)
	calls = vid.calls
	if _, err := app.GenerateVideoWith(ctx, "or", "vid", valueobject.MediaOptions{},
		dservice.VideoRequest{Prompt: "p", GenerateAudio: &off}, nil); apperror.As(err).StatusCode() != 400 ||
		!strings.Contains(err.Error(), "studio parameter generateAudio is unsupported") || vid.calls != calls {
		t.Errorf("unsupported generateAudio: %v, calls %d→%d", err, calls, vid.calls)
	}
	if _, err := app.GenerateVideoWith(ctx, "or", "vid", valueobject.MediaOptions{},
		dservice.VideoRequest{Prompt: "p"}, nil); err != nil {
		t.Errorf("unset generateAudio: %v", err)
	}
	caps.caps = studioCapsValue(studioReport())
}

// Music carries no call-owned parameters; its one reference image is the
// only input the gate checks.
func TestStudioMusicWithCapabilityGate(t *testing.T) {
	prov := studioProvider(t)
	mus := &musician{}
	caps := &capabilities{caps: studioCapsValue(studioReport())}
	app := New(providers{prov: prov}, func() (Roles, error) { return Roles{}, nil },
		Adapters{Music: mus, Options: caps}, testCredentials{}, nil, nil)
	ctx := context.Background()

	if _, err := app.GenerateMusicWith(ctx, "or", "mus", valueobject.MediaOptions{},
		dservice.MusicRequest{Prompt: "p", ReferenceImage: []byte("png"), ReferenceMediaType: "image/png"}); err != nil {
		t.Fatalf("reference image: %v", err)
	}
	if mus.calls != 1 {
		t.Fatalf("music calls = %d", mus.calls)
	}

	noImage := studioReport()
	noImage.References["image"] = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	caps.caps = studioCapsValue(noImage)
	calls := mus.calls
	if _, err := app.GenerateMusicWith(ctx, "or", "mus", valueobject.MediaOptions{},
		dservice.MusicRequest{Prompt: "p", ReferenceImage: []byte("png"), ReferenceMediaType: "image/png"}); apperror.As(err).StatusCode() != 400 ||
		!strings.Contains(err.Error(), "studio reference image is unsupported") || mus.calls != calls {
		t.Errorf("unsupported image reference: %v, calls %d→%d", err, calls, mus.calls)
	}

	// An absent reference capability is unverified: the image reaches
	// the provider unchanged.
	delete(noImage.References, "image")
	caps.caps = studioCapsValue(noImage)
	if _, err := app.GenerateMusicWith(ctx, "or", "mus", valueobject.MediaOptions{},
		dservice.MusicRequest{Prompt: "p", ReferenceImage: []byte("png"), ReferenceMediaType: "image/png"}); err != nil || mus.calls != calls+1 {
		t.Errorf("unknown image reference: %v, calls %d→%d", err, calls, mus.calls)
	}
}

// recCalls is the telemetry fake: it keeps every model_calls row the
// media use cases record, in order.
type recCalls struct {
	rows []valueobject.ModelCall
	err  error
}

func (f *recCalls) Record(_ context.Context, c valueobject.ModelCall) error {
	f.rows = append(f.rows, c)
	return f.err
}

func (f *recCalls) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}

func (f *recCalls) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}

func (f *recCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }

// failImages is an image adapter whose call always fails.
type failImages struct{ err error }

func (f *failImages) GenerateImage(context.Context, *aggregate.Provider, string, string, entity.Model, dservice.ImageRequest) ([]dservice.Media, error) {
	return nil, f.err
}

// multiImages returns n payloads so a test can see the item count reach
// the cost rule.
type multiImages struct{ n int }

func (m *multiImages) GenerateImage(context.Context, *aggregate.Provider, string, string, entity.Model, dservice.ImageRequest) ([]dservice.Media, error) {
	out := make([]dservice.Media, m.n)
	for i := range out {
		out[i] = dservice.Media{MediaType: "image/png", Data: []byte("png")}
	}
	return out, nil
}

// Every generation kind writes exactly one model_calls row on success:
// the media kind as purpose, zero tokens, harness runtime, the resolved
// provider and model, and nil cost while the card declares no request
// rate.
func TestMediaCallsRecordOneRowPerKind(t *testing.T) {
	prov := catalog(t)
	tts, _ := entity.NewModel("tts")
	tts.SetModelType(enum.ModelTypeSpeech)
	stt, _ := entity.NewModel("stt")
	stt.SetModelType(enum.ModelTypeTranscription)
	prov.SetModels(append(prov.Models(), tts, stt))

	img, vid, sp, tr, mus := &images{}, &videos{}, &speaker{}, &transcriber{}, &musician{}
	rec := &recCalls{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{
			Image: Assignment{ProviderID: "or", ModelID: "nano"}, Video: Assignment{ProviderID: "or", ModelID: "veo"},
			Speech: Assignment{ProviderID: "or", ModelID: "tts"}, Transcription: Assignment{ProviderID: "or", ModelID: "stt"},
			Music: Assignment{ProviderID: "or", ModelID: "lyria"},
		}, nil
	}, Adapters{Image: img, Video: vid, Speech: sp, Transcription: tr, Music: mus}, testCredentials{}, rec, nil)

	ctx := dservice.WithConversationID(context.Background(), "conv-1")
	calls := []struct {
		purpose enum.CallPurpose
		model   string
		run     func() error
	}{
		{enum.CallPurposeImage, "nano", func() error { _, err := app.GenerateImage(ctx, dservice.ImageRequest{Prompt: "p"}); return err }},
		{enum.CallPurposeVideo, "veo", func() error { _, err := app.GenerateVideo(ctx, dservice.VideoRequest{Prompt: "p"}, nil); return err }},
		{enum.CallPurposeSpeech, "tts", func() error { _, err := app.Speak(ctx, dservice.SpeechRequest{Text: "hi"}); return err }},
		{enum.CallPurposeTranscription, "stt", func() error {
			_, err := app.Transcribe(ctx, dservice.TranscriptionRequest{Audio: dservice.Media{Data: []byte("a")}})
			return err
		}},
		{enum.CallPurposeMusic, "lyria", func() error { _, err := app.GenerateMusic(ctx, dservice.MusicRequest{Prompt: "p"}); return err }},
	}
	for _, c := range calls {
		if err := c.run(); err != nil {
			t.Fatalf("%s: %v", c.purpose, err)
		}
	}
	if len(rec.rows) != len(calls) {
		t.Fatalf("rows = %d, want %d", len(rec.rows), len(calls))
	}
	for i, c := range calls {
		row := rec.rows[i]
		if row.Purpose != c.purpose || row.Model != c.model || row.RuntimeID != "or" ||
			row.Runtime != enum.RuntimeHarness || row.ConversationID != "conv-1" || row.Failed ||
			row.StatusCode != 200 || row.CostUSD != nil ||
			row.Input != 0 || row.Output != 0 || row.CacheRead != 0 || row.CacheWrite != 0 {
			t.Fatalf("row %d = %+v, want purpose %s model %s", i, row, c.purpose, c.model)
		}
	}
}

// Cost is the card's per-request rate times the items generated; a card
// without one records nil — unknown, not free.
func TestMediaCallCostIsRequestRateTimesItems(t *testing.T) {
	prov := catalog(t)
	priced, _ := entity.NewModel("img2")
	priced.SetModelType(enum.ModelTypeImage)
	card, err := valueobject.NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	priced.SetPricing(card.WithRequestRate(0.04))
	plain, _ := entity.NewModel("img3")
	plain.SetModelType(enum.ModelTypeImage)
	prov.SetModels([]entity.Model{priced, plain})

	rec := &recCalls{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "img2"}}, nil
	}, Adapters{Image: &multiImages{n: 2}}, testCredentials{}, rec, nil)
	if _, err := app.GenerateImage(context.Background(), dservice.ImageRequest{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if len(rec.rows) != 1 || rec.rows[0].CostUSD == nil || *rec.rows[0].CostUSD != 0.08 {
		t.Fatalf("rows = %+v, want one row costing 0.04 x 2", rec.rows)
	}

	app.roles = func() (Roles, error) { return Roles{Image: Assignment{ProviderID: "or", ModelID: "img3"}}, nil }
	if _, err := app.GenerateImage(context.Background(), dservice.ImageRequest{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if len(rec.rows) != 2 || rec.rows[1].CostUSD != nil {
		t.Fatalf("unpriced card must record nil cost, got %+v", rec.rows[1])
	}
}

// The same card and item count costs the same on an API endpoint and on a
// ChatGPT-plan one, where the plan bills nothing per call: the cost there is
// marked as the estimate it is.
func TestMediaCallCostFollowsProviderPlan(t *testing.T) {
	mkprov := func(id, endpoint string) *aggregate.Provider {
		p, err := aggregate.NewProvider(id, "", endpoint, enum.StyleResponses)
		if err != nil {
			t.Fatal(err)
		}
		img, _ := entity.NewModel("img5")
		img.SetModelType(enum.ModelTypeImage)
		card, err := valueobject.NewPricing(0, 0, 0, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		img.SetPricing(card.WithRequestRate(0.04))
		p.SetModels([]entity.Model{img})
		return &p
	}
	rec := &recCalls{}
	for _, tc := range []struct {
		id       string
		endpoint string
	}{
		{"oai", "https://api.openai.com/v1"},
		{"cg", "https://chatgpt.com/backend-api/codex"},
	} {
		prov := mkprov(tc.id, tc.endpoint)
		app := New(providers{prov: prov}, func() (Roles, error) {
			return Roles{Image: Assignment{ProviderID: tc.id, ModelID: "img5"}}, nil
		}, Adapters{Image: &multiImages{n: 2}}, testCredentials{}, rec, nil)
		if _, err := app.GenerateImage(context.Background(), dservice.ImageRequest{Prompt: "p"}); err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
	}
	if len(rec.rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rec.rows))
	}
	api, plan := rec.rows[0], rec.rows[1]
	if api.CostUSD == nil || *api.CostUSD != 0.08 || api.CostEstimated {
		t.Fatalf("api.openai.com row = %+v, want cost 0.08, charged", api)
	}
	if plan.CostUSD == nil || *plan.CostUSD != 0.08 || !plan.CostEstimated || plan.RuntimeID != "cg" {
		t.Fatalf("chatgpt.com row = %+v, want the same cost as an estimate", plan)
	}
	if api.Service != enum.ServiceOpenAIAPI || plan.Service != enum.ServiceChatGPTPlan {
		t.Fatalf("services = %q/%q, want openai_api/chatgpt_plan", api.Service, plan.Service)
	}
}

// A failed generation still records its row — nil cost, the same
// purpose, the failure's status and kind.
func TestMediaCallFailureRecordsNilCostSamePurpose(t *testing.T) {
	prov := catalog(t)
	priced, _ := entity.NewModel("img4")
	priced.SetModelType(enum.ModelTypeImage)
	card, err := valueobject.NewPricing(0, 0, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	priced.SetPricing(card.WithRequestRate(0.04))
	prov.SetModels([]entity.Model{priced})

	rec := &recCalls{}
	app := New(providers{prov: prov}, func() (Roles, error) {
		return Roles{Image: Assignment{ProviderID: "or", ModelID: "img4"}}, nil
	}, Adapters{Image: &failImages{err: apperror.New(502, "the provider did not answer", nil)}}, testCredentials{}, rec, nil)

	if _, err := app.GenerateImage(context.Background(), dservice.ImageRequest{Prompt: "p"}); err == nil {
		t.Fatal("expected the provider failure")
	}
	if len(rec.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rec.rows))
	}
	row := rec.rows[0]
	if !row.Failed || row.Purpose != enum.CallPurposeImage || row.CostUSD != nil ||
		row.StatusCode != 502 || row.ErrorKind == "" || row.Error == "" {
		t.Fatalf("failed row = %+v", row)
	}
}

// speechAdapter is the cloud speech family, scripted per test.
type speechAdapter struct {
	calls  int
	media  dservice.Media
	err    error
	gotReq dservice.SpeechRequest
}

func (s *speechAdapter) Speak(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.SpeechRequest) (dservice.Media, error) {
	s.calls++
	s.gotReq = req
	if s.err != nil {
		return dservice.Media{}, s.err
	}
	return s.media, nil
}

func speechCatalog(t *testing.T) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	tts, _ := entity.NewModel("tts-1")
	tts.SetModelType(enum.ModelTypeSpeech)
	p.SetModels([]entity.Model{tts})
	return &p
}

// TestSpeakSourceRule walks the speech-source rule: an assigned cloud
// model runs and its failure is the answer — never a fall-through to the
// installed offline voice; an empty role runs the ready offline voice;
// neither refuses with the unset message.
func TestSpeakSourceRule(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	cloudMedia := dservice.Media{MediaType: "audio/wav", Data: []byte("cloud")}
	offlineMedia := dservice.Media{MediaType: "audio/wav", Data: []byte("offline")}
	speakRoles := Roles{Speech: Assignment{ProviderID: "or", ModelID: "tts-1"}}

	readyOffline := func(synth *fakeSynthesizer) *Offline {
		inst := &fakeInstaller{piper: true, voices: map[string]bool{voice: true}}
		return speakOfflineForTest(inst, voice, synth)
	}
	coldOffline := func(synth *fakeSynthesizer) *Offline {
		inst := &fakeInstaller{piper: true}
		return speakOfflineForTest(inst, voice, synth)
	}
	newApp := func(speech *speechAdapter, offline OfflineSpeaker, roles Roles) *App {
		return New(providers{prov: speechCatalog(t)}, func() (Roles, error) { return roles, nil },
			Adapters{Speech: speech, Offline: offline}, testCredentials{}, nil, nil)
	}

	t.Run("cloud answers", func(t *testing.T) {
		cloud := &speechAdapter{media: cloudMedia}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, readyOffline(synth), speakRoles)
		out, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err != nil || string(out.Data) != "cloud" {
			t.Fatalf("out = %q, %v", out.Data, err)
		}
		if cloud.calls != 1 || synth.calls != 0 {
			t.Fatalf("cloud calls %d, synth calls %d", cloud.calls, synth.calls)
		}
	})

	t.Run("cloud fails never falls back to offline", func(t *testing.T) {
		cloud := &speechAdapter{err: apperror.New(502, "the provider did not answer", nil)}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, readyOffline(synth), speakRoles)
		_, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err == nil || !strings.Contains(err.Error(), "or/tts-1") || !strings.Contains(err.Error(), "the provider did not answer") {
			t.Fatalf("err = %v, want the cloud error naming the model", err)
		}
		if cloud.calls != 1 || synth.calls != 0 {
			t.Fatalf("cloud %d, synth %d — the offline voice must not run", cloud.calls, synth.calls)
		}
	})

	t.Run("cloud fails, offline not ready", func(t *testing.T) {
		cloud := &speechAdapter{err: apperror.New(502, "the provider did not answer", nil)}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, coldOffline(synth), speakRoles)
		_, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err == nil || !strings.Contains(err.Error(), "or/tts-1") {
			t.Fatalf("err = %v, want the cloud error", err)
		}
		if synth.calls != 0 {
			t.Fatal("synthesizer ran while not ready")
		}
	})

	t.Run("no model, offline ready", func(t *testing.T) {
		cloud := &speechAdapter{media: cloudMedia}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, readyOffline(synth), Roles{})
		out, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err != nil || string(out.Data) != "offline" {
			t.Fatalf("out = %q, %v", out.Data, err)
		}
		if cloud.calls != 0 || synth.calls != 1 || synth.req.VoiceID != voice {
			t.Fatalf("cloud %d, synth %+v", cloud.calls, synth.req)
		}
	})

	t.Run("an installed voice that cannot run says why", func(t *testing.T) {
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		off := speakOfflineForTest(&fakeInstaller{piper: true, piperReason: "needs /usr/bin/python3.12, which is no longer there", voices: map[string]bool{voice: true}}, voice, synth)
		_, err := newApp(&speechAdapter{}, off, Roles{}).Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if ae := apperror.As(err); ae == nil || ae.StatusCode() != 409 || !strings.Contains(ae.Error(), "installed but cannot run: needs /usr/bin/python3.12") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no model, offline not ready", func(t *testing.T) {
		cloud := &speechAdapter{media: cloudMedia}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, coldOffline(synth), Roles{})
		_, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		want := "no text-to-speech is set — pick a model in Settings → Models (a cloud model, or an installed offline voice)"
		if err == nil || err.Error() != want || apperror.As(err).StatusCode() != 409 {
			t.Fatalf("err = %v, want the unset refusal %q", err, want)
		}
		if cloud.calls != 0 || synth.calls != 0 {
			t.Fatalf("cloud %d, synth %d", cloud.calls, synth.calls)
		}
	})

	t.Run("voice argument mismatch", func(t *testing.T) {
		cloud := &speechAdapter{media: cloudMedia}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, readyOffline(synth), Roles{})
		_, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo", Voice: "other-voice"})
		want := "Offline voice \"other-voice\" is not installed. The installed offline voice is \"" + voice + "\"."
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if synth.calls != 0 {
			t.Fatal("synthesizer ran for a mismatched voice")
		}
	})

	t.Run("voice argument names the selected voice", func(t *testing.T) {
		cloud := &speechAdapter{media: cloudMedia}
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := newApp(cloud, readyOffline(synth), Roles{})
		out, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo", Voice: voice})
		if err != nil || string(out.Data) != "offline" {
			t.Fatalf("out = %q, %v", out.Data, err)
		}
		if synth.calls != 1 {
			t.Fatalf("synth calls = %d", synth.calls)
		}
	})

	t.Run("no speech adapter, offline ready", func(t *testing.T) {
		synth := &fakeSynthesizer{data: offlineMedia.Data}
		app := New(providers{prov: speechCatalog(t)}, func() (Roles, error) { return Roles{}, nil },
			Adapters{Offline: readyOffline(synth)}, testCredentials{}, nil, nil)
		out, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err != nil || string(out.Data) != "offline" {
			t.Fatalf("out = %q, %v", out.Data, err)
		}
	})

	t.Run("cloud assigned, no offline rung", func(t *testing.T) {
		cloud := &speechAdapter{err: apperror.New(502, "the provider did not answer", nil)}
		app := newApp(cloud, nil, speakRoles)
		_, err := app.Speak(context.Background(), dservice.SpeechRequest{Text: "halo"})
		if err == nil || !strings.Contains(err.Error(), "or/tts-1") {
			t.Fatalf("err = %v, want the cloud error naming the model", err)
		}
	})
}

// offlineSTTFake is the installed whisper engine, scripted per test: it
// records the request and answers with a scripted transcript.
type offlineSTTFake struct {
	broken string // why an installed engine cannot run
	calls  int
	req    dservice.OfflineTranscriptionRequest
	text   string
	err    error
	ready  bool
}

func (o *offlineSTTFake) Transcribe(_ context.Context, req dservice.OfflineTranscriptionRequest) (string, error) {
	o.calls++
	o.req = req
	if o.err != nil {
		return "", o.err
	}
	return o.text, nil
}

func (o *offlineSTTFake) Identity() string          { return "offline/whisper/ggml-small" }
func (o *offlineSTTFake) Available() (bool, string) { return o.ready, o.broken }

// sttCloud is the cloud transcription adapter, scripted per test.
type sttCloud struct {
	calls int
	text  string
	err   error
}

func (s *sttCloud) Transcribe(context.Context, *aggregate.Provider, string, entity.Model, dservice.TranscriptionRequest) (string, error) {
	s.calls++
	if s.err != nil {
		return "", s.err
	}
	return s.text, nil
}

// TestTranscribeSourceRule walks the transcription side of the
// speech-source rule — the path the composer's voice input and the
// media MCP transcribe tool share: an assigned cloud model runs and its
// failure is the answer; an empty role runs the ready offline engine;
// neither refuses with the unset message.
func TestTranscribeSourceRule(t *testing.T) {
	ctx := context.Background()
	req := dservice.TranscriptionRequest{
		Audio:    dservice.Media{MediaType: "audio/mpeg", Data: []byte("clip")},
		Language: "id",
	}
	cloudRoles := Roles{Transcription: Assignment{ProviderID: "or", ModelID: "transcribe"}}
	newApp := func(cloud *sttCloud, off dservice.OfflineTranscriber, roles Roles) *App {
		return New(providers{prov: forCatalog(t)}, func() (Roles, error) { return roles, nil },
			Adapters{Transcription: cloud, OfflineTranscriber: off}, testCredentials{}, nil, nil)
	}

	t.Run("cloud assigned wins over ready offline", func(t *testing.T) {
		cloud, off := &sttCloud{text: "cloud words"}, &offlineSTTFake{text: "offline words", ready: true}
		got, err := newApp(cloud, off, cloudRoles).Transcribe(ctx, req)
		if err != nil || got != "cloud words" || cloud.calls != 1 || off.calls != 0 {
			t.Fatalf("got %q err %v cloud %d offline %d", got, err, cloud.calls, off.calls)
		}
	})

	t.Run("an installed engine that cannot run says why", func(t *testing.T) {
		off := &offlineSTTFake{broken: "missing system libraries: libgomp.so.1"}
		_, err := newApp(&sttCloud{}, off, Roles{}).Transcribe(ctx, req)
		if ae := apperror.As(err); ae == nil || ae.StatusCode() != 409 || !strings.Contains(ae.Error(), "installed but cannot run: missing system libraries: libgomp.so.1") {
			t.Fatalf("err = %v", err)
		}
		if off.calls != 0 {
			t.Fatal("a broken engine was run")
		}
	})
	t.Run("empty role runs the offline engine", func(t *testing.T) {
		cloud, off := &sttCloud{text: "cloud words"}, &offlineSTTFake{text: "offline words", ready: true}
		got, err := newApp(cloud, off, Roles{}).Transcribe(ctx, req)
		if err != nil || got != "offline words" || cloud.calls != 0 || off.calls != 1 {
			t.Fatalf("got %q err %v cloud %d offline %d", got, err, cloud.calls, off.calls)
		}
		if off.req.Audio.MediaType != "audio/mpeg" || string(off.req.Audio.Data) != "clip" || off.req.Language != "id" || off.req.Model != "" {
			t.Fatalf("offline request = %+v", off.req)
		}
	})

	t.Run("cloud failure never falls back", func(t *testing.T) {
		cloud := &sttCloud{err: apperror.New(502, "the provider did not answer", nil)}
		off := &offlineSTTFake{text: "offline words", ready: true}
		if _, err := newApp(cloud, off, cloudRoles).Transcribe(ctx, req); err == nil {
			t.Fatal("expected the cloud error")
		}
		if off.calls != 0 {
			t.Fatalf("offline engine called %d times after a cloud failure", off.calls)
		}
	})

	t.Run("cloud assigned without the adapter stays a cloud error", func(t *testing.T) {
		off := &offlineSTTFake{text: "offline words", ready: true}
		app := New(providers{prov: forCatalog(t)}, func() (Roles, error) { return cloudRoles, nil },
			Adapters{OfflineTranscriber: off}, testCredentials{}, nil, nil)
		if _, err := app.Transcribe(ctx, req); apperror.As(err).StatusCode() != 501 || off.calls != 0 {
			t.Fatalf("err %v, offline calls %d — an assigned cloud role never goes offline", err, off.calls)
		}
	})

	t.Run("nothing set refuses", func(t *testing.T) {
		want := "no speech-to-text is set — pick a model in Settings → Models (a cloud model, or an installed offline Whisper model)"
		app := newApp(&sttCloud{}, nil, Roles{})
		_, err := app.Transcribe(ctx, req)
		if err == nil || err.Error() != want || apperror.As(err).StatusCode() != 409 {
			t.Fatalf("err = %v, want the unset refusal %q", err, want)
		}
		app = newApp(&sttCloud{}, &offlineSTTFake{ready: false}, Roles{})
		_, err = app.Transcribe(ctx, req)
		if err == nil || err.Error() != want {
			t.Fatalf("not-ready offline: err = %v, want %q", err, want)
		}
	})
}
