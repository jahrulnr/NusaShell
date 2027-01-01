package appmedia

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
)

// Description is one media-reading answer and the model identity that produced it.
type Description struct{ Text, Model string }

// RankedDocument is a document's original input index and its rerank score.
type RankedDocument struct {
	Index int
	Score float64
}

// DescribeRequest carries one image, video, or audio payload and the prompt for image/video.
type DescribeRequest struct {
	Input  dservice.Media
	Prompt string
}

func (a *App) forModel(ctx context.Context, providerID, modelID, role string, kind enum.ModelType, pick func(Roles) Assignment) (*aggregate.Provider, entity.Model, error) {
	if (providerID == "") != (modelID == "") {
		return nil, entity.Model{}, apperror.New(400, "provider and model must be set together", nil)
	}
	if providerID != "" {
		return a.resolveExplicit(ctx, providerID, modelID, kind)
	}
	return a.resolve(ctx, role, kind, pick)
}

func modelIdentity(prov *aggregate.Provider, model entity.Model) string {
	return prov.ID() + "/" + model.ID()
}

// EmbedFor embeds texts with the document purpose. Empty IDs use the embedding role;
// explicit IDs load only that model and never read or change the role. Empty or
// missing vectors and a response count mismatch are errors.
func (a *App) EmbedFor(ctx context.Context, providerID, modelID string, texts []string) ([][]float32, string, error) {
	if a.adapters.Embedding == nil {
		return nil, "", apperror.New(501, "embedding is not available in this build", nil)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "embedding", enum.ModelTypeEmbedding, func(r Roles) Assignment { return r.Embedding })
	if err != nil {
		return nil, "", err
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return nil, "", err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return nil, "", err
	}
	rec := a.startCall(ctx, prov, model, enum.CallPurposeEmbedding)
	vectors, err := a.adapters.Embedding.Embed(rec.ctx, prov, bearer.Token, model, texts, dservice.EmbedDocument)
	rec.finish(valueobject.CallUnits{}, err)
	if err != nil {
		return nil, "", err
	}
	if len(vectors) != len(texts) {
		return nil, "", apperror.New(502, fmt.Sprintf("embedding returned %d vectors for %d texts", len(vectors), len(texts)), nil)
	}
	for i, vector := range vectors {
		if len(vector) == 0 {
			return nil, "", apperror.New(502, fmt.Sprintf("embedding returned an empty vector at index %d", i), nil)
		}
	}
	return vectors, modelIdentity(prov, model), nil
}

// RerankFor scores documents with an explicit model or the rerank role when IDs
// are empty. Explicit IDs never read or change the role; memory.rerank is ignored.
// Results are ordered by score descending, then input index ascending.
func (a *App) RerankFor(ctx context.Context, providerID, modelID, query string, documents []string) ([]RankedDocument, string, error) {
	if a.adapters.Rerank == nil {
		return nil, "", apperror.New(501, "reranking is not available in this build", nil)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "rerank", enum.ModelTypeRerank, func(r Roles) Assignment { return r.Rerank })
	if err != nil {
		return nil, "", err
	}
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return nil, "", err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return nil, "", err
	}
	rec := a.startCall(ctx, prov, model, enum.CallPurposeRerank)
	scores, err := a.adapters.Rerank.Rerank(rec.ctx, prov, bearer.Token, model, query, documents)
	rec.finish(valueobject.CallUnits{Searches: 1}, err)
	if err != nil {
		return nil, "", err
	}
	if len(scores) != len(documents) {
		return nil, "", apperror.New(502, fmt.Sprintf("reranking returned %d scores for %d documents", len(scores), len(documents)), nil)
	}
	out := make([]RankedDocument, len(scores))
	for i, score := range scores {
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, "", apperror.New(502, fmt.Sprintf("reranking returned a non-finite score at index %d", i), nil)
		}
		out[i] = RankedDocument{Index: i, Score: score}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].Index < out[j].Index
		}
		return out[i].Score > out[j].Score
	})
	return out, modelIdentity(prov, model), nil
}

// GenerateImageFor generates with the image role when IDs are empty. Explicit IDs
// load only the named model and never read or change the role; saved model options apply.
func (a *App) GenerateImageFor(ctx context.Context, providerID, modelID string, req dservice.ImageRequest) ([]dservice.Media, string, error) {
	if providerID == "" && modelID == "" && a.adapters.Image == nil {
		return nil, "", apperror.New(501, "image generation is not available in this build", nil)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "image", enum.ModelTypeImage, func(r Roles) Assignment { return r.Image })
	if err != nil {
		return nil, "", err
	}
	out, err := a.generateImage(ctx, prov, model, model.MediaOptions(), req)
	return out, modelIdentity(prov, model), err
}

// GenerateVideoFor generates with the video role when IDs are empty. Explicit IDs
// load only the named model and never read or change the role; saved model options apply.
func (a *App) GenerateVideoFor(ctx context.Context, providerID, modelID string, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, string, error) {
	if providerID == "" && modelID == "" && a.adapters.Video == nil {
		return dservice.Media{}, "", apperror.New(501, "video generation is not available in this build", nil)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "video", enum.ModelTypeVideo, func(r Roles) Assignment { return r.Video })
	if err != nil {
		return dservice.Media{}, "", err
	}
	out, err := a.generateVideo(ctx, prov, model, model.MediaOptions(), req, progress)
	return out, modelIdentity(prov, model), err
}

// SpeakFor speaks with the speech role when IDs are empty, following the
// one speech-source rule and reporting exactly "offline" when the local
// voice answers. Explicit IDs load only that model, never read or change
// the role, and never run offline.
func (a *App) SpeakFor(ctx context.Context, providerID, modelID string, req dservice.SpeechRequest) (dservice.Media, string, error) {
	if providerID == "" && modelID == "" {
		return a.speakRole(ctx, req)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "speech", enum.ModelTypeSpeech, func(r Roles) Assignment { return r.Speech })
	if err != nil {
		return dservice.Media{}, "", err
	}
	out, err := a.speak(ctx, prov, model, model.MediaOptions(), req)
	return out, modelIdentity(prov, model), err
}

// GenerateMusicFor generates with the music role when IDs are empty. Explicit IDs
// load only the named model and never read or change the role; saved model options apply.
func (a *App) GenerateMusicFor(ctx context.Context, providerID, modelID string, req dservice.MusicRequest) (dservice.MusicResult, string, error) {
	if providerID == "" && modelID == "" {
		return a.musicRole(ctx, req)
	}
	prov, model, err := a.forModel(ctx, providerID, modelID, "music", enum.ModelTypeMusic, func(r Roles) Assignment { return r.Music })
	if err != nil {
		return dservice.MusicResult{}, "", err
	}
	out, err := a.music(ctx, prov, model, model.MediaOptions(), req)
	return out, modelIdentity(prov, model), err
}

// transcribe runs the shared transcription call after its caller has resolved the model.
// It applies saved defaults only to empty request fields and records the call.
func (a *App) transcribe(ctx context.Context, prov *aggregate.Provider, model entity.Model, req dservice.TranscriptionRequest) (string, error) {
	if a.gate != nil {
		if err := a.gate.Admit(ctx, prov, model); err != nil {
			return "", err
		}
	}
	bearer, err := a.bearer(ctx, prov)
	if err != nil {
		return "", err
	}
	o, err := a.options(ctx, prov, bearer.Token, model, enum.ModelTypeTranscription, model.MediaOptions())
	if err != nil {
		return "", err
	}
	if v, ok := o.Values["language"].(string); ok && req.Language == "" {
		req.Language = v
	}
	if v, ok := o.Values["prompt"].(string); ok && req.Prompt == "" {
		req.Prompt = v
	}
	rec := a.startCall(ctx, prov, model, enum.CallPurposeTranscription)
	out, err := a.adapters.Transcription.Transcribe(rec.ctx, prov, bearer.Token, model, req)
	rec.finish(valueobject.CallUnits{Seconds: media.Seconds(req.Audio.Data)}, err)
	return out, err
}

// speakRole runs the speech role under the one speech-source rule: the
// assigned cloud model, else the installed offline voice, else the unset
// refusal. It names the source that answered — the bound model for
// cloud, or exactly "offline" for the local voice — and a cloud failure
// is the answer, naming the model, never a fall-through to offline.
func (a *App) speakRole(ctx context.Context, req dservice.SpeechRequest) (dservice.Media, string, error) {
	roles, err := a.roles()
	if err != nil {
		return dservice.Media{}, "", apperror.New(500, "could not read the model settings", err)
	}
	cloudAssigned := roles.Speech.ProviderID != "" && roles.Speech.ModelID != ""
	offlineReady, offlineBroken := false, ""
	if a.adapters.Offline != nil {
		offlineReady, offlineBroken = a.adapters.Offline.SpeakReady()
	}
	switch dservice.ResolveSpeechSource(cloudAssigned, offlineReady) {
	case dservice.SpeechSourceCloud:
		if a.adapters.Speech == nil {
			return dservice.Media{}, "", apperror.New(501, "speech is not available in this build", nil)
		}
		identity := roles.Speech.ProviderID + "/" + roles.Speech.ModelID
		prov, model, err := a.resolveAssignment(ctx, "speech", enum.ModelTypeSpeech, roles.Speech)
		if err != nil {
			return dservice.Media{}, "", cloudModelError(err, identity)
		}
		out, err := a.speak(ctx, prov, model, model.MediaOptions(), req)
		if err != nil {
			return dservice.Media{}, "", cloudModelError(err, modelIdentity(prov, model))
		}
		return out, modelIdentity(prov, model), nil
	case dservice.SpeechSourceOffline:
		out, err := a.speakOffline(ctx, req)
		if err != nil {
			return dservice.Media{}, "", err
		}
		return out, "offline", nil
	default:
		if offlineBroken != "" {
			return dservice.Media{}, "", apperror.New(409, "the offline voice is installed but cannot run: "+offlineBroken+" — repair it in Settings → Models, or pick a cloud model there", nil)
		}
		if a.adapters.Speech == nil {
			return dservice.Media{}, "", apperror.New(501, "speech is not available in this build", nil)
		}
		return dservice.Media{}, "", apperror.New(409, "no text-to-speech is set — pick a model in Settings → Models (a cloud model, or an installed offline voice)", nil)
	}
}

// cloudModelError keeps a cloud speech failure's status and message and
// adds the model identity when the message does not already name it, so
// the error says which model failed.
func cloudModelError(err error, identity string) error {
	appErr := apperror.As(err)
	if strings.Contains(appErr.Error(), identity) {
		return err
	}
	return apperror.New(appErr.StatusCode(), identity+": "+appErr.Error(), err)
}

// musicRole runs the configured music role once and returns its model identity.
func (a *App) musicRole(ctx context.Context, req dservice.MusicRequest) (dservice.MusicResult, string, error) {
	if a.adapters.Music == nil {
		return dservice.MusicResult{}, "", apperror.New(501, "music generation is not available in this build", nil)
	}
	roles, err := a.roles()
	if err != nil {
		return dservice.MusicResult{}, "", apperror.New(500, "could not read the model settings", err)
	}
	if roles.Music.ProviderID == "" || roles.Music.ModelID == "" {
		return dservice.MusicResult{}, "", apperror.New(409, "Music generation is off. Set the Music model in Settings → Models.", nil)
	}
	prov, model, err := a.resolveAssignment(ctx, "music", enum.ModelTypeMusic, roles.Music)
	if err != nil {
		return dservice.MusicResult{}, "", err
	}
	out, err := a.music(ctx, prov, model, model.MediaOptions(), req)
	return out, modelIdentity(prov, model), err
}

// Describe reads image/video with the vision role and audio with the transcription
// role when IDs are empty. Explicit IDs use only the named model and never read or
// change the role. Cloud sends require reading consent; audio rejects a prompt.
func (a *App) Describe(ctx context.Context, providerID, modelID string, req DescribeRequest) (Description, error) {
	kind := modality(req.Input.MediaType)
	switch kind {
	case enum.ModalityImage, enum.ModalityVideo:
		if req.Prompt == "" {
			return Description{}, apperror.New(400, "image and video descriptions require a prompt", nil)
		}
		if a.adapters.Description == nil {
			return Description{}, apperror.New(501, "media description is not available in this build", nil)
		}
		prov, model, err := a.forModel(ctx, providerID, modelID, "vision", enum.ModelTypeText, func(r Roles) Assignment { return r.Vision })
		if err != nil {
			return Description{}, err
		}
		if kind == enum.ModalityImage && !model.AcceptsInput(enum.ModalityImage) {
			return Description{}, apperror.New(409, fmt.Sprintf("the vision model %s on %s does not accept image input", model.ID(), prov.ID()), nil)
		}
		if kind == enum.ModalityVideo && !model.AcceptsInput(enum.ModalityVideo) {
			return Description{}, apperror.New(409, fmt.Sprintf("the vision model %s on %s does not accept video input", model.ID(), prov.ID()), nil)
		}
		roles, err := a.roles()
		if err != nil {
			return Description{}, apperror.New(500, "could not read the model settings", err)
		}
		if !roles.ReadingConsent {
			return Description{}, apperror.New(409, fmt.Sprintf("sending files to %s / %s is off — turn on media.reading_consent in Settings → Models", prov.ID(), model.ID()), nil)
		}
		if a.gate != nil {
			if err := a.gate.Admit(ctx, prov, model); err != nil {
				return Description{}, err
			}
		}
		bearer, err := a.bearer(ctx, prov)
		if err != nil {
			return Description{}, err
		}
		text, err := a.adapters.Description.Describe(ctx, prov, bearer.Token, bearer.AccountID, model, req.Input, req.Prompt)
		return Description{Text: text, Model: modelIdentity(prov, model)}, err
	case enum.ModalityAudio:
		if req.Prompt != "" {
			return Description{}, apperror.New(400, "audio is transcribed; --prompt does not apply", nil)
		}
		if a.adapters.Transcription == nil {
			return Description{}, apperror.New(501, "transcription is not available in this build", nil)
		}
		prov, model, err := a.forModel(ctx, providerID, modelID, "speech-to-text", enum.ModelTypeTranscription, func(r Roles) Assignment { return r.Transcription })
		if err != nil {
			return Description{}, err
		}
		roles, err := a.roles()
		if err != nil {
			return Description{}, apperror.New(500, "could not read the model settings", err)
		}
		if !roles.ReadingConsent {
			return Description{}, apperror.New(409, fmt.Sprintf("sending files to %s / %s is off — turn on media.reading_consent in Settings → Models", prov.ID(), model.ID()), nil)
		}
		text, err := a.transcribe(ctx, prov, model, dservice.TranscriptionRequest{Audio: req.Input})
		return Description{Text: text, Model: modelIdentity(prov, model)}, err
	default:
		return Description{}, apperror.New(400, fmt.Sprintf("unsupported media type %q", req.Input.MediaType), nil)
	}
}
