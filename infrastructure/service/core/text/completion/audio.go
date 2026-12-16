package textcompletion

import (
	"context"
	"net/url"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
	coreaudio "github.com/jahrulnr/nusashell/infrastructure/service/core/audio"
)

// The audio request every audio-output chat model gets: voice and format
// are constants of this adapter, not settings.
const (
	chatAudioVoice  = "alloy"
	chatAudioFormat = "wav"
)

// chatAudioSurface names which verified chat-audio wire an endpoint
// speaks. OpenAI's chat completions takes modalities+audio and answers
// message.audio; OpenRouter's requires streaming and answers
// delta.audio chunks. Anything else has no verified audio surface.
type chatAudioSurface int

const (
	chatAudioNone chatAudioSurface = iota
	chatAudioOpenAI
	chatAudioOpenRouter
)

// chatAudioSurfaceFor classifies the endpoint. OpenRouter's API lives
// under the /api/v1 namespace — a relay or fake that mounts the same
// routes under another host still declares that surface by its path.
func chatAudioSurfaceFor(endpoint string) chatAudioSurface {
	switch {
	case enum.OpenAI.MatchesEndpoint(endpoint):
		return chatAudioOpenAI
	case enum.OpenRouter.MatchesEndpoint(endpoint) || openRouterBase(endpoint):
		return chatAudioOpenRouter
	}
	return chatAudioNone
}

func openRouterBase(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	p := strings.TrimSuffix(u.Path, "/")
	return p == "/api/v1" || strings.HasPrefix(p, "/api/v1/")
}

// encodeChatAudio writes the audio request onto the body when the model
// declares audio output. Each surface has its own shape; a host without
// a verified one refuses rather than guessing at a wire.
func encodeChatAudio(body *RequestBody, model entity.Model, endpoint string) error {
	if !model.HasAudioOutput() {
		return nil
	}
	switch chatAudioSurfaceFor(endpoint) {
	case chatAudioOpenAI:
		body.Modalities = []string{"text", "audio"}
	case chatAudioOpenRouter:
		body.Modalities = []string{"audio", "text"}
	default:
		return apperror.New(400, "this provider's API has no chat audio output surface", nil)
	}
	body.Audio = &AudioRequest{Voice: chatAudioVoice, Format: chatAudioFormat}
	return nil
}

// chatAudio is the streamed audio a reply carried. Data holds each
// delta.audio.data chunk verbatim — providers disagree on whether a
// chunk decodes on its own, so boundaries survive until
// coreaudio.DecodeChunks applies the rule. Transcript accumulates the
// spoken text.
type chatAudio struct {
	data       []string
	transcript strings.Builder
}

// keepChatAudio stores a reply's decoded audio as a conversation-owned
// media file — the same reference shape tool and studio media use — and
// answers the attachment so the caller can put it on the turn record.
// The record keeps the file reference, never the bytes; the part itself
// is the caller's job-layer event path, not the message's.
func (s *Service) keepChatAudio(ctx context.Context, conv *aggregate.Conversation, msg *entity.Message, chunks []string) (*valueobject.Attachment, error) {
	if s.outputs == nil || len(chunks) == 0 {
		return nil, nil
	}
	raw, err := coreaudio.DecodeChunks(chunks)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	mt := media.SniffMediaType(raw, "")
	switch mt {
	case "audio/wave", "audio/x-wav", "audio/vnd.wave":
		mt = "audio/wav"
	}
	att, err := s.outputs.Keep(ctx, conv.ID(), msg.ID(), mt, raw)
	if err != nil {
		return nil, apperror.New(500, "the reply's audio could not be saved", err)
	}
	return &att, nil
}
