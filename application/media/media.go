// Package appmedia runs media requests — images, speech, transcripts,
// video, music — on the models the owner assigned to each media role in
// Settings → Models. It implements dservice.MediaModels for the tools.
package appmedia

import (
	"context"
	"fmt"
	"net/http"
	"slices"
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

// Assignment names the provider and model a role uses; empty is off.
type Assignment struct {
	ProviderID string
	ModelID    string
}

// Roles is the owner's media assignment at one moment.
type Roles struct {
	Embedding      Assignment
	Image          Assignment
	Video          Assignment
	Speech         Assignment
	Transcription  Assignment
	Vision         Assignment
	ReadingConsent bool
	Music          Assignment
	// Rerank orders memory recall. RerankEnabled is the owner's memory.rerank
	// switch: a set role runs nothing while the switch is off.
	Rerank        Assignment
	RerankEnabled bool
}

// OfflineSpeaker is the installed offline voice the speech role runs
// when it assigns no cloud model; *Offline satisfies it. SpeakReady
// reports whether the voice can serve now, so the source rule picks it
// without a trial call.
type OfflineSpeaker interface {
	SpeakOffline(ctx context.Context, req dservice.SpeechRequest) (dservice.Media, error)
	SpeakReady() bool
}

// Adapters are the generation families; a nil one means the build
// cannot do that job.
type Adapters struct {
	Description   dservice.DescriptionModelService
	Embedding     dservice.EmbeddingModelService
	Rerank        dservice.RerankModelService
	Image         dservice.ImageModelService
	Speech        dservice.SpeechModelService
	Transcription dservice.TranscriptionModelService
	Video         dservice.VideoModelService
	Music         dservice.MusicService
	// Offline is the installed piper voice — Speak's source when the
	// speech role assigns no cloud model. Nil means no offline voice.
	Offline OfflineSpeaker
	// OfflineTranscriber is the installed whisper engine — Transcribe's
	// source when the transcription role assigns no cloud model. Nil
	// means no offline transcription.
	OfflineTranscriber dservice.OfflineTranscriber
	// Options reports what generation options an image or video model
	// takes; nil means none can be checked, so none are ever sent.
	Options dservice.MediaCapabilityService
}

type App struct {
	providers   drepo.Provider
	roles       func() (Roles, error)
	adapters    Adapters
	credentials appprovider.CredentialResolver
	// calls is the telemetry store each generation call records its
	// model_calls row into; nil records nothing.
	calls drepo.ModelCalls
	// gate is the local-models-only admission check run before credentials
	// resolve; nil admits — composition always wires it.
	gate LocalGate
}

// LocalGate is the narrow admission check a media call runs before it
// resolves credentials: the content-carrying generation paths admit the
// (provider, model) pair first so a refused call never reaches the
// provider, token refresh included. Capability reads carry no content and
// do not ask.
type LocalGate interface {
	Admit(ctx context.Context, prov *aggregate.Provider, model entity.Model) error
}

// New builds the use case. roles is read on every request, so a change
// in Settings applies at once. credentials resolves the bearer material
// each provider call sends. calls is the model_calls recorder — nil
// keeps generation unrecorded.
func New(providers drepo.Provider, roles func() (Roles, error), adapters Adapters, credentials appprovider.CredentialResolver, calls drepo.ModelCalls, gate LocalGate) *App {
	return &App{providers: providers, roles: roles, adapters: adapters, credentials: credentials, calls: calls, gate: gate}
}

// bearer resolves the credential material one provider call sends — the
// api key, or a refreshed account sign-in through the credential seam.
func (a *App) bearer(ctx context.Context, prov *aggregate.Provider) (appprovider.Bearer, error) {
	return a.credentials.CredentialFor(ctx, prov, "")
}

var _ dservice.MediaModels = (*App)(nil)

// Identity names the model the transcription role points at, "provider/model"
// — the identity a caller keys its transcript cache by, so switching models is
// a miss rather than a stale transcript from the previous reader. Empty when
// the role is off; the settings read's error when it cannot be read.
func (a *App) Identity(_ context.Context) (string, error) {
	roles, err := a.roles()
	if err != nil {
		return "", err
	}
	if roles.Transcription.ProviderID == "" || roles.Transcription.ModelID == "" {
		return "", nil
	}
	return roles.Transcription.ProviderID + "/" + roles.Transcription.ModelID, nil
}

func (a *App) GenerateImage(ctx context.Context, req dservice.ImageRequest) ([]dservice.Media, error) {
	if a.adapters.Image == nil {
		return nil, apperror.New(501, "image generation is not available in this build", nil)
	}
	prov, model, err := a.resolve(ctx, "image", enum.ModelTypeImage, func(r Roles) Assignment { return r.Image })
	if err != nil {
		return nil, err
	}
	return a.generateImage(ctx, prov, model, model.MediaOptions(), req)
}

// GenerateImageWith runs one image request on an explicitly bound model —
// a studio room's binding. The room's options replace the model's saved
// options for this request; empty options send none. The call-owned fields
// and references are revalidated against the model's reported studio
// capabilities before the paid call.
func (a *App) GenerateImageWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.ImageRequest) ([]dservice.Media, error) {
	prov, model, err := a.resolveExplicit(ctx, providerID, modelID, enum.ModelTypeImage)
	if err != nil {
		return nil, err
	}
	params, err := valueobject.NewStudioParams(req.AspectRatio, req.Size, "", req.Count, 0, nil)
	if err != nil {
		return nil, apperror.New(400, "invalid studio parameters", err)
	}
	if err := a.studioCheck(ctx, providerID, modelID, enum.ModelTypeImage, opts, params,
		map[string]int{"image": len(req.References)}); err != nil {
		return nil, err
	}
	return a.generateImage(ctx, prov, model, opts, req)
}

func (a *App) generateImage(ctx context.Context, prov *aggregate.Provider, model entity.Model, saved valueobject.MediaOptions, req dservice.ImageRequest) ([]dservice.Media, error) {
	if a.adapters.Image == nil {
		return nil, apperror.New(501, "image generation is not available in this build", nil)
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return nil, err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return nil, err
	}
	if len(req.References) > 0 && !model.AcceptsInput(enum.ModalityImage) {
		return nil, apperror.New(400, fmt.Sprintf("the image model %s makes images from text only; it takes no reference images", model.ID()), nil)
	}
	if req.Options, err = a.options(ctx, prov, bearer.Token, model, enum.ModelTypeImage, saved); err != nil {
		return nil, err
	}
	if req.Size != "" {
		// A size the call asks for is authoritative; OpenRouter rejects
		// some size and resolution pairs.
		delete(req.Options.Values, "resolution")
	}
	started := time.Now()
	out, err := a.adapters.Image.GenerateImage(ctx, prov, bearer.Token, bearer.AccountID, model, req)
	a.recordCall(ctx, prov, model, enum.CallPurposeImage, len(out), started, err)
	return out, err
}

func (a *App) Speak(ctx context.Context, req dservice.SpeechRequest) (dservice.Media, error) {
	out, _, err := a.speakRole(ctx, req)
	return out, err
}

// SpeakWith runs one speech request on an explicitly bound model.
func (a *App) SpeakWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.SpeechRequest) (dservice.Media, error) {
	prov, model, err := a.resolveExplicit(ctx, providerID, modelID, enum.ModelTypeSpeech)
	if err != nil {
		return dservice.Media{}, err
	}
	return a.speak(ctx, prov, model, opts, req)
}

func (a *App) speak(ctx context.Context, prov *aggregate.Provider, model entity.Model, saved valueobject.MediaOptions, req dservice.SpeechRequest) (dservice.Media, error) {
	if a.adapters.Speech == nil {
		return dservice.Media{}, apperror.New(501, "speech is not available in this build", nil)
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return dservice.Media{}, err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return dservice.Media{}, err
	}
	// The owner's saved defaults fill what the caller left empty; a
	// caller's own voice, delivery, or speed wins.
	o, err := a.options(ctx, prov, bearer.Token, model, enum.ModelTypeSpeech, saved)
	if err != nil {
		return dservice.Media{}, err
	}
	if v, ok := o.Values["voice"].(string); ok && req.Voice == "" {
		req.Voice = v
	}
	if v, ok := o.Values["instructions"].(string); ok && req.Instructions == "" {
		req.Instructions = v
	}
	if v, ok := o.Values["speed"].(float64); ok && req.Speed == nil {
		req.Speed = &v
	}
	started := time.Now()
	out, err := a.adapters.Speech.Speak(ctx, prov, bearer.Token, model, req)
	a.recordCall(ctx, prov, model, enum.CallPurposeSpeech, 1, started, err)
	return out, err
}

// Transcribe runs the transcription role under the one speech-source
// rule: the assigned cloud model, else the installed offline engine,
// else the unset refusal. A cloud failure is the answer — it never
// falls through to offline.
func (a *App) Transcribe(ctx context.Context, req dservice.TranscriptionRequest) (string, error) {
	roles, err := a.roles()
	if err != nil {
		return "", apperror.New(500, "could not read the model settings", err)
	}
	cloudAssigned := roles.Transcription.ProviderID != "" && roles.Transcription.ModelID != ""
	offlineReady := a.adapters.OfflineTranscriber != nil && a.adapters.OfflineTranscriber.Available()
	switch dservice.ResolveSpeechSource(cloudAssigned, offlineReady) {
	case dservice.SpeechSourceCloud:
		if a.adapters.Transcription == nil {
			return "", apperror.New(501, "transcription is not available in this build", nil)
		}
		prov, model, err := a.resolveAssignment(ctx, "speech-to-text", enum.ModelTypeTranscription, roles.Transcription)
		if err != nil {
			return "", err
		}
		return a.transcribe(ctx, prov, model, req)
	case dservice.SpeechSourceOffline:
		return a.adapters.OfflineTranscriber.Transcribe(ctx, dservice.OfflineTranscriptionRequest{
			Audio: req.Audio, Language: req.Language, Model: "",
		})
	default:
		if a.adapters.Transcription == nil {
			return "", apperror.New(501, "transcription is not available in this build", nil)
		}
		return "", apperror.New(409, "no speech-to-text is set — pick a model in Settings → Models (a cloud model, or an installed offline Whisper model)", nil)
	}
}

func (a *App) GenerateVideo(ctx context.Context, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	if a.adapters.Video == nil {
		return dservice.Media{}, apperror.New(501, "video generation is not available in this build", nil)
	}
	prov, model, err := a.resolve(ctx, "video", enum.ModelTypeVideo, func(r Roles) Assignment { return r.Video })
	if err != nil {
		return dservice.Media{}, err
	}
	return a.generateVideo(ctx, prov, model, model.MediaOptions(), req, progress)
}

// GenerateVideoWith runs one video request on an explicitly bound model.
// References carry audio only — image frames ride FirstFrame and
// LastFrame — and the call-owned fields face the same studio capability
// check the image path does.
func (a *App) GenerateVideoWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	prov, model, err := a.resolveExplicit(ctx, providerID, modelID, enum.ModelTypeVideo)
	if err != nil {
		return dservice.Media{}, err
	}
	params, err := valueobject.NewStudioParams(req.AspectRatio, "", req.Resolution, 0, req.Duration, req.GenerateAudio)
	if err != nil {
		return dservice.Media{}, apperror.New(400, "invalid studio parameters", err)
	}
	audio := 0
	for _, m := range req.References {
		if modality(m.MediaType) != enum.ModalityAudio {
			return dservice.Media{}, apperror.New(400, "studio video references must be audio", nil)
		}
		audio++
	}
	references := map[string]int{"audio": audio}
	if req.FirstFrame != nil {
		references["firstFrame"] = 1
	}
	if req.LastFrame != nil {
		references["lastFrame"] = 1
	}
	if err := a.studioCheck(ctx, providerID, modelID, enum.ModelTypeVideo, opts, params, references); err != nil {
		return dservice.Media{}, err
	}
	return a.generateVideo(ctx, prov, model, opts, req, progress)
}

func (a *App) generateVideo(ctx context.Context, prov *aggregate.Provider, model entity.Model, saved valueobject.MediaOptions, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	if a.adapters.Video == nil {
		return dservice.Media{}, apperror.New(501, "video generation is not available in this build", nil)
	}
	inputs := append([]dservice.Media{}, req.References...)
	for _, f := range []*dservice.Media{req.FirstFrame, req.LastFrame} {
		if f != nil {
			inputs = append(inputs, *f)
		}
	}
	for _, m := range inputs {
		mod := modality(m.MediaType)
		if !model.AcceptsInput(mod) {
			return dservice.Media{}, apperror.New(400, fmt.Sprintf("the video model %s takes no %s input", model.ID(), mod), nil)
		}
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return dservice.Media{}, err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return dservice.Media{}, err
	}
	if req.Options, err = a.options(ctx, prov, bearer.Token, model, enum.ModelTypeVideo, saved); err != nil {
		return dservice.Media{}, err
	}
	started := time.Now()
	out, err := a.adapters.Video.GenerateVideo(ctx, prov, bearer.Token, model, req, progress)
	a.recordCall(ctx, prov, model, enum.CallPurposeVideo, 1, started, err)
	return out, err
}

func (a *App) GenerateMusic(ctx context.Context, req dservice.MusicRequest) (dservice.MusicResult, error) {
	out, _, err := a.musicRole(ctx, req)
	return out, err
}

// GenerateMusicWith runs one music request on an explicitly bound model —
// a studio room's binding. Music takes no call-owned parameters; a
// reference image is the only capability-checked input.
func (a *App) GenerateMusicWith(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions, req dservice.MusicRequest) (dservice.MusicResult, error) {
	prov, model, err := a.resolveExplicit(ctx, providerID, modelID, enum.ModelTypeMusic)
	if err != nil {
		return dservice.MusicResult{}, err
	}
	references := map[string]int{}
	if len(req.ReferenceImage) > 0 {
		references["image"] = 1
	}
	if err := a.studioCheck(ctx, providerID, modelID, enum.ModelTypeMusic, opts, valueobject.StudioParams{}, references); err != nil {
		return dservice.MusicResult{}, err
	}
	return a.music(ctx, prov, model, opts, req)
}

func (a *App) music(ctx context.Context, prov *aggregate.Provider, model entity.Model, saved valueobject.MediaOptions, req dservice.MusicRequest) (dservice.MusicResult, error) {
	if a.adapters.Music == nil {
		return dservice.MusicResult{}, apperror.New(501, "music generation is not available in this build", nil)
	}
	if len(req.ReferenceImage) > 0 && !model.AcceptsInput(enum.ModalityImage) {
		return dservice.MusicResult{}, apperror.New(400, fmt.Sprintf("the music model %s takes no reference images", model.ID()), nil)
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return dservice.MusicResult{}, err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return dservice.MusicResult{}, err
	}
	// The owner's saved duration fills only a call that left it empty.
	o, err := a.options(ctx, prov, bearer.Token, model, enum.ModelTypeMusic, saved)
	if err != nil {
		return dservice.MusicResult{}, err
	}
	if v, ok := o.Values["duration"].(float64); ok && req.DurationSeconds == 0 {
		req.DurationSeconds = int(v)
	}
	started := time.Now()
	out, err := a.adapters.Music.Generate(ctx, prov, bearer.Token, model, req)
	a.recordCall(ctx, prov, model, enum.CallPurposeMusic, 1, started, err)
	return out, err
}

// recordCall writes the generation call's model_calls row — one per
// adapter call, on success and on failure alike. purpose is the media
// kind; token counters stay zero because media bills per item, not per
// token. Cost is the catalog's declared per-request rate times the items
// generated, and only where the provider's plan allows a rate-card cost —
// a ChatGPT-plan call records nil like a card without a request rate
// (unknown, not free). Providers report no cost on media responses, and
// a failed call always records nil. Diagnostics never break a generation:
// a nil store or receiver is a no-op, a Record error is swallowed, and
// the insert rides WithoutCancel so a canceled turn still records.
func (a *App) recordCall(ctx context.Context, prov *aggregate.Provider, model entity.Model, purpose enum.CallPurpose, items int, started time.Time, callErr error) {
	if a.calls == nil {
		return
	}
	call := valueobject.ModelCall{
		At:             started,
		ConversationID: dservice.ConversationID(ctx),
		Runtime:        enum.RuntimeHarness,
		RuntimeID:      prov.ID(),
		Model:          model.ID(),
		Service:        prov.ServiceKind(),
		Purpose:        purpose,
		StatusCode:     http.StatusOK,
		DurationMS:     time.Since(started).Milliseconds(),
	}
	if callErr == nil {
		if rate := model.Pricing().RequestRate(); prov.AllowsModelRateCost() && rate != nil && items > 0 {
			cost := *rate * float64(items)
			call.CostUSD = &cost
		}
	} else {
		appErr := apperror.As(callErr)
		call.Failed = true
		call.StatusCode = appErr.StatusCode()
		call.ErrorKind = apperror.TelemetryKind(callErr)
		call.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	_ = a.calls.Record(context.WithoutCancel(ctx), call)
}

// Roster answers each media role as a request would find it now: the
// model it runs, or the reason a request would fail. An image or video
// model also answers the options its provider reports it takes; a failed
// read of those is the role's note, never the roster's error.
func (a *App) Roster(ctx context.Context) ([]dservice.MediaRole, error) {
	roles, err := a.roles()
	if err != nil {
		return nil, apperror.New(500, "could not read the model settings", err)
	}
	specs := []struct {
		kind    enum.ModelType
		name    string
		as      Assignment
		adapter bool
	}{
		{enum.ModelTypeImage, "image", roles.Image, a.adapters.Image != nil},
		{enum.ModelTypeVideo, "video", roles.Video, a.adapters.Video != nil},
		{enum.ModelTypeSpeech, "speech", roles.Speech, a.adapters.Speech != nil},
		{enum.ModelTypeTranscription, "speech-to-text", roles.Transcription, a.adapters.Transcription != nil},
		{enum.ModelTypeMusic, "music", roles.Music, a.adapters.Music != nil},
	}
	out := make([]dservice.MediaRole, 0, len(specs))
	for _, s := range specs {
		r := dservice.MediaRole{Role: s.kind, ProviderID: s.as.ProviderID, ModelID: s.as.ModelID}
		if !s.adapter {
			r.Problem = s.name + " is not available in this build"
			out = append(out, r)
			continue
		}
		prov, model, err := a.resolve(ctx, s.name, s.kind, func(Roles) Assignment { return s.as })
		if err != nil {
			r.Problem = apperror.As(err).Error()
			out = append(out, r)
			continue
		}
		r.Name, r.Inputs, r.Defaults = model.Name(), model.InputModalities(), model.MediaOptions()
		bearer, err := a.bearer(ctx, prov)
		if err != nil {
			// The credential cannot be used — the role is unavailable,
			// not merely missing its option read.
			r.Problem = apperror.As(err).Error()
		} else if a.adapters.Options == nil {
			r.CapabilitiesProblem = "generation options cannot be read in this build"
		} else if caps, err := a.adapters.Options.MediaCapabilities(ctx, prov, bearer.Token, model, s.kind, false); err != nil {
			r.CapabilitiesProblem = apperror.As(err).Error()
		} else {
			r.Capabilities = &caps
		}
		out = append(out, r)
	}
	return out, nil
}

// options checks the model's saved generation options against what its
// provider reports now and answers what this request sends. It runs
// before any paid call and fails closed: an option that cannot be
// checked, or that the endpoint no longer takes, stops the request
// rather than being dropped. A model with no options reads nothing.
func (a *App) options(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, media enum.ModelType, saved valueobject.MediaOptions) (valueobject.MediaRequestOptions, error) {
	if saved.IsZero() {
		return valueobject.MediaRequestOptions{}, nil
	}
	if a.adapters.Options == nil {
		return valueobject.MediaRequestOptions{}, apperror.New(501, "generation options cannot be checked in this build, so the request was not sent", nil)
	}
	caps, err := a.adapters.Options.MediaCapabilities(ctx, prov, key, model, media, false)
	if err != nil {
		return valueobject.MediaRequestOptions{}, apperror.New(apperror.As(err).StatusCode(),
			fmt.Sprintf("the %s model %s has generation options set, and they could not be checked, so nothing was sent: %s", media, model.ID(), apperror.As(err).Error()), err)
	}
	out, err := caps.Apply(saved)
	if err != nil {
		return valueobject.MediaRequestOptions{}, apperror.New(409,
			fmt.Sprintf("the %s model %s has saved options that cannot be sent — fix them in Settings → Models → %s: %v", media, model.ID(), modelsTab(media), err), nil)
	}
	return out, nil
}

// studioCheck enforces the bound model's reported studio capabilities on
// an explicitly bound media call — a studio room's request. A request
// asking only for defaults reads nothing and generates as before; any set
// field or reference count is revalidated against fresh evidence before
// the paid call, so a capability that changed since the picker read it
// refuses rather than guesses.
func (a *App) studioCheck(ctx context.Context, providerID, modelID string, kind enum.ModelType, opts valueobject.MediaOptions, params valueobject.StudioParams, references map[string]int) error {
	asked := !params.IsZero()
	for _, n := range references {
		asked = asked || n != 0
	}
	if !asked {
		return nil
	}
	media, caps, err := a.Capabilities(ctx, providerID, modelID, false)
	if err != nil {
		return err
	}
	if media != kind {
		return apperror.New(400, "studio model type does not match the requested media", nil)
	}
	if err := caps.StudioForEndpoint(opts.Endpoint()).Validate(params, references); err != nil {
		return apperror.New(400, "studio capabilities do not permit this request: "+err.Error(), err)
	}
	return nil
}

// modelsTab names the Settings → Models tab a media role sits on.
func modelsTab(media enum.ModelType) string {
	switch media {
	case enum.ModelTypeVideo:
		return "Video"
	case enum.ModelTypeSpeech, enum.ModelTypeTranscription, enum.ModelTypeMusic:
		return "Audio"
	}
	return "Image"
}

// Capabilities reports the options a provider's media model takes — an
// image or video model's generation options, a speech or speech-to-text
// model's defaults — for the Settings editor. refresh skips the cached
// read. It answers which media the model makes alongside.
func (a *App) Capabilities(ctx context.Context, providerID, modelID string, refresh bool) (enum.ModelType, valueobject.MediaCapabilities, error) {
	if a.adapters.Options == nil {
		return "", valueobject.MediaCapabilities{}, apperror.New(501, "generation options are not available in this build", nil)
	}
	prov, err := a.providers.Load(ctx, providerID)
	if err != nil {
		return "", valueobject.MediaCapabilities{}, err
	}
	model, ok := prov.Model(modelID)
	if !ok {
		return "", valueobject.MediaCapabilities{}, apperror.New(404, fmt.Sprintf("provider %s has no model %s", providerID, modelID), nil)
	}
	// The declared type decides; an undeclared one falls back to the
	// declared output — never to "anything", which ServesType answers
	// for a model that declares nothing.
	var media enum.ModelType
	switch t := model.ModelType(); {
	case t == enum.ModelTypeTextSpeech:
		// A chat model that also serves the speech wire: its media
		// surface is speech's.
		media = enum.ModelTypeSpeech
	case t == enum.ModelTypeImage, t == enum.ModelTypeVideo, t == enum.ModelTypeSpeech, t == enum.ModelTypeTranscription, t == enum.ModelTypeMusic:
		media = t
	case t == "" && slices.Contains(model.OutputModalities(), enum.ModalityImage):
		media = enum.ModelTypeImage
	case t == "" && slices.Contains(model.OutputModalities(), enum.ModalityVideo):
		media = enum.ModelTypeVideo
	default:
		return "", valueobject.MediaCapabilities{}, apperror.New(400, fmt.Sprintf("%s is not an image, video, speech, speech-to-text, or music model; only those take saved options", modelID), nil)
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return "", valueobject.MediaCapabilities{}, err
	}
	caps, err := a.adapters.Options.MediaCapabilities(ctx, prov, bearer.Token, model, media, refresh)
	return media, caps, err
}

// Embed turns texts into vectors on the embedding role's model. model
// names that model ("provider/model") so vectors made by another can be
// told apart. With no embedding model set it answers nothing and no
// error: callers without vectors fall back to text search.
func (a *App) Embed(ctx context.Context, texts []string, purpose dservice.EmbedPurpose) (vectors [][]float32, model string, err error) {
	prov, m, err := a.resolveEmbedding(ctx)
	if err != nil {
		return nil, "", err
	}
	if prov == nil {
		return nil, "", nil
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, m); err != nil {
			return nil, "", err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return nil, "", err
	}
	vectors, err = a.adapters.Embedding.Embed(ctx, prov, bearer.Token, m, texts, purpose)
	if err != nil {
		return nil, "", err
	}
	return vectors, modelIdentity(prov, m), nil
}

// EmbeddingModel names the model the embedding role resolves to,
// "provider/model" — "" when this build has no embedding adapter or the
// role is unset, an error when a set role cannot be resolved. It shares
// Embed's role read and catalog/type validation but never checks
// admission, refreshes bearer credentials, or calls the provider:
// callers key stored vectors by the answer without paying for an embed.
func (a *App) EmbeddingModel(ctx context.Context) (string, error) {
	prov, model, err := a.resolveEmbedding(ctx)
	if err != nil || prov == nil {
		return "", err
	}
	return modelIdentity(prov, model), nil
}

// resolveEmbedding reads the embedding role once and loads what it
// names. A nil provider with no error means embedding is off — no
// adapter in this build or no assignment — and callers treat that as
// "nothing to embed on", not a failure.
func (a *App) resolveEmbedding(ctx context.Context) (*aggregate.Provider, entity.Model, error) {
	roles, err := a.roles()
	if err != nil {
		return nil, entity.Model{}, apperror.New(500, "could not read the model settings", err)
	}
	if a.adapters.Embedding == nil || roles.Embedding.ProviderID == "" || roles.Embedding.ModelID == "" {
		return nil, entity.Model{}, nil
	}
	return a.resolveAssignment(ctx, "embedding", enum.ModelTypeEmbedding, roles.Embedding)
}

// Rerank scores documents against query on the rerank role's model, one
// score per document in input order. It answers nil scores and no error when
// reranking is off — the memory switch is off, no model is set, or this
// build has no adapter — so nothing is sent and the caller keeps its order.
// The roles are read once: the switch and the assignment are checked and
// resolved from the same read.
func (a *App) Rerank(ctx context.Context, query string, documents []string) ([]float64, error) {
	roles, err := a.roles()
	if err != nil {
		return nil, apperror.New(500, "could not read the model settings", err)
	}
	if a.adapters.Rerank == nil || !roles.RerankEnabled || roles.Rerank.ProviderID == "" || roles.Rerank.ModelID == "" {
		return nil, nil
	}
	prov, m, err := a.resolveAssignment(ctx, "rerank", enum.ModelTypeRerank, roles.Rerank)
	if err != nil {
		return nil, err
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, m); err != nil {
			return nil, err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return nil, err
	}
	return a.adapters.Rerank.Rerank(ctx, prov, bearer.Token, m, query, documents)
}

// resolve reads the role's assignment and loads what it names: the
// provider with its credentials, and the catalog entry, which must be a
// model of the role's type (entity.Model.ServesType decides).
func (a *App) resolve(ctx context.Context, role string, kind enum.ModelType, pick func(Roles) Assignment) (*aggregate.Provider, entity.Model, error) {
	roles, err := a.roles()
	if err != nil {
		return nil, entity.Model{}, apperror.New(500, "could not read the model settings", err)
	}
	return a.resolveAssignment(ctx, role, kind, pick(roles))
}

// resolveAssignment loads what one assignment names, under the same rules
// for every role: the provider with its credentials, and the catalog entry,
// which must be a model of the role's type.
func (a *App) resolveAssignment(ctx context.Context, role string, kind enum.ModelType, as Assignment) (*aggregate.Provider, entity.Model, error) {
	if as.ProviderID == "" || as.ModelID == "" {
		return nil, entity.Model{}, apperror.New(409, fmt.Sprintf("no %s model is set — the owner chooses one in Settings → Models", role), nil)
	}
	prov, err := a.providers.Load(ctx, as.ProviderID)
	if err != nil {
		return nil, entity.Model{}, err
	}
	model, ok := prov.Model(as.ModelID)
	if !ok {
		return nil, entity.Model{}, apperror.New(404, fmt.Sprintf("the %s model %s is no longer in provider %s's catalog — choose another in Settings → Models", role, as.ModelID, as.ProviderID), nil)
	}
	if !model.ServesType(kind) {
		return nil, entity.Model{}, apperror.New(400, fmt.Sprintf("the %s role names %s, which is not a %s model — choose another in Settings → Models", role, as.ModelID, kind), nil)
	}
	return prov, model, nil
}

// resolveExplicit loads an explicitly named provider and catalog model. There
// is no role fallback: the binding is the whole route, and it must serve the
// requested media kind.
func (a *App) resolveExplicit(ctx context.Context, providerID, modelID string, kind enum.ModelType) (*aggregate.Provider, entity.Model, error) {
	if providerID == "" || modelID == "" {
		return nil, entity.Model{}, apperror.New(409, fmt.Sprintf("the studio room has no %s model bound", kind), nil)
	}
	prov, err := a.providers.Load(ctx, providerID)
	if err != nil {
		return nil, entity.Model{}, err
	}
	model, ok := prov.Model(modelID)
	if !ok {
		return nil, entity.Model{}, apperror.New(404, fmt.Sprintf("the model %s is no longer in provider %s's catalog", modelID, providerID), nil)
	}
	if !model.ServesType(kind) {
		article := "a"
		kindName := string(kind)
		if len(kindName) > 0 && (kindName[0] == 'a' || kindName[0] == 'e' || kindName[0] == 'i' || kindName[0] == 'o' || kindName[0] == 'u') {
			article = "an"
		}
		return nil, entity.Model{}, apperror.New(400, fmt.Sprintf("%s on %s is not %s %s model", modelID, providerID, article, kind), nil)
	}
	return prov, model, nil
}

// modality names an input's kind by the same rule attachments use.
func modality(mediaType string) enum.Modality {
	a, err := valueobject.NewAttachment("data:", mediaType)
	if err != nil {
		return enum.ModalityFile
	}
	return a.Modality()
}
