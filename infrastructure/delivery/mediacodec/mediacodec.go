// Package mediacodec holds the delivery-owned JSON shapes for studio and
// media-model generation settings. HTTP and WebSocket boundaries share them
// so one contract has one decoder.
package mediacodec

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Options is a media model's generation defaults on the wire: the upstream
// pin, top-level values, and provider options per exact upstream slug.
// The key is `options` because that is the Settings → Models contract.
type Options struct {
	Endpoint        string                    `json:"endpoint"`
	Options         map[string]any            `json:"options"`
	ProviderOptions map[string]map[string]any `json:"providerOptions"`
}

// Value validates and converts the wire shape.
func (o Options) Value() (valueobject.MediaOptions, error) {
	return valueobject.NewMediaOptions(o.Endpoint, o.Options, o.ProviderOptions)
}

// EncodeOptions projects options; zero means absent on the wire.
func EncodeOptions(o valueobject.MediaOptions) *Options {
	if o.IsZero() {
		return nil
	}
	out := &Options{Endpoint: o.Endpoint(), Options: o.Values(), ProviderOptions: o.ProviderOptions()}
	if out.Options == nil {
		out.Options = map[string]any{}
	}
	if out.ProviderOptions == nil {
		out.ProviderOptions = map[string]map[string]any{}
	}
	return out
}

// Params is a studio room's call-owned request fields on the wire. A null
// or absent generateAudio means the model's default.
type Params struct {
	AspectRatio   string `json:"aspectRatio"`
	Size          string `json:"size"`
	Resolution    string `json:"resolution"`
	Count         int    `json:"count"`
	Duration      int    `json:"duration"`
	GenerateAudio *bool  `json:"generateAudio"`
}

// Value validates and converts the wire shape.
func (p Params) Value() (valueobject.StudioParams, error) {
	return valueobject.NewStudioParams(p.AspectRatio, p.Size, p.Resolution, p.Count, p.Duration, p.GenerateAudio)
}

// EncodeParams projects params; zero means absent on the wire.
func EncodeParams(p valueobject.StudioParams) *Params {
	if p.IsZero() {
		return nil
	}
	return &Params{
		AspectRatio: p.AspectRatio(), Size: p.Size(), Resolution: p.Resolution(),
		Count: p.Count(), Duration: p.Duration(), GenerateAudio: p.GenerateAudio(),
	}
}
