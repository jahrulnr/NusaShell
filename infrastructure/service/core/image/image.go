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

// bodyLimit holds maxCount images at the image attachment cap, base64'd.
var bodyLimit = int64(maxCount) * wire.MaxAttachmentBytes(enum.ModalityImage) * 4 / 3

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

func (s *Service) GenerateImage(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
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

// openAISize turns an aspect ratio into the pixel size OpenAI's own image
// models take when no size was given; other hosts receive the ratio as is.
func openAISize(prov *aggregate.Provider, key string, model entity.Model, req dservice.ImageRequest) string {
	if req.Size != "" || req.AspectRatio == "" || !enum.OpenAI.MatchesEndpoint(prov.Endpoint()) {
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
// OpenAI itself rejects the field, so the ratio went into the size.
func openAIAspect(prov *aggregate.Provider, key string, req dservice.ImageRequest) string {
	if enum.OpenAI.MatchesEndpoint(prov.Endpoint()) {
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
