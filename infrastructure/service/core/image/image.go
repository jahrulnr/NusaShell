// Package coreimage is the image-generation family. One service speaks
// every surface a provider may expose for it: OpenRouter's /images, the
// OpenAI-shaped /images/generations and /images/edits the compatible
// long tail serves, xAI's JSON-only variant of them, and Gemini's
// generateContent with image output. The surface follows the provider's
// API family; OpenRouter's and xAI's own endpoints are keyed off their hosts.
package coreimage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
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

// maxCount bounds images per call — every surface caps n near here.
const maxCount = 4

// xaiMaxReferences is the most images one xAI edit takes.
const xaiMaxReferences = 5

// chatGPTImageMaxB64 bounds one plan image's base64: the Codex
// executors' 32 MiB decoded cap plus 4 MiB slack, as the old client
// kept it.
const chatGPTImageMaxB64 = 36 << 20

// bodyLimit holds maxCount images at the image attachment cap, base64'd.
var bodyLimit = int64(maxCount) * wire.MaxAttachmentBytes(enum.ModalityImage) * 4 / 3

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

func (s *Service) GenerateImage(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, apperror.New(400, "an image needs a prompt", nil)
	}
	if req.Count > maxCount {
		return nil, apperror.New(400, fmt.Sprintf("count must be at most %d", maxCount), nil)
	}
	count := max(req.Count, 1)
	family := prov.APIFamily()
	openRouter := enum.OpenRouter.MatchesEndpoint(prov.Endpoint())
	if !req.Options.IsZero() && family == enum.APIGemini {
		// generateContent has no place for them, and dropping them would
		// hide it.
		return nil, apperror.New(400, "this provider's image surface takes no generation options", nil)
	}
	switch {
	case family == enum.APIGemini:
		return s.generateContent(ctx, prov, key, model, req, count)
	case family == enum.APIAnthropic:
		return nil, apperror.New(400, "this provider's API has no image surface", nil)
	case enum.ChatGPT.MatchesEndpoint(prov.Endpoint()):
		return s.generateChatGPT(ctx, prov, key, accountID, model, req)
	}

	var body []byte
	var contentType, path string
	var err error
	switch {
	case openRouter:
		// One endpoint does both: references turn it into an edit.
		type imageURL struct {
			URL string `json:"url"`
		}
		type ref struct {
			Type     string   `json:"type"`
			ImageURL imageURL `json:"image_url"`
		}
		refs := make([]ref, 0, len(req.References))
		for _, r := range req.References {
			refs = append(refs, ref{Type: "image_url", ImageURL: imageURL{URL: wire.DataURI(r.MediaType, r.Data)}})
		}
		fields := map[string]any{"model": model.ID(), "prompt": req.Prompt, "n": count, "response_format": "b64_json"}
		if req.AspectRatio != "" {
			fields["aspect_ratio"] = req.AspectRatio
		}
		if req.Size != "" {
			fields["size"] = req.Size
		}
		if len(refs) > 0 {
			fields["input_references"] = refs
		}
		body, err = coremedia.JSON(coremedia.WithOptions(fields, req.Options, true))
		contentType, path = "application/json", "images"
	case enum.XAI.MatchesEndpoint(prov.Endpoint()):
		// xAI takes JSON on both routes — never multipart — and a
		// resolution tier where OpenAI takes a pixel size.
		fields := map[string]any{"model": model.ID(), "prompt": req.Prompt, "n": count, "response_format": "b64_json"}
		if req.AspectRatio != "" {
			fields["aspect_ratio"] = req.AspectRatio
		}
		if req.Size != "" {
			tier := strings.ToLower(req.Size)
			if !strings.HasSuffix(tier, "k") {
				return nil, apperror.New(400, "xAI takes a resolution tier such as 1k or 2k, not a pixel size", nil)
			}
			fields["resolution"] = tier
		}
		path = "images/generations"
		if len(req.References) > xaiMaxReferences {
			return nil, apperror.New(400, fmt.Sprintf("xAI edits take at most %d reference images", xaiMaxReferences), nil)
		}
		if len(req.References) > 0 {
			refs := make([]map[string]string, 0, len(req.References))
			for _, r := range req.References {
				refs = append(refs, map[string]string{"type": "image_url", "url": wire.DataURI(r.MediaType, r.Data)})
			}
			if len(refs) == 1 {
				fields["image"] = refs[0]
			} else {
				fields["images"] = refs
			}
			path = "images/edits"
		}
		body, err = coremedia.JSON(coremedia.WithOptions(fields, req.Options, false))
		contentType = "application/json"
	case prov.Aggregator() == enum.AggregatorNineRouter && len(req.References) > 0:
		// 9router has no edit route: references ride the generations body
		// as data URLs, read by the adapters that edit (Gemini, Codex, Fal
		// — the first only) and dropped by the OpenAI-shaped ones.
		fields := map[string]any{"model": model.ID(), "prompt": req.Prompt, "n": count}
		if req.Size != "" {
			fields["size"] = req.Size
		}
		refs := make([]string, 0, len(req.References))
		for _, r := range req.References {
			refs = append(refs, wire.DataURI(r.MediaType, r.Data))
		}
		if len(refs) == 1 {
			fields["image"] = refs[0]
		} else {
			fields["images"] = refs
		}
		body, err = coremedia.JSON(fields)
		contentType, path = "application/json", "images/generations"
	case len(req.References) > 0:
		// The OpenAI-shaped edit surface takes its sources as files.
		form := coremedia.NewForm()
		form.Field("model", model.ID())
		form.Field("prompt", req.Prompt)
		form.Field("n", strconv.Itoa(count))
		form.Field("size", openAISize(prov, key, model, req))
		field := "image"
		if len(req.References) > 1 {
			field = "image[]"
		}
		for i, r := range req.References {
			form.File(field, fmt.Sprintf("reference-%d%s", i+1, ext(r.MediaType)), r.MediaType, r.Data)
		}
		for _, k := range slices.Sorted(maps.Keys(req.Options.Values)) {
			form.Field(k, formValue(req.Options.Values[k]))
		}
		body, contentType, err = form.Close()
		path = "images/edits"
	default:
		fields := map[string]any{"model": model.ID(), "prompt": req.Prompt, "n": count}
		if size := openAISize(prov, key, model, req); size != "" {
			fields["size"] = size
		}
		if aspect := openAIAspect(prov, key, req); aspect != "" {
			fields["aspect_ratio"] = aspect
		}
		body, err = coremedia.JSON(coremedia.WithOptions(fields, req.Options, false))
		contentType, path = "application/json", "images/generations"
	}
	if err != nil {
		return nil, err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: path, Body: body, ContentType: contentType,
		Family: family, Limit: bodyLimit, Log: "image",
	})
	if err != nil {
		return nil, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return nil, err
	}
	var out struct {
		Data []struct {
			B64JSON   string `json:"b64_json"`
			URL       string `json:"url"`
			MediaType string `json:"media_type"`
			MIMEType  string `json:"mime_type"` // xAI's name for it
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, apperror.New(502, "malformed upstream body", err)
	}
	media := make([]dservice.Media, 0, len(out.Data))
	for _, d := range out.Data {
		if d.MediaType == "" {
			d.MediaType = d.MIMEType
		}
		var raw []byte
		switch {
		case d.B64JSON != "":
			// Tolerate a data: URI where raw base64 was promised.
			b64 := d.B64JSON
			if _, after, ok := strings.Cut(b64, ";base64,"); ok {
				b64 = after
			}
			raw, err = base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, apperror.New(502, "provider answered undecodable image data", err)
			}
		case d.URL != "":
			got, err := s.c.Download(ctx, prov, key, family, d.URL, wire.MaxAttachmentBytes(enum.ModalityImage))
			if err != nil {
				return nil, err
			}
			raw = got.Body
			if d.MediaType == "" {
				d.MediaType = got.Header.Get("Content-Type")
			}
		default:
			continue
		}
		media = append(media, dservice.Media{MediaType: coremedia.MediaType(d.MediaType, raw), Data: raw})
	}
	if len(media) == 0 {
		return nil, apperror.New(502, "the provider answered no image", nil)
	}
	if len(media) > maxCount {
		return nil, apperror.New(502, fmt.Sprintf("the provider answered %d images, above the %d-image ceiling", len(media), maxCount), nil)
	}
	return media, nil
}

// generateContent asks a Gemini model for image output: the prompt and
// references form one user turn, and every inline image part of the
// answer is a result. The surface makes one image per call.
func (s *Service) generateContent(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.ImageRequest, count int) ([]dservice.Media, error) {
	parts := []coremedia.GeminiPart{{Text: req.Prompt}}
	for _, r := range req.References {
		parts = append(parts, coremedia.GeminiPart{InlineData: &coremedia.GeminiBlob{
			MIMEType: r.MediaType, Data: base64.StdEncoding.EncodeToString(r.Data),
		}})
	}
	type imageConfig struct {
		AspectRatio string `json:"aspectRatio,omitempty"`
		ImageSize   string `json:"imageSize,omitempty"`
	}
	gen := map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}}
	if req.AspectRatio != "" || req.Size != "" {
		gen["imageConfig"] = imageConfig{AspectRatio: req.AspectRatio, ImageSize: req.Size}
	}
	body, err := coremedia.JSON(map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": parts}},
		"generationConfig": gen,
	})
	if err != nil {
		return nil, err
	}
	var media []dservice.Media
	var said string
	for range count {
		resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
			Method: http.MethodPost, Path: coremedia.GeminiURL(prov, model.ID(), "generateContent"),
			Body: body, ContentType: "application/json", Family: enum.APIGemini,
			Limit: bodyLimit, Log: "image",
		})
		if err != nil {
			return nil, err
		}
		got, text, err := coremedia.DecodeGemini(resp.Body)
		if err != nil {
			return nil, err
		}
		said = text
		for _, p := range got {
			if p.InlineData == nil || !strings.HasPrefix(p.InlineData.MIMEType, "image/") {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if err != nil {
				return nil, apperror.New(502, "provider answered undecodable image data", err)
			}
			media = append(media, dservice.Media{MediaType: coremedia.MediaType(p.InlineData.MIMEType, raw), Data: raw})
		}
	}
	if len(media) == 0 {
		if said != "" {
			return nil, apperror.New(502, "the model answered with text instead of an image: "+clip(said, 300), nil)
		}
		return nil, apperror.New(502, "the provider answered no image", nil)
	}
	if len(media) > maxCount {
		return nil, apperror.New(502, fmt.Sprintf("the provider answered %d images, above the %d-image ceiling", len(media), maxCount), nil)
	}
	return media, nil
}

// generateChatGPT serves the ChatGPT plan's Codex image surface: one
// JSON call to images/generations, or images/edits with references as
// data URLs — never multipart, never n or response_format. The answer
// is base64 only; the plan's own 429 and 401 get their own wording.
func (s *Service) generateChatGPT(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	if req.Count > 1 {
		return nil, apperror.New(400, "the ChatGPT plan makes one image per call", nil)
	}
	fields := map[string]any{"model": model.ID(), "prompt": req.Prompt}
	if size := openAISize(prov, key, model, req); size != "" {
		fields["size"] = size
	}
	fields = coremedia.WithOptions(fields, req.Options, false)
	path := "images/generations"
	if len(req.References) > 0 {
		refs := make([]map[string]string, 0, len(req.References))
		for _, r := range req.References {
			refs = append(refs, map[string]string{"image_url": wire.DataURI(r.MediaType, r.Data)})
		}
		fields["images"] = refs
		path = "images/edits"
	}
	body, err := coremedia.JSON(fields)
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	header.Set("originator", "codex_cli_rs")
	if accountID != "" {
		header.Set("ChatGPT-Account-ID", accountID)
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: path, Body: body, ContentType: "application/json",
		Header: header, Limit: chatGPTImageMaxB64 + 1<<20, Log: "image",
	})
	if err != nil {
		return nil, chatGPTError(err)
	}
	if id := resp.Header.Get("x-codex-imagegen-request-id"); id != "" {
		s.c.LogDiagnostic(ctx, "provider.media.imagegen_id", id)
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return nil, err
	}
	var out struct {
		Data []struct {
			B64JSON   string `json:"b64_json"`
			URL       string `json:"url"`
			MediaType string `json:"media_type"`
			MIMEType  string `json:"mime_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, apperror.New(502, "malformed upstream body", err)
	}
	media := make([]dservice.Media, 0, len(out.Data))
	for _, d := range out.Data {
		if d.MediaType == "" {
			d.MediaType = d.MIMEType
		}
		if d.B64JSON == "" {
			if d.URL != "" {
				return nil, apperror.New(502, "the ChatGPT plan answered an image link, not image data", nil)
			}
			continue
		}
		if len(d.B64JSON) > chatGPTImageMaxB64 {
			return nil, apperror.New(502, "the ChatGPT plan answered an image above 32 MiB", nil)
		}
		// Tolerate a data: URI where raw base64 was promised.
		b64 := d.B64JSON
		if _, after, ok := strings.Cut(b64, ";base64,"); ok {
			b64 = after
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, apperror.New(502, "provider answered undecodable image data", err)
		}
		media = append(media, dservice.Media{MediaType: coremedia.MediaType(d.MediaType, raw), Data: raw})
	}
	if len(media) == 0 {
		return nil, apperror.New(502, "the provider answered no image", nil)
	}
	if len(media) > maxCount {
		return nil, apperror.New(502, fmt.Sprintf("the provider answered %d images, above the %d-image ceiling", len(media), maxCount), nil)
	}
	return media, nil
}

// chatGPTError maps the plan surface's own rejections: a spent usage
// window is a coded 429 the caller can name, with the reset when the
// body carries one, and a refused sign-in points back at the provider
// card. Every other failure keeps the shared mapping.
func chatGPTError(err error) error {
	base := apperror.As(err)
	switch base.StatusCode() {
	case http.StatusUnauthorized:
		return apperror.New(http.StatusUnauthorized, "the ChatGPT plan did not accept the sign-in — sign in again on its card in Settings → Providers", err)
	case http.StatusTooManyRequests:
		if msg, ok := planLimit(err); ok {
			mapped := &apperror.AppError{
				Status: http.StatusTooManyRequests, CodeName: "provider_plan_limit_reached",
				Message: msg, Cause: err, Upstream: base.IsUpstream(),
			}
			if ae, ok := base.(*apperror.AppError); ok {
				mapped.RetryDelay = ae.RetryDelay
			}
			return mapped
		}
	}
	return err
}

// planLimit reads a Codex usage-limit rejection out of the upstream
// error body the shared mapping kept as the cause — {"error":{"type":
// "usage_limit_reached", …}} with resets_at as unix seconds or an RFC
// 3339 string, inside error or at the top level.
func planLimit(err error) (string, bool) {
	cause := apperror.As(err).Unwrap()
	if cause == nil {
		return "", false
	}
	var env struct {
		Type     string          `json:"type"`
		Code     string          `json:"code"`
		ResetsAt json.RawMessage `json:"resets_at"`
		Error    json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(cause.Error()), &env) != nil {
		return "", false
	}
	limited := env.Type == "usage_limit_reached" || env.Code == "usage_limit_reached"
	resets := env.ResetsAt
	if !limited && len(env.Error) > 0 {
		var inner struct {
			Type     string          `json:"type"`
			Code     string          `json:"code"`
			ResetsAt json.RawMessage `json:"resets_at"`
		}
		if json.Unmarshal(env.Error, &inner) == nil {
			limited = inner.Type == "usage_limit_reached" || inner.Code == "usage_limit_reached"
			if len(inner.ResetsAt) > 0 {
				resets = inner.ResetsAt
			}
		}
	}
	if !limited {
		return "", false
	}
	msg := "the ChatGPT plan's usage limit is reached"
	if at, ok := planReset(resets); ok {
		msg += "; it resets at " + at.UTC().Format(time.RFC3339)
	}
	return msg, true
}

// planReset reads resets_at as unix seconds or an RFC 3339 string.
func planReset(raw json.RawMessage) (time.Time, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}, false
	}
	var secs int64
	if json.Unmarshal(raw, &secs) == nil {
		return time.Unix(secs, 0), true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// openAISize turns an aspect ratio into the pixel size OpenAI's own image
// models take when no size was given; other hosts receive the ratio as is.
// The ChatGPT plan's gpt-image models take the same pixel sizes.
func openAISize(prov *aggregate.Provider, key string, model entity.Model, req dservice.ImageRequest) string {
	if req.Size != "" || req.AspectRatio == "" || !(enum.OpenAI.MatchesEndpoint(prov.Endpoint()) || enum.ChatGPT.MatchesEndpoint(prov.Endpoint())) {
		return req.Size
	}
	w, h, ok := ratio(req.AspectRatio)
	if !ok {
		return ""
	}
	wide, tall := "1536x1024", "1024x1536"
	if strings.Contains(model.ID(), "dall-e-3") {
		wide, tall = "1792x1024", "1024x1792"
	}
	switch {
	case w > h:
		return wide
	case w < h:
		return tall
	}
	return "1024x1024"
}

// openAIAspect forwards the ratio to compatible hosts that take one;
// OpenAI and the ChatGPT plan take the size instead, so the ratio is
// never forwarded there.
func openAIAspect(prov *aggregate.Provider, key string, req dservice.ImageRequest) string {
	if enum.OpenAI.MatchesEndpoint(prov.Endpoint()) || enum.ChatGPT.MatchesEndpoint(prov.Endpoint()) {
		return ""
	}
	return req.AspectRatio
}

func ratio(s string) (w, h float64, ok bool) {
	a, b, found := strings.Cut(s, ":")
	if !found {
		return 0, 0, false
	}
	w, errW := strconv.ParseFloat(strings.TrimSpace(a), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(b), 64)
	return w, h, errW == nil && errH == nil && w > 0 && h > 0
}

// formValue writes a checked option value as a form field.
func formValue(v any) string {
	switch v := v.(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return fmt.Sprint(v)
}

func ext(mediaType string) string {
	switch mediaType {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	return ".png"
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
