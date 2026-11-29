package coremedia

import (
	"maps"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// WithOptions lays a model's checked generation options onto an
// OpenRouter-shaped JSON body: top-level values beside the call's own
// fields — never over them — and the pin and provider options in the
// provider object. strict forbids falling back to another upstream; the
// video surface never falls back and takes no such field.
func WithOptions(fields map[string]any, o valueobject.MediaRequestOptions, strict bool) map[string]any {
	for k, v := range o.Values {
		if _, taken := fields[k]; !taken {
			fields[k] = v
		}
	}
	if o.Pin == "" {
		return fields
	}
	p := map[string]any{"only": []string{o.Pin}}
	if strict {
		p["allow_fallbacks"] = false
	}
	if len(o.ProviderOptions) > 0 {
		p["options"] = map[string]any{o.Slug: maps.Clone(o.ProviderOptions)}
	}
	fields["provider"] = p
	return fields
}
