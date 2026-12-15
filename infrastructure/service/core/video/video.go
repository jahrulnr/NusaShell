// Package corevideo is the video-generation family. Every surface is a
// job: submit, poll until it settles, then fetch the file. It speaks
// the /videos surface OpenRouter and compatible hosts share, xAI's
// videos/generations dialect (keyed off its host), and Gemini's Omni
// models over the Interactions API, whose file is polled through the
// Files API.
package corevideo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// DefaultPollInterval spaces status checks: a video takes minutes, and
// a tighter loop only spends the provider's rate limit.
const DefaultPollInterval = 5 * time.Second

type Service struct {
	c    *coremedia.Client
	poll time.Duration
}

// New builds the service; poll ≤ 0 takes DefaultPollInterval.
func New(c *coremedia.Client, poll time.Duration) *Service {
	if poll <= 0 {
		poll = DefaultPollInterval
	}
	return &Service{c: c, poll: poll}
}

// job is the polled state every surface maps onto.
type job struct {
	done     bool
	failure  string
	status   string
	download string // where the finished file is fetched from
	inline   string // the finished file itself, base64 or a data: URL
	mime     string // the file's declared type, when the job names one
}

func (s *Service) GenerateVideo(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	if strings.TrimSpace(req.Prompt) == "" && req.FirstFrame == nil {
		return dservice.Media{}, apperror.New(400, "a video needs a prompt or a first frame", nil)
	}
	family := prov.APIFamily()
	if family == enum.APIAnthropic {
		return dservice.Media{}, apperror.New(400, "this provider's API has no video surface", nil)
	}
	if !req.Options.IsZero() && (family == enum.APIGemini || !enum.OpenRouter.MatchesEndpoint(prov.Endpoint())) {
		// Only OpenRouter describes video options; another surface has no
		// checked place for them, and dropping them would hide it.
		return dservice.Media{}, apperror.New(400, "this provider's video surface takes no generation options", nil)
	}
	if prov.Aggregator() == enum.AggregatorOmniRoute {
		return s.generateOmniRoute(ctx, prov, key, model, req, progress)
	}
	var submit func(context.Context) (string, error)
	var check func(context.Context, string) (job, error)
	switch {
	case prov.Aggregator() == enum.AggregatorNineRouter:
		var conn string
		var finished *job
		submit = func(ctx context.Context) (string, error) {
			id, c, done, err := s.submitNineRouter(ctx, prov, key, model, req)
			conn, finished = c, done
			return id, err
		}
		check = func(ctx context.Context, id string) (job, error) {
			if finished != nil {
				return *finished, nil
			}
			return s.checkNineRouter(ctx, prov, key, family, id, conn)
		}
	case family == enum.APIGemini:
		submit = func(ctx context.Context) (string, error) { return s.submitOmni(ctx, prov, key, model, req) }
		check = func(ctx context.Context, name string) (job, error) { return s.checkFile(ctx, prov, key, name) }
	case enum.XAI.MatchesEndpoint(prov.Endpoint()):
		submit = func(ctx context.Context) (string, error) { return s.submitXAI(ctx, prov, key, model, req) }
		check = func(ctx context.Context, id string) (job, error) { return s.checkXAI(ctx, prov, key, family, id) }
	default:
		submit = func(ctx context.Context) (string, error) { return s.submitREST(ctx, prov, key, model, req) }
		check = func(ctx context.Context, id string) (job, error) { return s.checkREST(ctx, prov, key, family, id) }
	}
	id, err := submit(ctx)
	if err != nil {
		return dservice.Media{}, err
	}
	report := func(status string) {
		if progress != nil && status != "" {
			progress(status)
		}
	}
	report("submitted")
	stillRendering := func() error {
		return apperror.New(408, "the video was still rendering when the wait ended (job "+id+")", ctx.Err())
	}
	var last string
	for {
		j, err := check(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return dservice.Media{}, stillRendering()
			}
			return dservice.Media{}, err
		}
		if j.status != last {
			report(j.status)
			last = j.status
		}
		if j.failure != "" {
			return dservice.Media{}, apperror.New(502, "the video failed: "+j.failure, nil)
		}
		if j.done {
			return s.videoFile(ctx, prov, key, family, j.download, j.inline, j.mime)
		}
		select {
		case <-ctx.Done():
			return dservice.Media{}, stillRendering()
		case <-time.After(s.poll):
		}
	}
}

// submitREST posts the JSON job OpenRouter and compatible hosts take:
// frames pin the first and last image, references carry further images
// or sound.
func (s *Service) submitREST(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest) (string, error) {
	body, err := coremedia.JSON(coremedia.WithOptions(restBody(model.ID(), req), req.Options, false))
	if err != nil {
		return "", err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "videos", Body: body, ContentType: "application/json",
		Family: prov.APIFamily(), Log: "video.submit",
	})
	if err != nil {
		return "", err
	}
	return jobID(resp.Body)
}

// restBody is the OpenRouter-shaped job body — OpenRouter's own, and what
// an aggregator passes on to an OpenRouter upstream.
func restBody(modelID string, req dservice.VideoRequest) map[string]any {
	type mediaURL struct {
		URL string `json:"url"`
	}
	type part struct {
		Type      string    `json:"type"`
		ImageURL  *mediaURL `json:"image_url,omitempty"`
		AudioURL  *mediaURL `json:"audio_url,omitempty"`
		VideoURL  *mediaURL `json:"video_url,omitempty"`
		FrameType string    `json:"frame_type,omitempty"`
	}
	toPart := func(m dservice.Media) part {
		u := &mediaURL{URL: wire.DataURI(m.MediaType, m.Data)}
		switch {
		case strings.HasPrefix(m.MediaType, "audio/"):
			return part{Type: "audio_url", AudioURL: u}
		case strings.HasPrefix(m.MediaType, "video/"):
			return part{Type: "video_url", VideoURL: u}
		}
		return part{Type: "image_url", ImageURL: u}
	}
	var frames, refs []part
	if req.FirstFrame != nil {
		p := toPart(*req.FirstFrame)
		p.FrameType = "first_frame"
		frames = append(frames, p)
	}
	if req.LastFrame != nil {
		p := toPart(*req.LastFrame)
		p.FrameType = "last_frame"
		frames = append(frames, p)
	}
	for _, r := range req.References {
		refs = append(refs, toPart(r))
	}
	fields := basicBody(modelID, req)
	if len(frames) > 0 {
		fields["frame_images"] = frames
	}
	if len(refs) > 0 {
		fields["input_references"] = refs
	}
	if req.GenerateAudio != nil {
		fields["generate_audio"] = *req.GenerateAudio
	}
	return fields
}

// basicBody holds the fields every JSON video surface names alike: the
// model, prompt, length, and frame shape.
func basicBody(modelID string, req dservice.VideoRequest) map[string]any {
	fields := map[string]any{"model": modelID}
	for k, v := range map[string]string{"prompt": req.Prompt, "resolution": req.Resolution, "aspect_ratio": req.AspectRatio} {
		if v != "" {
			fields[k] = v
		}
	}
	if req.Duration != 0 {
		fields["duration"] = req.Duration
	}
	return fields
}

func jobID(body []byte) (string, error) {
	if err := coremedia.EnvelopeError(body); err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &out) != nil || out.ID == "" {
		return "", apperror.New(502, "the provider accepted no video job", nil)
	}
	return out.ID, nil
}

// checkREST polls videos/{id}. OpenRouter names where the file lives;
// an OpenAI-shaped host serves it at videos/{id}/content.
func (s *Service) checkREST(ctx context.Context, prov *aggregate.Provider, key string, family enum.APIFamily, id string) (job, error) {
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodGet, Path: "videos/" + url.PathEscape(id), Family: family, Log: "video.poll",
	})
	if err != nil {
		return job{}, err
	}
	var out struct {
		Status       string          `json:"status"`
		StatusDetail string          `json:"status_detail"`
		Progress     *float64        `json:"progress"`
		Error        json.RawMessage `json:"error"`
		URLs         []string        `json:"urls"`
		UnsignedURLs []string        `json:"unsigned_urls"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return job{}, apperror.New(502, "malformed upstream body", err)
	}
	status := out.Status
	if out.StatusDetail != "" {
		status += " (" + out.StatusDetail + ")"
	}
	if out.Progress != nil {
		status += fmt.Sprintf(" %.0f%%", *out.Progress)
	}
	j := job{status: status}
	switch out.Status {
	case "completed", "succeeded":
		j.done = true
		switch {
		case len(out.UnsignedURLs) > 0:
			j.download = out.UnsignedURLs[0]
		case len(out.URLs) > 0:
			j.download = out.URLs[0]
		default:
			j.download = "videos/" + url.PathEscape(id) + "/content"
		}
	case "failed", "cancelled", "canceled", "expired":
		j.failure = errorText(out.Error)
		if j.failure == "" {
			j.failure = out.Status
		}
	}
	return j, nil
}

// submitXAI posts xAI's job shape (docs.x.ai video generation, 30 Nov
// 2026): a first frame as image, further images and sound as references,
// and the id answered as request_id. The last-frame field is not in the
// reference, so a last frame is refused rather than guessed.
func (s *Service) submitXAI(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest) (string, error) {
	fields, err := xaiBody(model.ID(), req)
	if err != nil {
		return "", err
	}
	body, err := coremedia.JSON(fields)
	if err != nil {
		return "", err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "videos/generations", Body: body, ContentType: "application/json",
		Family: prov.APIFamily(), Log: "video.submit",
	})
	if err != nil {
		return "", err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return "", err
	}
	var out struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(resp.Body, &out) != nil || out.RequestID == "" {
		return "", apperror.New(502, "the provider accepted no video job", nil)
	}
	return out.RequestID, nil
}

// xaiBody is xAI's job body — xAI's own, and what an aggregator passes
// on to an xAI upstream.
func xaiBody(modelID string, req dservice.VideoRequest) (map[string]any, error) {
	if req.LastFrame != nil {
		return nil, apperror.New(400, "xAI video takes a first frame and references, not a last frame", nil)
	}
	fields := basicBody(modelID, req)
	if req.GenerateAudio != nil {
		fields["generate_audio"] = *req.GenerateAudio
	}
	if req.FirstFrame != nil {
		fields["image"] = map[string]string{"url": wire.DataURI(req.FirstFrame.MediaType, req.FirstFrame.Data)}
	}
	var images, audios []map[string]string
	for _, r := range req.References {
		ref := map[string]string{"url": wire.DataURI(r.MediaType, r.Data)}
		switch {
		case strings.HasPrefix(r.MediaType, "image/"):
			images = append(images, ref)
		case strings.HasPrefix(r.MediaType, "audio/"):
			audios = append(audios, ref)
		default:
			return nil, apperror.New(400, "xAI video takes image and audio references only", nil)
		}
	}
	if len(audios) > xaiMaxAudio {
		return nil, apperror.New(400, fmt.Sprintf("xAI video takes at most %d audio references", xaiMaxAudio), nil)
	}
	if len(images) > 0 {
		fields["reference_images"] = images
	}
	if len(audios) > 0 {
		fields["reference_audios"] = audios
	}
	return fields, nil
}

// xaiMaxAudio is the most audio references one xAI video takes.
const xaiMaxAudio = 3

// checkXAI polls videos/{id}: pending until done, which carries the file's
// temporary URL; an empty URL means moderation withheld the video.
func (s *Service) checkXAI(ctx context.Context, prov *aggregate.Provider, key string, family enum.APIFamily, id string) (job, error) {
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodGet, Path: "videos/" + url.PathEscape(id), Family: family, Log: "video.poll",
	})
	if err != nil {
		return job{}, err
	}
	var out struct {
		Status   string          `json:"status"`
		Progress *float64        `json:"progress"`
		Error    json.RawMessage `json:"error"`
		Video    struct {
			URL string `json:"url"`
		} `json:"video"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return job{}, apperror.New(502, "malformed upstream body", err)
	}
	j := job{status: out.Status}
	if out.Progress != nil {
		j.status += fmt.Sprintf(" %.0f%%", *out.Progress)
	}
	switch out.Status {
	case "done":
		if out.Video.URL == "" {
			j.failure = "the provider withheld the video for moderation"
			break
		}
		j.done, j.download = true, out.Video.URL
	case "failed", "expired":
		j.failure = errorText(out.Error)
		if j.failure == "" {
			j.failure = out.Status
		}
	}
	return j, nil
}

// submitOmni asks a Gemini Omni model for a video over the Interactions
// API (aistudio.google.com/docs/omni, 30 Nov 2026). The call answers
// when the video is made; delivery "uri" keeps a large file out of the
// body, so the job is the Files API entry it names. One image is the
// first frame and a second the last; reference images take the
// reference task instead. Sound is always made — there is no switch.
func (s *Service) submitOmni(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest) (string, error) {
	if req.GenerateAudio != nil && !*req.GenerateAudio {
		return "", apperror.New(400, "Gemini Omni always makes sound; it cannot make a silent video", nil)
	}
	if req.LastFrame != nil && req.FirstFrame == nil {
		return "", apperror.New(400, "a last frame needs a first frame", nil)
	}
	format := map[string]any{"type": "video", "delivery": "uri"}
	for k, v := range map[string]string{"aspect_ratio": req.AspectRatio, "resolution": req.Resolution} {
		if v != "" {
			format[k] = v
		}
	}
	if req.Duration != 0 {
		format["duration"] = strconv.Itoa(req.Duration) + "s"
	}
	block := func(m dservice.Media) map[string]string {
		return map[string]string{"type": "image", "mime_type": m.MediaType, "data": base64.StdEncoding.EncodeToString(m.Data)}
	}
	var input []map[string]string
	task := ""
	switch {
	case req.FirstFrame != nil && len(req.References) > 0:
		return "", apperror.New(400, "Gemini Omni takes frames or reference images, not both", nil)
	case req.FirstFrame != nil:
		input = append(input, block(*req.FirstFrame))
		if req.LastFrame != nil {
			input = append(input, block(*req.LastFrame))
		}
		task = "image_to_video"
	case len(req.References) > omniMaxReferences:
		return "", apperror.New(400, fmt.Sprintf("Gemini Omni takes at most %d reference images", omniMaxReferences), nil)
	case len(req.References) > 0:
		for _, r := range req.References {
			if !strings.HasPrefix(r.MediaType, "image/") {
				return "", apperror.New(400, "Gemini Omni takes image references only", nil)
			}
			input = append(input, block(r))
		}
		task = "reference_to_video"
	}
	fields := map[string]any{"model": omniModel(model.ID()), "response_format": format, "store": false}
	if len(input) == 0 {
		fields["input"] = req.Prompt
	} else {
		if req.Prompt != "" {
			input = append(input, map[string]string{"type": "text", "text": req.Prompt})
		}
		fields["input"] = input
		fields["generation_config"] = map[string]any{"video_config": map[string]string{"task": task}}
	}
	body, err := coremedia.JSON(fields)
	if err != nil {
		return "", err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "interactions", Body: body, ContentType: "application/json",
		Family: enum.APIGemini, Log: "video.submit",
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Steps  []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				URI  string `json:"uri"`
			} `json:"content"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return "", apperror.New(502, "malformed upstream body", err)
	}
	if out.Status != "completed" {
		msg := errorText(out.Error)
		if msg == "" {
			msg = "the interaction ended " + out.Status
		}
		return "", apperror.New(502, "the video failed: "+msg, nil)
	}
	for _, step := range out.Steps {
		if step.Type != "model_output" {
			continue
		}
		for _, c := range step.Content {
			if c.Type == "video" && c.URI != "" {
				return omniFile(c.URI)
			}
		}
	}
	return "", apperror.New(502, "the provider answered no video", nil)
}

// omniMaxReferences is the most subject images one Omni video takes.
const omniMaxReferences = 6

// omniModel is the bare id the Interactions API names a model by.
func omniModel(id string) string {
	id = strings.TrimPrefix(id, "models/")
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return id
}

// omniFile reads the Files API name ("files/abc") out of the download
// URI an interaction answers; the name is all the poll needs.
func omniFile(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err == nil {
		path, _, _ := strings.Cut(u.Path, ":")
		if i := strings.LastIndex(path, "/files/"); i >= 0 {
			if id := path[i+len("/files/"):]; id != "" && !strings.ContainsAny(id, "/.") {
				return "files/" + id, nil
			}
		}
	}
	return "", apperror.New(502, "the provider named an unusable video file", err)
}

// checkFile polls a Files API entry until it is ACTIVE, then names its
// download route.
func (s *Service) checkFile(ctx context.Context, prov *aggregate.Provider, key string, name string) (job, error) {
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodGet, Path: name, Family: enum.APIGemini, Log: "video.poll",
	})
	if err != nil {
		return job{}, err
	}
	var f struct {
		State    string          `json:"state"`
		MIMEType string          `json:"mimeType"`
		Error    json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &f); err != nil {
		return job{}, apperror.New(502, "malformed upstream body", err)
	}
	switch f.State {
	case "ACTIVE":
		return job{done: true, status: "completed", download: name + ":download?alt=media", mime: f.MIMEType}, nil
	case "FAILED":
		msg := errorText(f.Error)
		if msg == "" {
			msg = "the provider could not store the video"
		}
		return job{failure: msg}, nil
	}
	return job{status: "processing"}, nil
}

// errorText reads a failure that is a string or an {"message"} object.
func errorText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		return e.Message
	}
	return string(raw)
}
