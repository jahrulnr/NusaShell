package coremediaoption

import (
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// directOption is a generation option a provider without option metadata
// documents for its own models. Its type and values come from that
// documentation, for the model ids it names; the first entry matching a
// model wins per key, so a narrower model list goes first.
type directOption struct {
	host   enum.ProviderHost
	media  enum.ModelType
	models []string // model id prefixes
	option valueobject.MediaOptionDescriptor
}

// directHosts name the providers the catalog below describes.
var directHosts = map[enum.ProviderHost]string{enum.OpenAI: "OpenAI", enum.XAI: "xAI", enum.ChatGPT: "ChatGPT plan"}

var gptImage = []string{"gpt-image-", "chatgpt-image-"}

var catalog = []directOption{
	// developers.openai.com/api/reference/resources/images (30 Nov 2026):
	// the same fields on generations and edits for every GPT Image model;
	// xhigh and max only on the 2.5 sunburst and flare models.
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: []string{"gpt-image-2.5-sunburst", "gpt-image-2.5-flare"}, option: valueobject.MediaOptionDescriptor{
		Key: "quality", Label: "Quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low", "medium", "high", "xhigh", "max"},
		Description: "Higher quality takes longer and costs more.",
	}},
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "quality", Label: "Quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low", "medium", "high"},
		Description: "Higher quality takes longer and costs more.",
	}},
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "background", Label: "Background", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "opaque", "transparent"},
		Description: "Transparent needs PNG or WebP output.",
	}},
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "moderation", Label: "Moderation", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low"},
		Description: "How strictly OpenAI filters prompts and images. Low is less restrictive than Auto.",
	}},
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		// gif and svg also exist but need preview access or an svg object.
		Key: "output_format", Label: "Output format", Kind: valueobject.MediaOptionEnum, Values: []string{"png", "jpeg", "webp"},
	}},
	{host: enum.OpenAI, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "output_compression", Label: "Output compression", Kind: valueobject.MediaOptionInteger, Min: new(float64(0)), Max: new(float64(100)),
		Description: "Applies to JPEG and WebP output.",
	}},

	// assets/skills/ai-provider-integration/references/codex/images.md
	// (15 Dec 2026): the Codex images DTO takes background, quality, and
	// size — no output_format, compression, or moderation.
	{host: enum.ChatGPT, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "quality", Label: "Quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low", "medium", "high"},
		Description: "Higher quality takes longer and uses more of the plan.",
	}},
	{host: enum.ChatGPT, media: enum.ModelTypeImage, models: gptImage, option: valueobject.MediaOptionDescriptor{
		Key: "background", Label: "Background", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "opaque", "transparent"},
	}},

	// docs.x.ai/developers/model-capabilities/images/generation (30 Nov
	// 2026): resolution is the request's own field; quality is documented
	// for grok-imagine-image-2.0 only.
	{host: enum.XAI, media: enum.ModelTypeImage, models: []string{"grok-imagine-image"}, option: valueobject.MediaOptionDescriptor{
		Key: "resolution", Label: "Resolution", Kind: valueobject.MediaOptionEnum, Values: []string{"1k", "2k"},
		Description: "Ignored when a call asks for a size.",
	}},
	{host: enum.XAI, media: enum.ModelTypeImage, models: []string{"grok-imagine-image-2"}, option: valueobject.MediaOptionDescriptor{
		Key: "quality", Label: "Quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low", "medium"},
		Description: "Auto is low for new images and medium for edits.",
	}},
}

// direct answers a direct provider's options from the catalog: one
// implicit endpoint, or the reason there is nothing to set.
func direct(host enum.ProviderHost, media enum.ModelType, id string) valueobject.MediaCapabilities {
	var ep valueobject.MediaEndpoint
	for _, o := range catalog {
		if o.host != host || o.media != media || !slices.ContainsFunc(o.models, func(p string) bool { return strings.HasPrefix(id, p) }) {
			continue
		}
		if !slices.ContainsFunc(ep.Options, func(d valueobject.MediaOptionDescriptor) bool { return d.Key == o.option.Key }) {
			ep.Options = append(ep.Options, o.option)
		}
	}
	ep.Studio = studioReport(host, media, id)
	if len(ep.Options) == 0 {
		return valueobject.MediaCapabilities{Reason: "NusaShell knows no generation option " + directHosts[host] + " documents for this model."}
	}
	ep.Name = directHosts[host]
	return valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{ep}}
}

// studioModels are the exact OpenAI image model ids whose call-owned
// capability report is verified — evidence for these ids only, never a
// family or prefix guess. Any other host, media, or id answers the zero
// report: every capability unknown.
var studioModels = []string{
	"gpt-image-2.6-flare",
	"gpt-image-2.6-sunburst",
	"gpt-image-2.5-sunburst",
	"gpt-image-2.5-sunburst-2026-09-08",
	"gpt-image-2.5-flare",
	"gpt-image-2.5-flare-2026-09-08",
}

// studioReport is the verified capability evidence for the listed models —
// the safe common subset their calls take: the size enum and the 1–4 image
// count, plus image references up to 16. Everything else stays unknown
// rather than claimed.
func studioReport(host enum.ProviderHost, media enum.ModelType, id string) valueobject.StudioCapabilities {
	if host != enum.OpenAI || media != enum.ModelTypeImage || !slices.Contains(studioModels, id) {
		return valueobject.StudioCapabilities{}
	}
	return valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{
			"size": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "size", Label: "Size", Kind: valueobject.MediaOptionEnum,
				Values: []string{"1024x1024", "1536x1024", "1024x1536"},
			}},
			"count": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "n", Label: "Count", Kind: valueobject.MediaOptionInteger,
				Min: new(float64(1)), Max: new(float64(4)),
			}},
		},
		References: map[string]valueobject.StudioReferenceCapability{
			"image": {Status: valueobject.StudioCapabilitySupported, MaxCount: 16},
		},
	}
}
