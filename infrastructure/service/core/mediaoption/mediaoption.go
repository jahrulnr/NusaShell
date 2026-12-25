// Package coremediaoption reads which generation options a provider's
// image or video model takes, and names the defaults a speech,
// speech-to-text, or music model takes (audio.go). Direct providers (OpenAI, xAI) answer from
// the catalog in direct.go, typed from their documentation. OpenRouter
// publishes them live: per upstream
// endpoint for images (/images/models/{id}/endpoints), per model for video
// (/videos/models, with upstreams from /models/{id}/endpoints). Live
// metadata says which options exist; a value's type comes from it only
// when it is self-describing (an enum or a range). A provider-specific
// option is offered only when the registry below types it — an option
// name alone is not a schema, and an untyped value is never sent.
package coremediaoption

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

// TTL is how long one read answers: metadata changes rarely, and every
// generation with options set checks against it.
const TTL = 15 * time.Minute

// Bounds on untrusted metadata before it becomes descriptors.
const (
	bodyLimit      = 4 << 20
	maxEndpoints   = 100
	maxDescriptors = 200
)

type Service struct {
	c   *coremedia.Client
	now func() time.Time

	mu     sync.Mutex
	caps   map[string]cached
	videos map[string]videoList
}

type cached struct {
	caps valueobject.MediaCapabilities
	at   time.Time
}

type videoList struct {
	models map[string]videoModel
	at     time.Time
}

func New(c *coremedia.Client) *Service {
	return &Service{c: c, now: time.Now, caps: map[string]cached{}, videos: map[string]videoList{}}
}

var _ dservice.MediaCapabilityService = (*Service)(nil)

func (s *Service) MediaCapabilities(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, media enum.ModelType, refresh bool) (valueobject.MediaCapabilities, error) {
	switch media {
	case enum.ModelTypeSpeech, enum.ModelTypeTranscription, enum.ModelTypeMusic:
		caps := audio(prov, media)
		caps.FetchedAt = s.now()
		return caps, nil
	case enum.ModelTypeImage, enum.ModelTypeVideo:
	default:
		return valueobject.MediaCapabilities{}, apperror.New(400, fmt.Sprintf("%s models take no generation options", media), nil)
	}
	nanoImage := media == enum.ModelTypeImage &&
		(enum.NanoGPT.MatchesEndpoint(prov.Endpoint()) || enum.NanoGPTAPI.MatchesEndpoint(prov.Endpoint()))
	if !enum.OpenRouter.MatchesEndpoint(prov.Endpoint()) && !nanoImage {
		for host := range directHosts {
			if host.MatchesEndpoint(prov.Endpoint()) {
				caps := direct(host, media, model.ID())
				caps.FetchedAt = s.now()
				return caps, nil
			}
		}
		// Aggregators (OmniRoute, 9router, LiteLLM) publish no option
		// metadata and rebuild the upstream body from fixed fields.
		return valueobject.MediaCapabilities{
			Reason: "This provider publishes no generation options, so its defaults apply.", FetchedAt: s.now(),
		}, nil
	}
	cacheKey := strings.Join([]string{prov.ID(), prov.Endpoint(), media.String(), model.ID()}, "\x00")
	s.mu.Lock()
	hit, ok := s.caps[cacheKey]
	s.mu.Unlock()
	if ok && !refresh && s.now().Sub(hit.at) < TTL {
		return hit.caps, nil
	}
	var caps valueobject.MediaCapabilities
	var err error
	switch {
	case nanoImage:
		caps, err = s.nanoImage(ctx, prov, key, model.ID())
	case media == enum.ModelTypeImage:
		caps, err = s.image(ctx, prov, key, model.ID())
	default:
		caps, err = s.video(ctx, prov, key, model.ID(), refresh)
	}
	if err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	// NanoGPT's answer is one implicit endpoint, not an aggregator's
	// upstream list — it stays unaggregated like a direct provider's.
	caps.Aggregated = !nanoImage
	caps.FetchedAt = s.now()
	s.mu.Lock()
	s.caps[cacheKey] = cached{caps: caps, at: caps.FetchedAt}
	s.mu.Unlock()
	return caps, nil
}

// parameter is one entry of an image endpoint's supported_parameters.
type parameter struct {
	Type   string            `json:"type"`
	Values []json.RawMessage `json:"values"`
	Min    *float64          `json:"min"`
	Max    *float64          `json:"max"`
}

// inputModality is one entry of an endpoint's or model's
// input_modalities: the input type and the parameters that shape takes,
// each in the same shape supported_parameters uses.
type inputModality struct {
	Type            string               `json:"type"`
	SupportedInputs map[string]parameter `json:"supported_inputs"`
}

// outputModality is one entry of a video model's output_modalities: the
// output type and the request parameters it accepts, each in the same
// shape supported_parameters uses.
type outputModality struct {
	Type                string               `json:"type"`
	SupportedParameters map[string]parameter `json:"supported_parameters"`
}

func (s *Service) image(ctx context.Context, prov *aggregate.Provider, key string, id string) (valueobject.MediaCapabilities, error) {
	path, err := modelPath(id)
	if err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	var body struct {
		Endpoints []struct {
			Name        string               `json:"provider_name"`
			Slug        string               `json:"provider_slug"`
			Tag         *string              `json:"provider_tag"`
			Supported   map[string]parameter `json:"supported_parameters"`
			Inputs      []inputModality      `json:"input_modalities"`
			Passthrough []string             `json:"allowed_passthrough_parameters"`
		} `json:"endpoints"`
	}
	found, err := s.get(ctx, prov, key, "images/models/"+path+"/endpoints", &body)
	if err != nil || !found {
		return valueobject.MediaCapabilities{Reason: "OpenRouter publishes no image options for this exact model id."}, err
	}
	var caps valueobject.MediaCapabilities
	for _, e := range body.Endpoints[:min(len(body.Endpoints), maxEndpoints)] {
		if e.Slug == "" {
			continue
		}
		ep := valueobject.MediaEndpoint{Slug: e.Slug, Name: e.Name}
		if e.Tag != nil {
			ep.Tag = *e.Tag
		}
		for _, k := range slices.Sorted(maps.Keys(e.Supported))[:min(len(e.Supported), maxDescriptors)] {
			if imageToolOwned[k] {
				continue
			}
			if d, ok := standard(k, e.Supported[k]); ok {
				ep.Options = append(ep.Options, d)
			} else {
				ep.Unavailable = append(ep.Unavailable, valueobject.UnavailableMediaOption{Key: k, Reason: untyped})
			}
		}
		ep.Studio = imageStudio(e.Supported, e.Inputs)
		passthrough(&ep, enum.ModelTypeImage, id, e.Passthrough)
		caps.Endpoints = append(caps.Endpoints, ep)
	}
	if len(caps.Endpoints) == 0 {
		caps.Reason = "OpenRouter lists no upstream serving this image model"
	}
	return caps, nil
}

// nanoImage reads NanoGPT's per-model image options. Its endpoint answer
// carries plain values — resolutions as a string list, aspect_ratio as a
// string list, an object, or absent — not OpenRouter's typed parameter
// objects, so every field is read tolerantly: a shape this reader does
// not know is undeclared, never a failed read.
func (s *Service) nanoImage(ctx context.Context, prov *aggregate.Provider, key string, id string) (valueobject.MediaCapabilities, error) {
	path, err := modelPath(id)
	if err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	var body struct {
		Endpoints []struct {
			SupportedParameters json.RawMessage `json:"supported_parameters"`
			Capabilities        json.RawMessage `json:"capabilities"`
		} `json:"endpoints"`
	}
	found, err := s.get(ctx, prov, key, "images/models/"+path+"/endpoints", &body)
	if err != nil || !found || len(body.Endpoints) == 0 {
		return valueobject.MediaCapabilities{Reason: "NanoGPT publishes no image options for this exact model id."}, err
	}
	e := body.Endpoints[0]
	var params, capabilities map[string]json.RawMessage
	_ = json.Unmarshal(e.SupportedParameters, &params)
	_ = json.Unmarshal(e.Capabilities, &capabilities)

	ep := valueobject.MediaEndpoint{Name: "NanoGPT"}
	if resolutions := nanoStrings(params["resolutions"]); len(resolutions) > 0 {
		d := valueobject.MediaOptionDescriptor{
			Key: "resolution", Label: labels["resolution"][0], Kind: valueobject.MediaOptionEnum,
			Values: resolutions, Description: labels["resolution"][1],
		}
		ep.Options = append(ep.Options, d)
	}
	ep.Studio = nanoStudio(params, capabilities)
	return valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{ep}}, nil
}

// nanoStudio builds the call-owned report NanoGPT's plain-value endpoint
// answer supports: aspectRatio, count, and the image reference; size has
// no published shape and stays unknown.
func nanoStudio(params, capabilities map[string]json.RawMessage) valueobject.StudioCapabilities {
	out := valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{
			"size": {Status: valueobject.StudioCapabilityUnknown},
		},
		References: map[string]valueobject.StudioReferenceCapability{},
	}
	if raw, ok := params["aspect_ratio"]; ok {
		if vals := nanoStrings(raw); len(vals) > 0 {
			out.Parameters["aspectRatio"] = valueobject.StudioParameterCapability{
				Status: valueobject.StudioCapabilitySupported,
				Descriptor: valueobject.MediaOptionDescriptor{
					Key: "aspect_ratio", Label: "Aspect ratio", Kind: valueobject.MediaOptionEnum, Values: vals,
				},
			}
		} else {
			out.Parameters["aspectRatio"] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
		}
	} else {
		out.Parameters["aspectRatio"] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	}
	if n, ok := nanoNumber(params["max_output_images"]); ok && n >= 1 {
		max := n
		if max > 4 {
			max = 4
		}
		out.Parameters["count"] = valueobject.StudioParameterCapability{
			Status: valueobject.StudioCapabilitySupported,
			Descriptor: valueobject.MediaOptionDescriptor{
				Key: "n", Label: "Count", Kind: valueobject.MediaOptionInteger,
				Min: new(float64(1)), Max: &max,
			},
		}
	} else {
		out.Parameters["count"] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	maxIn, hasMax := nanoNumber(params["max_input_images"])
	imageToImage, hasI2I := nanoBool(capabilities["image_to_image"])
	switch {
	case hasMax && maxIn >= 1 && maxIn == math.Trunc(maxIn):
		out.References["image"] = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: int(maxIn)}
	case hasI2I && imageToImage:
		out.References["image"] = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported}
	case hasI2I:
		out.References["image"] = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	default:
		out.References["image"] = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	return out
}

// nanoStrings reads a plain string list; any other shape reads as absent.
func nanoStrings(raw json.RawMessage) []string {
	var v []string
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

// nanoNumber reads a plain number; any other shape reads as absent.
func nanoNumber(raw json.RawMessage) (float64, bool) {
	var v float64
	if json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	return v, true
}

// nanoBool reads a plain boolean; any other shape reads as absent.
func nanoBool(raw json.RawMessage) (bool, bool) {
	var v bool
	if json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	return v, true
}

// videoModel is one entry of OpenRouter's video model list. The studio
// evidence fields are per model — the endpoint list only names upstreams —
// and a null or absent list decodes nil while an explicit empty array
// stays a non-nil empty slice, which the report reads as unsupported.
type videoModel struct {
	ID                    string           `json:"id"`
	Seed                  *bool            `json:"seed"`
	Passthrough           []string         `json:"allowed_passthrough_parameters"`
	SupportedResolutions  []string         `json:"supported_resolutions"`
	SupportedAspectRatios []string         `json:"supported_aspect_ratios"`
	SupportedDurations    []float64        `json:"supported_durations"`
	SupportedFrameImages  []string         `json:"supported_frame_images"`
	GenerateAudio         *bool            `json:"generate_audio"`
	InputModalities       []inputModality  `json:"input_modalities"`
	OutputModalities      []outputModality `json:"output_modalities"`
}

func (s *Service) video(ctx context.Context, prov *aggregate.Provider, key string, id string, refresh bool) (valueobject.MediaCapabilities, error) {
	path, err := modelPath(id)
	if err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	list, err := s.videoModels(ctx, prov, key, refresh)
	if err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	vm, ok := list[id]
	if !ok {
		return valueobject.MediaCapabilities{Reason: "OpenRouter lists no video model with this exact id."}, nil
	}
	// The video list describes one serving endpoint per model; the
	// upstreams themselves come from the model's endpoint list.
	var body struct {
		Data struct {
			Endpoints []struct {
				Name string `json:"provider_name"`
				Tag  string `json:"tag"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if _, err := s.get(ctx, prov, key, "models/"+path+"/endpoints", &body); err != nil {
		return valueobject.MediaCapabilities{}, err
	}
	var std []valueobject.MediaOptionDescriptor
	if vm.Seed != nil && *vm.Seed {
		std = append(std, seed)
	}
	studio := videoStudio(vm)
	var caps valueobject.MediaCapabilities
	for _, e := range body.Data.Endpoints[:min(len(body.Data.Endpoints), maxEndpoints)] {
		if e.Tag == "" || slices.ContainsFunc(caps.Endpoints, func(x valueobject.MediaEndpoint) bool { return x.Slug == e.Tag }) {
			continue
		}
		ep := valueobject.MediaEndpoint{Slug: e.Tag, Tag: e.Tag, Name: e.Name, Options: std, Studio: studio}
		passthrough(&ep, enum.ModelTypeVideo, id, vm.Passthrough)
		caps.Endpoints = append(caps.Endpoints, ep)
	}
	if len(caps.Endpoints) == 0 {
		caps.Reason = "OpenRouter publishes no upstream this video model can be pinned to."
	}
	return caps, nil
}

func (s *Service) videoModels(ctx context.Context, prov *aggregate.Provider, key string, refresh bool) (map[string]videoModel, error) {
	cacheKey := prov.ID() + "\x00" + prov.Endpoint()
	s.mu.Lock()
	hit, ok := s.videos[cacheKey]
	s.mu.Unlock()
	if ok && !refresh && s.now().Sub(hit.at) < TTL {
		return hit.models, nil
	}
	var body struct {
		Data []videoModel `json:"data"`
	}
	if _, err := s.get(ctx, prov, key, "videos/models", &body); err != nil {
		return nil, err
	}
	models := make(map[string]videoModel, len(body.Data))
	for _, m := range body.Data {
		models[m.ID] = m
	}
	s.mu.Lock()
	s.videos[cacheKey] = videoList{models: models, at: s.now()}
	s.mu.Unlock()
	return models, nil
}

// get decodes one metadata read into out; found is false on a 404, which
// means the exact id is not published — an answer, not a failure.
func (s *Service) get(ctx context.Context, prov *aggregate.Provider, key string, path string, out any) (found bool, err error) {
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodGet, Path: path, Family: prov.APIFamily(), Limit: bodyLimit, Log: "media.options",
	})
	if err != nil {
		if apperror.As(err).StatusCode() == http.StatusNotFound {
			return false, nil
		}
		return false, apperror.New(502, "could not read the model's generation options", err)
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return false, apperror.New(502, "the provider answered unreadable generation options", err)
	}
	return true, nil
}

// modelPath escapes each segment of a model id; a "." or ".." segment
// would climb out of the models route, so it is refused.
func modelPath(id string) (string, error) {
	segs := strings.Split(id, "/")
	for i, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", apperror.New(400, "invalid model id", fmt.Errorf("model id %q", id))
		}
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/"), nil
}

const untyped = "NusaShell has no verified type for this option, so it is never sent"

// imageToolOwned are the request fields generate_image sets per call;
// a default for them would be a second source of the same value.
var imageToolOwned = map[string]bool{"aspect_ratio": true, "size": true, "n": true, "input_references": true}

// seed is typed here because OpenRouter reports it as a bare
// {"type":"boolean"} support marker while the request takes an integer.
var seed = valueobject.MediaOptionDescriptor{
	Key: "seed", Label: "Seed", Kind: valueobject.MediaOptionInteger, Min: new(float64(0)), Max: new(float64(4294967295)),
	Description: "Repeats a result for the same prompt where the provider supports it.",
}

// labels name the normalized options OpenRouter documents for images.
var labels = map[string][2]string{
	"quality":            {"Quality", "Higher quality takes longer and may cost more."},
	"background":         {"Background", "Transparent needs an output format that keeps alpha, such as PNG or WebP."},
	"output_format":      {"Output format", ""},
	"output_compression": {"Output compression", "Applies to JPEG and WebP output."},
	"resolution":         {"Resolution", "Ignored when a call asks for an exact size."},
	"frame_count":        {"Animation frames", "Applies to GIF output on animation-capable models."},
	"frame_duration_ms":  {"Frame duration (ms)", "Applies to GIF output."},
}

// standard types one normalized option from live metadata: an enum of
// strings or a numeric range. A bare boolean is a support marker, not a
// value type, so only seed — typed above — passes as one.
func standard(key string, p parameter) (valueobject.MediaOptionDescriptor, bool) {
	if key == "seed" {
		return seed, true
	}
	label, desc := labels[key][0], labels[key][1]
	if label == "" {
		label = strings.ToUpper(key[:1]) + strings.ReplaceAll(key[1:], "_", " ")
	}
	d := valueobject.MediaOptionDescriptor{Key: key, Label: label, Description: desc}
	switch p.Type {
	case "enum":
		d.Kind = valueobject.MediaOptionEnum
		for _, raw := range p.Values {
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return d, false
			}
			d.Values = append(d.Values, v)
		}
		return d, len(d.Values) > 0
	case "range":
		d.Kind, d.Min, d.Max = valueobject.MediaOptionInteger, p.Min, p.Max
		for _, b := range []*float64{p.Min, p.Max} {
			if b != nil && *b != float64(int64(*b)) {
				d.Kind = valueobject.MediaOptionNumber
			}
		}
		return d, true
	}
	return d, false
}

// providerOption is a provider-specific option whose value type and
// meaning were verified against the provider's documentation for the
// models it names. Add an entry — with its source — to offer another.
type providerOption struct {
	media  enum.ModelType
	model  string   // model id prefix the option is verified for
	slugs  []string // upstreams that read it
	nest   string   // object the upstream reads options from; "" = none
	option valueobject.MediaOptionDescriptor
}

var registry = []providerOption{
	{
		// platform.openai.com/docs/api-reference/images: moderation "auto" | "low".
		media: enum.ModelTypeImage, model: "openai/gpt-image", slugs: []string{"openai"},
		option: valueobject.MediaOptionDescriptor{
			Key: "moderation", Label: "Moderation", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low"},
			Description: "How strictly OpenAI filters prompts and images. Low is less restrictive than Auto.",
		},
	},
	{
		// openrouter.ai/docs/guides/overview/multimodal/video-generation: Seedance
		// takes watermark directly under its upstream slug (seed or byteplus).
		media: enum.ModelTypeVideo, model: "bytedance/seedance", slugs: []string{"seed", "byteplus"},
		option: valueobject.MediaOptionDescriptor{
			Key: "watermark", Label: "Watermark", Kind: valueobject.MediaOptionBoolean,
			Description: "Whether the provider stamps its watermark on the video.",
		},
	},
	{
		// Same guide: Veo reads its options from a parameters object under
		// google-vertex; negativePrompt is Vertex's text field.
		media: enum.ModelTypeVideo, model: "google/veo", slugs: []string{"google-vertex"}, nest: "parameters",
		option: valueobject.MediaOptionDescriptor{
			Key: "negativePrompt", Label: "Negative prompt", Kind: valueobject.MediaOptionString, MaxLength: 512,
			Description: "What the video should avoid showing.",
		},
	},
}

// passthrough files each provider-specific option the upstream allows:
// typed by the registry, or unavailable with the reason it is not sent.
func passthrough(ep *valueobject.MediaEndpoint, media enum.ModelType, id string, allowed []string) {
	for _, k := range allowed[:min(len(allowed), maxDescriptors)] {
		if ep.Tag == "" {
			ep.Unavailable = append(ep.Unavailable, valueobject.UnavailableMediaOption{Key: k, Reason: "This upstream cannot be pinned, so its options are never sent."})
			continue
		}
		i := slices.IndexFunc(registry, func(r providerOption) bool {
			return r.media == media && strings.HasPrefix(id, r.model) && slices.Contains(r.slugs, ep.Slug) && r.option.Key == k
		})
		if i < 0 {
			ep.Unavailable = append(ep.Unavailable, valueobject.UnavailableMediaOption{Key: k, Reason: untyped})
			continue
		}
		ep.ProviderOptions = append(ep.ProviderOptions, registry[i].option)
		ep.Nest = registry[i].nest
	}
}
