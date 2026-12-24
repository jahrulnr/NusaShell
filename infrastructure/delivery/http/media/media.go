// Package media is the WebUI boundary of the media roles the owner calls
// directly: speech to text for the composer's voice input runs on the
// model Settings → Models assigns to transcription.
package media

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// MaxAudio caps one recording: the size speech-to-text surfaces accept.
const MaxAudio = 25 << 20

// Service runs the media operations exposed by this HTTP boundary. *appmedia.App satisfies it.
type Service interface {
	Transcribe(ctx context.Context, req dservice.TranscriptionRequest) (string, error)
	Describe(ctx context.Context, providerID, modelID string, req appmedia.DescribeRequest) (appmedia.Description, error)
	EmbedFor(ctx context.Context, providerID, modelID string, texts []string) ([][]float32, string, error)
	RerankFor(ctx context.Context, providerID, modelID, query string, documents []string) ([]appmedia.RankedDocument, string, error)
	GenerateImageFor(ctx context.Context, providerID, modelID string, req dservice.ImageRequest) ([]dservice.Media, string, error)
	GenerateVideoFor(ctx context.Context, providerID, modelID string, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, string, error)
	SpeakFor(ctx context.Context, providerID, modelID string, req dservice.SpeechRequest) (dservice.Media, string, error)
	GenerateMusicFor(ctx context.Context, providerID, modelID string, req dservice.MusicRequest) (dservice.MusicResult, string, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.POST("/transcriptions", s.transcribe)
	api.POST("/media/describe", s.describe)
	api.POST("/media/embeddings", s.embeddings)
	api.POST("/media/rerank", s.rerank)
	api.POST("/media/generations", s.generations)
}

type server struct{ svc Service }

// declaredContent binds whose content a media call carries for the
// local-models-only gate (ADR-0021): the open thread when the client names
// one, else the chosen project, else explicitly none — these routes take
// owner-typed input, so an absent owner is a declaration, not a gap.
func declaredContent(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	if convID := strings.TrimSpace(c.Request.FormValue("conversationId")); convID != "" {
		return dservice.WithConversationID(ctx, convID)
	}
	if projectID := strings.TrimSpace(c.Request.FormValue("projectId")); projectID != "" {
		return dservice.WithContentOf(ctx, projectID)
	}
	return dservice.WithoutProjectContent(ctx)
}

// transcribe takes one recording in the multipart "audio" field and an
// optional "language" (ISO-639-1) and answers {"text": "…"}.
func (s *server) transcribe(c *gin.Context) {
	const slack = 1 << 20 // multipart framing around the recording
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxAudio+slack)
	file, header, err := c.Request.FormFile("audio")
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			transport.RespondError(c, apperror.New(413, "the recording is larger than 25 MB", err))
			return
		}
		transport.RespondError(c, apperror.New(400, "send one recording in the \"audio\" field", err))
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxAudio+1))
	if err != nil {
		transport.RespondError(c, apperror.New(400, "could not read the recording", err))
		return
	}
	if len(data) > MaxAudio {
		transport.RespondError(c, apperror.New(413, "the recording is larger than 25 MB", nil))
		return
	}
	kind := header.Header.Get("Content-Type")
	if !strings.HasPrefix(kind, "audio/") && !strings.HasPrefix(kind, "video/webm") {
		transport.RespondError(c, apperror.New(415, "the recording must be audio", nil))
		return
	}
	text, err := s.svc.Transcribe(declaredContent(c), dservice.TranscriptionRequest{
		Audio:    dservice.Media{MediaType: kind, Data: data},
		Language: strings.TrimSpace(c.Request.FormValue("language")),
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"text": text})
}
