package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Media is one payload crossing a media-model port: the bytes and their
// MIME type. Ports carry bytes because generation endpoints answer with
// them; persistence turns a payload into a stored attachment reference.
type Media struct {
	MediaType string
	Data      []byte
	Name      string // optional attachment display name for model input
}

// ImageRequest asks for images from a prompt. References turn
// text-to-image into image-to-image: the model edits or draws from them.
type ImageRequest struct {
	Prompt      string
	References  []Media
	AspectRatio string // "16:9", "1:1", …; "" = the provider's default
	Size        string // "1024x1024" or a provider tier such as "2K"; "" = default
	Count       int    // images wanted; 0 means one
	// Options are the model's checked generation defaults, set by the
	// application — never by the caller asking for the image.
	Options valueobject.MediaRequestOptions
}

// SpeechRequest asks for Text read aloud.
type SpeechRequest struct {
	Text         string
	Voice        string   // provider voice id; "" = the provider's default
	Instructions string   // delivery guidance (tone, pace) for models that take it
	Speed        *float64 // nil = the provider's default
}

// TranscriptionRequest asks for the words spoken in Audio.
type TranscriptionRequest struct {
	Audio    Media
	Language string // ISO-639-1 hint; "" = detect
	Prompt   string // vocabulary or context hint
}

// VideoRequest asks for one video. FirstFrame and LastFrame pin the
// opening and closing images (image-to-video); References carry further
// images or a soundtrack (audio-to-video) for models that take them.
type VideoRequest struct {
	Prompt        string
	FirstFrame    *Media
	LastFrame     *Media
	References    []Media
	Duration      int    // seconds; 0 = the model's default
	AspectRatio   string // "16:9", "9:16", …; "" = default
	Resolution    string // "720p", "1080p", …; "" = default
	GenerateAudio *bool  // nil = the model's default
	// Options are the model's checked generation defaults, set by the
	// application — never by the caller asking for the video.
	Options valueobject.MediaRequestOptions
}

// VideoProgress reports a long generation's state while it runs — a
// live preview, never the result.
type VideoProgress func(status string)

// MusicRequest asks for one generated track. Lyrics ride with the
// prompt — the surfaces that take music carry them as prompt text.
// DurationSeconds is a target the model may undershoot; 0 leaves the
// length to the model. ReferenceImage is one picture the track should
// follow (image-to-music); ReferenceMediaType is its MIME type.
type MusicRequest struct {
	Prompt             string
	Lyrics             string
	DurationSeconds    int
	ReferenceImage     []byte
	ReferenceMediaType string
}

// MusicResult is the generated track: the encoded audio file's bytes
// and its media type. Music surfaces answer encoded files (MP3, WAV),
// never headerless PCM.
type MusicResult struct {
	Audio     []byte
	MediaType string
}

// DescriptionModelService asks a chat-style model to describe one media input.
// The application chooses the model; the adapter sends one completion request.
type DescriptionModelService interface {
	Describe(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, input Media, prompt string) (string, error)
}

// ImageModelService, SpeechModelService, TranscriptionModelService, and
// VideoModelService are one-attempt translators for generation surfaces,
// the media siblings of TextModelService: endpoint comes from prov per
// call and key carries the resolved credential; which provider and model
// to use is the application's decision. Failures report a stable error
// identity, with a message safe to show.
type ImageModelService interface {
	// accountID is the vendor account a sign-in belongs to ("" for an
	// api key); a surface that routes by account, like the ChatGPT
	// plan's, sends it.
	GenerateImage(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, req ImageRequest) ([]Media, error)
}

type SpeechModelService interface {
	Speak(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req SpeechRequest) (Media, error)
}

type TranscriptionModelService interface {
	Transcribe(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req TranscriptionRequest) (string, error)
}

// VideoModelService.GenerateVideo submits a job and waits for it: video
// surfaces are asynchronous, and the wait ends with the finished bytes,
// a failure, or ctx. progress may be nil.
type VideoModelService interface {
	GenerateVideo(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req VideoRequest, progress VideoProgress) (Media, error)
}

// MusicService.Generate makes one music track. The surface follows the
// provider's API family: Gemini's generateContent with an audio response
// modality, or the OpenAI-compatible chat completions stream the
// OpenRouter music cookbook documents. Families with no music surface
// refuse.
type MusicService interface {
	Generate(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req MusicRequest) (MusicResult, error)
}

// MediaCapabilityService reports which options a provider's media model
// takes: an image or video model's generation options, per upstream
// endpoint, and a speech or speech-to-text model's defaults on one implicit
// endpoint. media is the model's type. A provider that publishes none answers
// capabilities with no endpoint and a reason, not an error; an error is a
// failed read. refresh skips any cached answer.
type MediaCapabilityService interface {
	MediaCapabilities(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, media enum.ModelType, refresh bool) (valueobject.MediaCapabilities, error)
}

// MediaModels runs media requests on the models the owner assigned to
// each media role, so a caller (a tool) asks for an image without
// choosing a provider. An unassigned role answers an error saying so.
// Roster answers the roles as a request would find them now, so a caller
// can check before it pays for one.
type MediaModels interface {
	GenerateImage(ctx context.Context, req ImageRequest) ([]Media, error)
	Speak(ctx context.Context, req SpeechRequest) (Media, error)
	Transcribe(ctx context.Context, req TranscriptionRequest) (string, error)
	GenerateVideo(ctx context.Context, req VideoRequest, progress VideoProgress) (Media, error)
	GenerateMusic(ctx context.Context, req MusicRequest) (MusicResult, error)
	Roster(ctx context.Context) ([]MediaRole, error)
}

// MediaRole is one media role as a request would find it: the model it
// runs, or why it cannot run.
type MediaRole struct {
	Role enum.ModelType // image, video, speech, transcription, or music
	// ProviderID and ModelID are the assignment; empty when none is set.
	ProviderID, ModelID, Name string
	// Problem says why a request on this role fails now; "" = it runs.
	Problem string
	// Inputs are what the model reads: an image model with image input
	// takes references, a video model the frames and references it lists.
	Inputs []enum.Modality
	// Defaults are the options the owner saved on the model. An image or
	// video request sends every one; a speech, speech-to-text, or music
	// request uses one only for a field the call left empty.
	Defaults valueobject.MediaOptions
	// Capabilities are the options the provider reports the model takes;
	// nil when they were not read, and then
	// CapabilitiesProblem says why.
	Capabilities        *valueobject.MediaCapabilities
	CapabilitiesProblem string
}

// EmbedPurpose says what a vector is for; retrieval models embed a query
// and the documents it searches differently.
type EmbedPurpose string

const (
	EmbedQuery    EmbedPurpose = "query"
	EmbedDocument EmbedPurpose = "document"
)

// EmbeddingModelService turns texts into vectors, one per text in order.
type EmbeddingModelService interface {
	Embed(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, texts []string, purpose EmbedPurpose) ([][]float32, error)
}
