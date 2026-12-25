package provider

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A PUT's mediaOptions reach the use case typed; the read projects them
// back, and a model without options carries no field at all.
func TestMediaOptionsRoundTrip(t *testing.T) {
	saved, _ := valueobject.NewMediaOptions("openai", map[string]any{"quality": "high"},
		map[string]map[string]any{"openai": {"moderation": "low"}})
	img, _ := entity.NewModel("openai/gpt-image-2")
	img.SetMediaOptions(saved)
	plain, _ := entity.NewModel("plain")
	w := &fakeWriter{}
	r := router(Deps{Reads: &fakeReader{infos: []appprovider.ProviderInfo{
		{ID: "or", Endpoint: "https://openrouter.ai/api/v1", Models: []entity.Model{img, plain}},
	}}, Writes: w})

	rec := doJSON(r, "PUT", "/api/providers/or", `{"style":"completion","endpoint":"https://openrouter.ai/api/v1","models":[
		{"id":"openai/gpt-image-2","mediaOptions":{"endpoint":"openai","options":{"quality":"high","seed":7},"providerOptions":{"openai":{"moderation":"low"}}}},
		{"id":"plain"}]}`)
	if rec.Code != 200 {
		t.Fatalf("PUT %d: %s", rec.Code, rec.Body)
	}
	in := w.lastInput.Models[0].MediaOptions
	if in.Endpoint() != "openai" || in.Values()["seed"] != 7.0 || in.ProviderOptions()["openai"]["moderation"] != "low" {
		t.Errorf("input %#v", in)
	}
	if !w.lastInput.Models[1].MediaOptions.IsZero() {
		t.Error("an absent mediaOptions did not clear")
	}
	var doc struct {
		Models []map[string]any `json:"models"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	want := map[string]any{"endpoint": "openai", "options": map[string]any{"quality": "high"},
		"providerOptions": map[string]any{"openai": map[string]any{"moderation": "low"}}}
	if !reflect.DeepEqual(doc.Models[0]["mediaOptions"], want) {
		t.Errorf("read %v", doc.Models[0]["mediaOptions"])
	}
	if _, ok := doc.Models[1]["mediaOptions"]; ok {
		t.Error("a model without options projected the field")
	}

	for name, body := range map[string]string{
		"null value":   `{"options":{"quality":null}}`,
		"object value": `{"providerOptions":{"recraft":{"controls":{"colors":[]}}}}`,
		"unknown key":  `{"options":{},"extra":1}`,
		"dot slug":     `{"endpoint":"../x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := doJSON(r, "PUT", "/api/providers/or", `{"style":"completion","endpoint":"https://x","models":[{"id":"m","mediaOptions":`+body+`}]}`)
			if rec.Code != 400 {
				t.Errorf("want 400, got %d: %s", rec.Code, rec.Body)
			}
		})
	}
}

type fakeMedia struct {
	caps    valueobject.MediaCapabilities
	err     error
	refresh bool
}

func (f *fakeMedia) Capabilities(_ context.Context, _, _ string, refresh bool) (enum.ModelType, valueobject.MediaCapabilities, error) {
	f.refresh = refresh
	return enum.ModelTypeImage, f.caps, f.err
}

func TestMediaCapabilitiesRoute(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	media := &fakeMedia{caps: valueobject.MediaCapabilities{Aggregated: true, FetchedAt: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
		Endpoints: []valueobject.MediaEndpoint{
			{Slug: "openai", Tag: "openai", Name: "OpenAI",
				Options:         []valueobject.MediaOptionDescriptor{{Key: "quality", Label: "Quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "high"}}, {Key: "output_compression", Kind: valueobject.MediaOptionInteger, Min: f(0), Max: f(100)}},
				ProviderOptions: []valueobject.MediaOptionDescriptor{{Key: "moderation", Label: "Moderation", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "low"}}},
				Unavailable:     []valueobject.UnavailableMediaOption{{Key: "complexity", Reason: "untyped"}}},
			{Slug: "google-ai-studio", Name: "AI Studio", Options: []valueobject.MediaOptionDescriptor{{Key: "quality", Kind: valueobject.MediaOptionEnum, Values: []string{"high"}}}},
		}}}
	r := router(Deps{Reads: &fakeReader{}, Media: media})
	read := func(path string) (int, map[string]any) {
		rec := do(r, "GET", path)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, out := read("/api/providers/or/media-capabilities?model=openai%2Fgpt-image-2")
	if code != 200 || out["status"] != "ready" || out["fetchedAt"] != "2026-11-30T00:00:00Z" {
		t.Fatalf("%d %v", code, out)
	}
	opts := out["options"].([]any)
	if len(opts) != 1 || !reflect.DeepEqual(opts[0].(map[string]any)["values"], []any{"high"}) {
		t.Errorf("automatic options %v — only what every upstream takes", opts)
	}
	if len(out["providerOptions"].([]any)) != 0 {
		t.Error("automatic answered provider options")
	}
	eps := out["endpoints"].([]any)
	if eps[1].(map[string]any)["pinnable"] != false {
		t.Errorf("endpoints %v", eps)
	}

	code, out = read("/api/providers/or/media-capabilities?model=openai%2Fgpt-image-2&endpoint=openai&refresh=true")
	if code != 200 || !media.refresh || len(out["options"].([]any)) != 2 ||
		out["providerOptions"].([]any)[0].(map[string]any)["key"] != "moderation" ||
		out["unavailable"].([]any)[0].(map[string]any)["key"] != "complexity" {
		t.Errorf("pinned %d %v", code, out)
	}
	if c := out["options"].([]any)[1].(map[string]any); c["type"] != "integer" || c["max"] != 100.0 {
		t.Errorf("range descriptor %v", c)
	}

	if _, out = read("/api/providers/or/media-capabilities?model=m&endpoint=bedrock"); out["status"] != "endpoint_unavailable" {
		t.Errorf("gone endpoint %v", out)
	}
	media.caps = valueobject.MediaCapabilities{Reason: "direct provider"}
	if _, out = read("/api/providers/or/media-capabilities?model=m"); out["status"] != "unsupported" || out["reason"] != "direct provider" {
		t.Errorf("unsupported %v", out)
	}
	media.err = apperror.New(502, "could not read the model's generation options", nil)
	if code, _ = read("/api/providers/or/media-capabilities?model=m"); code != 502 {
		t.Errorf("read failure answered %d", code)
	}
	if code, out = read("/api/providers/or/media-capabilities"); code != 400 || !strings.Contains(out["detail"].(string)+out["title"].(string), "model") {
		t.Errorf("missing model %d %v", code, out)
	}
	if rec := do(router(Deps{Reads: &fakeReader{}}), "GET", "/api/providers/or/media-capabilities?model=m"); rec.Code != 404 {
		t.Errorf("route mounted without a media service: %d", rec.Code)
	}
}

// The studio block always carries every call-owned key: supported entries
// bring their descriptor or maxCount, everything else is status-only
// unknown. A selection the provider does not serve — a gone endpoint, an
// unsupported model — reports all unknown, as does an automatic route
// whose endpoints carry no intersecting evidence.
func TestMediaCapabilitiesStudio(t *testing.T) {
	one := 1.0
	four := 4.0
	studio := valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{
			"size": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "size", Label: "Size", Kind: valueobject.MediaOptionEnum,
				Values: []string{"1024x1024", "1536x1024", "1024x1536"},
			}},
			"count": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
				Key: "n", Label: "Count", Kind: valueobject.MediaOptionInteger, Min: &one, Max: &four,
			}},
		},
		References: map[string]valueobject.StudioReferenceCapability{
			"image": {Status: valueobject.StudioCapabilitySupported, MaxCount: 16},
		},
	}
	media := &fakeMedia{caps: valueobject.MediaCapabilities{
		Endpoints: []valueobject.MediaEndpoint{{Name: "OpenAI", Studio: studio}}, // the direct source's one implicit endpoint
		FetchedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC),
	}}
	r := router(Deps{Reads: &fakeReader{}, Media: media})
	read := func(path string) (int, map[string]any) {
		rec := do(r, "GET", path)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	assertAllUnknown := func(t *testing.T, out map[string]any) {
		t.Helper()
		params := out["studio"].(map[string]any)["parameters"].(map[string]any)
		refs := out["studio"].(map[string]any)["references"].(map[string]any)
		for _, key := range []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"} {
			p, ok := params[key].(map[string]any)
			if !ok || p["status"] != "unknown" || len(p) != 1 {
				t.Errorf("parameters.%s = %v, want status-only unknown", key, params[key])
			}
		}
		for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
			r, ok := refs[key].(map[string]any)
			if !ok || r["status"] != "unknown" || len(r) != 1 {
				t.Errorf("references.%s = %v, want status-only unknown", key, refs[key])
			}
		}
	}

	code, out := read("/api/providers/or/media-capabilities?model=gpt-image-2.5-sunburst")
	if code != 200 || out["status"] != "ready" {
		t.Fatalf("%d %v", code, out)
	}
	studioOut := out["studio"].(map[string]any)
	params := studioOut["parameters"].(map[string]any)
	if len(params) != 6 {
		t.Fatalf("parameters %v — all six keys always present", params)
	}
	size := params["size"].(map[string]any)
	if size["status"] != "supported" {
		t.Fatalf("size = %v", size)
	}
	desc := size["descriptor"].(map[string]any)
	if desc["key"] != "size" || desc["label"] != "Size" || desc["type"] != "enum" ||
		!reflect.DeepEqual(desc["values"], []any{"1024x1024", "1536x1024", "1024x1536"}) {
		t.Errorf("size descriptor %v", desc)
	}
	count := params["count"].(map[string]any)["descriptor"].(map[string]any)
	if count["key"] != "n" || count["type"] != "integer" || count["min"] != 1.0 || count["max"] != 4.0 {
		t.Errorf("count descriptor %v", count)
	}
	for _, key := range []string{"aspectRatio", "resolution", "duration", "generateAudio"} {
		p := params[key].(map[string]any)
		if p["status"] != "unknown" || len(p) != 1 {
			t.Errorf("parameters.%s = %v, want status-only unknown", key, p)
		}
	}
	refs := studioOut["references"].(map[string]any)
	if len(refs) != 4 {
		t.Fatalf("references %v — all four keys always present", refs)
	}
	img := refs["image"].(map[string]any)
	if img["status"] != "supported" || img["maxCount"] != float64(16) || len(img) != 2 {
		t.Errorf("image reference %v", img)
	}
	for _, key := range []string{"firstFrame", "lastFrame", "audio"} {
		r := refs[key].(map[string]any)
		if r["status"] != "unknown" || len(r) != 1 {
			t.Errorf("references.%s = %v, want status-only unknown", key, r)
		}
	}

	// A gone endpoint serves nothing: every studio field is unknown.
	if _, out = read("/api/providers/or/media-capabilities?model=m&endpoint=bedrock"); out["status"] != "endpoint_unavailable" {
		t.Fatalf("gone endpoint %v", out)
	}
	assertAllUnknown(t, out)

	// An automatic route intersects every endpoint's evidence; endpoints
	// carrying none intersect to all unknown.
	media.caps.Aggregated = true
	media.caps.Endpoints = []valueobject.MediaEndpoint{{Slug: "openai", Tag: "openai"}}
	if _, out = read("/api/providers/or/media-capabilities?model=m"); out["status"] != "ready" {
		t.Fatalf("aggregated %v", out)
	}
	assertAllUnknown(t, out)

	// A resolved endpoint serves its own report — the same answer
	// StudioForEndpoint gives.
	media.caps = valueobject.MediaCapabilities{
		Endpoints: []valueobject.MediaEndpoint{
			{Slug: "a", Name: "A", Tag: "a", Studio: studio},
			{Slug: "b", Name: "B", Tag: "b"},
		},
		FetchedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC),
	}
	if _, out = read("/api/providers/or/media-capabilities?model=m&endpoint=a"); out["status"] != "ready" {
		t.Fatalf("resolved endpoint %v", out)
	}
	if got := out["studio"].(map[string]any)["parameters"].(map[string]any)["size"].(map[string]any); got["status"] != "supported" {
		t.Fatalf("resolved endpoint studio = %v", got)
	}
	if _, out = read("/api/providers/or/media-capabilities?model=m&endpoint=zzz"); out["status"] != "endpoint_unavailable" {
		t.Fatalf("unresolved endpoint %v", out)
	}
	assertAllUnknown(t, out)

	// And a model the provider serves no options for claims nothing either.
	media.caps = valueobject.MediaCapabilities{Reason: "direct provider"}
	if _, out = read("/api/providers/or/media-capabilities?model=m"); out["status"] != "unsupported" {
		t.Fatalf("unsupported %v", out)
	}
	assertAllUnknown(t, out)
}

// The aggregator crosses both ways as its enum string; the use case owns
// the check, so any string reaches it typed.
func TestAggregatorField(t *testing.T) {
	w := &fakeWriter{}
	r := router(Deps{Reads: &fakeReader{infos: []appprovider.ProviderInfo{
		{ID: "nine", Endpoint: "http://localhost:20128/v1", Aggregator: enum.AggregatorNineRouter},
	}}, Writes: w})
	rec := doJSON(r, "PUT", "/api/providers/nine", `{"style":"completion","endpoint":"http://localhost:20128/v1","aggregator":"9router"}`)
	if rec.Code != 200 || w.lastInput.Aggregator != enum.AggregatorNineRouter {
		t.Fatalf("PUT %d %q: %s", rec.Code, w.lastInput.Aggregator, rec.Body)
	}
	var doc map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	if doc["aggregator"] != "9router" {
		t.Errorf("read %v", doc["aggregator"])
	}
	doJSON(r, "PUT", "/api/providers/nine", `{"style":"completion","endpoint":"http://localhost:20128/v1"}`)
	if w.lastInput.Aggregator != enum.AggregatorNone {
		t.Errorf("an absent aggregator reached the use case as %q", w.lastInput.Aggregator)
	}
}

// One model's options are written alone: the model id rides the query (it
// may hold "/"), the body is the model's mediaOptions object, an empty one
// clears them, and the answer is what was stored.
func TestPutMediaOptionsRoute(t *testing.T) {
	w := &fakeWriter{}
	r := router(Deps{Reads: &fakeReader{}, Writes: w})
	rec := doJSON(r, "PUT", "/api/providers/oa/media-options?model=openai%2Ftts-1", `{"options":{"voice":"nova","speed":1.25}}`)
	if rec.Code != 200 {
		t.Fatalf("PUT %d: %s", rec.Code, rec.Body)
	}
	if w.media.provider != "oa" || w.media.model != "openai/tts-1" || w.media.opts.Values()["voice"] != "nova" || w.media.opts.Values()["speed"] != 1.25 {
		t.Errorf("use case got %+v", w.media)
	}
	var out struct {
		MediaOptions map[string]any `json:"mediaOptions"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.MediaOptions["options"].(map[string]any)["voice"] != "nova" {
		t.Errorf("answer %s", rec.Body)
	}

	rec = doJSON(r, "PUT", "/api/providers/oa/media-options?model=m", `{}`)
	if rec.Code != 200 || !w.media.opts.IsZero() || !strings.Contains(rec.Body.String(), `"mediaOptions":null`) {
		t.Errorf("clear: %d %s %+v", rec.Code, rec.Body, w.media.opts)
	}
	for name, path := range map[string]string{"no model": "/api/providers/oa/media-options"} {
		if rec := doJSON(r, "PUT", path, `{}`); rec.Code != 400 {
			t.Errorf("%s: want 400, got %d", name, rec.Code)
		}
	}
	if rec := doJSON(r, "PUT", "/api/providers/oa/media-options?model=m", `{"options":{"voice":null}}`); rec.Code != 400 {
		t.Errorf("null value: want 400, got %d", rec.Code)
	}
	w.err = apperror.New(404, "provider oa has no model m", nil)
	if rec := doJSON(r, "PUT", "/api/providers/oa/media-options?model=m", `{}`); rec.Code != 404 {
		t.Errorf("unknown model: want 404, got %d", rec.Code)
	}
}
