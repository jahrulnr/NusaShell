package corevideo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// Self-hosted aggregators take one POST videos/generations for every
// upstream and pass the body on in that upstream's dialect, so the body
// follows the upstream the model id names ("xai/grok-imagine-video").
// Read from OmniRoute release/v3.8.55 and 9router v0.5.123 (30 Nov 2026).

// nineRouterConnection is the header 9router names a job's connection in;
// a poll must send it back as connectionHeader, or 9router asks xAI.
const (
	nineRouterConnection = "X-9router-Connection-Id"
	connectionHeader     = "X-Connection-Id"
)

// upstreamBody builds the job body for the upstream an aggregator model
// id names. Upstreams whose media fields NusaShell has not read in the
// aggregator's source take the basic fields only, and a frame or
// reference — whose field would be a guess — is refused.
func upstreamBody(agg enum.Aggregator, modelID string, req dservice.VideoRequest) (map[string]any, error) {
	upstream, _, prefixed := strings.Cut(modelID, "/")
	switch {
	case upstream == "xai" || upstream == "grok-cli" || (agg == enum.AggregatorNineRouter && !prefixed):
		// 9router sends an id without a provider prefix to xAI.
		return xaiBody(modelID, req)
	case agg == enum.AggregatorOmniRoute && upstream == "openrouter":
		// OmniRoute passes every field but its own on to OpenRouter.
		return restBody(modelID, req), nil
	case agg == enum.AggregatorNineRouter && upstream == "openrouter":
		// 9router hands back OpenRouter's job as is; the finished file
		// sits behind OpenRouter's key, which 9router does not give out.
		return nil, apperror.New(400, "9router cannot hand over an OpenRouter video — add OpenRouter as its own provider for this model", nil)
	case agg == enum.AggregatorNineRouter && upstream == "vertex":
		// 9router rebuilds the Vertex request from these fields only.
		if req.LastFrame != nil || len(req.References) > 0 {
			return nil, apperror.New(400, "9router's Vertex video takes a first frame only", nil)
		}
		fields := basicBody(modelID, req)
		if req.GenerateAudio != nil {
			fields["generate_audio"] = *req.GenerateAudio
		}
		if req.FirstFrame != nil {
			fields["image"] = wire.DataURI(req.FirstFrame.MediaType, req.FirstFrame.Data)
		}
		return fields, nil
	}
	if req.FirstFrame != nil || req.LastFrame != nil || len(req.References) > 0 || req.GenerateAudio != nil {
		return nil, apperror.New(400, fmt.Sprintf("NusaShell does not know how %s passes frames, references, or sound to %q; send a prompt only", agg, upstream), nil)
	}
	return basicBody(modelID, req), nil
}

// generateOmniRoute makes a video through OmniRoute, which holds the call
// until the upstream is done and answers the file itself — inline, or at
// a URL on the OmniRoute host read with the same key.
func (s *Service) generateOmniRoute(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	fields, err := upstreamBody(enum.AggregatorOmniRoute, model.ID(), req)
	if err != nil {
		return dservice.Media{}, err
	}
	body, err := coremedia.JSON(fields)
	if err != nil {
		return dservice.Media{}, err
	}
	family := prov.APIFamily()
	if progress != nil {
		progress("rendering")
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "videos/generations", Body: body, ContentType: "application/json",
		Family: family, Limit: wire.MaxAttachmentBytes(enum.ModalityVideo) * 4 / 3, Log: "video.submit",
	})
	if err != nil {
		return dservice.Media{}, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return dservice.Media{}, err
	}
	var out struct {
		Data []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
			Format  string `json:"format"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return dservice.Media{}, apperror.New(502, "malformed upstream body", err)
	}
	if len(out.Data) == 0 {
		return dservice.Media{}, apperror.New(502, "the video finished without a file", nil)
	}
	d := out.Data[0]
	declared := ""
	if d.Format != "" {
		declared = "video/" + d.Format
	}
	return s.videoFile(ctx, prov, key, family, d.URL, d.B64JSON, declared)
}

// submitNineRouter posts the job and answers its id and the connection
// 9router made it on. A job an executor finished at once comes back as
// done; the poll then answers it without asking 9router again.
func (s *Service) submitNineRouter(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest) (id, conn string, done *job, err error) {
	fields, err := upstreamBody(enum.AggregatorNineRouter, model.ID(), req)
	if err != nil {
		return "", "", nil, err
	}
	body, err := coremedia.JSON(fields)
	if err != nil {
		return "", "", nil, err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "videos/generations", Body: body, ContentType: "application/json",
		Family: prov.APIFamily(), Limit: wire.MaxAttachmentBytes(enum.ModalityVideo) * 4 / 3, Log: "video.submit",
	})
	if err != nil {
		return "", "", nil, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return "", "", nil, err
	}
	id, j, err := nineRouterJob(resp.Body)
	if err != nil {
		return "", "", nil, err
	}
	if j.done || j.failure != "" {
		return id, "", &j, nil
	}
	if id == "" {
		return "", "", nil, apperror.New(502, "the provider accepted no video job", nil)
	}
	return id, resp.Header.Get(nineRouterConnection), nil, nil
}

// checkNineRouter polls videos/{id} on the job's connection.
func (s *Service) checkNineRouter(ctx context.Context, prov *aggregate.Provider, key string, family enum.APIFamily, id, conn string) (job, error) {
	var header http.Header
	if conn != "" {
		header = http.Header{connectionHeader: []string{conn}}
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodGet, Path: "videos/" + url.PathEscape(id), Family: family, Header: header,
		Limit: wire.MaxAttachmentBytes(enum.ModalityVideo) * 4 / 3, Log: "video.poll",
	})
	if err != nil {
		return job{}, err
	}
	_, j, err := nineRouterJob(resp.Body)
	return j, err
}

// nineRouterJob reads any job shape 9router answers: xAI's
// (request_id, done, video.url), its Vertex rewrite (completed, video.url
// or video.b64_json), or an executor's finished job with a data: URL.
func nineRouterJob(body []byte) (string, job, error) {
	var out struct {
		ID        string          `json:"id"`
		RequestID string          `json:"request_id"`
		Status    string          `json:"status"`
		Progress  *float64        `json:"progress"`
		Error     json.RawMessage `json:"error"`
		Video     struct {
			URL      string `json:"url"`
			B64JSON  string `json:"b64_json"`
			MIMEType string `json:"mime_type"`
		} `json:"video"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", job{}, apperror.New(502, "malformed upstream body", err)
	}
	id := out.RequestID
	if id == "" {
		id = out.ID
	}
	j := job{status: out.Status, mime: out.Video.MIMEType}
	if out.Progress != nil {
		j.status += fmt.Sprintf(" %.0f%%", *out.Progress)
	}
	switch out.Status {
	case "done", "completed", "succeeded":
		switch {
		case out.Video.B64JSON != "":
			j.inline = out.Video.B64JSON
		case strings.HasPrefix(out.Video.URL, "data:"):
			j.inline = out.Video.URL
		case out.Video.URL != "":
			j.download = out.Video.URL
		default:
			j.failure = "the provider withheld the video"
			return id, j, nil
		}
		j.done = true
	case "failed", "expired", "cancelled", "canceled":
		j.failure = errorText(out.Error)
		if j.failure == "" {
			j.failure = out.Status
		}
	}
	return id, j, nil
}

// videoFile settles a finished video from a URL or inline base64 (raw,
// or a data: URL).
func (s *Service) videoFile(ctx context.Context, prov *aggregate.Provider, key string, family enum.APIFamily, link, inline, declared string) (dservice.Media, error) {
	var data []byte
	switch {
	case inline != "" || strings.HasPrefix(link, "data:"):
		if inline == "" {
			inline = link
		}
		if meta, b64, ok := strings.Cut(inline, ";base64,"); ok {
			if declared == "" {
				declared = strings.TrimPrefix(meta, "data:")
			}
			inline = b64
		}
		raw, err := base64.StdEncoding.DecodeString(inline)
		if err != nil {
			return dservice.Media{}, apperror.New(502, "provider answered undecodable video data", err)
		}
		if int64(len(raw)) > wire.MaxAttachmentBytes(enum.ModalityVideo) {
			return dservice.Media{}, apperror.New(502, "the video is larger than an attachment may be", nil)
		}
		data = raw
	case link != "":
		resp, err := s.c.Download(ctx, prov, key, family, link, wire.MaxAttachmentBytes(enum.ModalityVideo))
		if err != nil {
			return dservice.Media{}, err
		}
		if declared == "" {
			declared = resp.Header.Get("Content-Type")
		}
		data = resp.Body
	default:
		return dservice.Media{}, apperror.New(502, "the video finished without a file", nil)
	}
	mt := coremedia.MediaType(declared, data)
	if !strings.HasPrefix(mt, "video/") {
		mt = "video/mp4"
	}
	return dservice.Media{MediaType: mt, Data: data}, nil
}
