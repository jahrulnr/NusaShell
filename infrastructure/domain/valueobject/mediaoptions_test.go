package valueobject

import (
	"reflect"
	"strings"
	"testing"
)

func TestNewMediaOptionsKeepsScalarsAndRefusesTheRest(t *testing.T) {
	o, err := NewMediaOptions("google-vertex/us", map[string]any{"quality": "high", "seed": 7, "transparent": false},
		map[string]map[string]any{"openai": {"moderation": "low"}, "seed": {}})
	if err != nil {
		t.Fatal(err)
	}
	if o.Endpoint() != "google-vertex/us" {
		t.Errorf("endpoint %q: a slug with / is one opaque key", o.Endpoint())
	}
	if got := o.Values(); !reflect.DeepEqual(got, map[string]any{"quality": "high", "seed": 7.0, "transparent": false}) {
		t.Errorf("values %#v: numbers are held as JSON numbers, false stays present", got)
	}
	if got := o.ProviderOptions(); !reflect.DeepEqual(got, map[string]map[string]any{"openai": {"moderation": "low"}}) {
		t.Errorf("provider options %#v: an empty slug set says nothing and is dropped", got)
	}

	for name, tc := range map[string]struct {
		endpoint string
		values   map[string]any
		po       map[string]map[string]any
		want     string
	}{
		"null":         {values: map[string]any{"quality": nil}, want: "null"},
		"object":       {values: map[string]any{"controls": map[string]any{"a": 1}}, want: "not a string"},
		"array":        {values: map[string]any{"fonts": []any{"x"}}, want: "not a string"},
		"bad key":      {values: map[string]any{"a.b": "x"}, want: "not an option key"},
		"control char": {values: map[string]any{"p": "a\nb"}, want: "control"},
		"long string":  {values: map[string]any{"p": strings.Repeat("x", MediaOptionMaxString+1)}, want: "longer"},
		"dot segment":  {endpoint: "google/../x", want: "dot segment"},
		"empty seg":    {po: map[string]map[string]any{"a//b": {"k": true}}, want: "empty or dot"},
		"space slug":   {endpoint: "open ai", want: "holds"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewMediaOptions(tc.endpoint, tc.values, tc.po)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}

	many := map[string]any{}
	for i := range MediaOptionsMaxValues + 1 {
		many["k"+strings.Repeat("a", i)] = true
	}
	if _, err := NewMediaOptions("", many, nil); err == nil {
		t.Error("more values than the bound were accepted")
	}
}

func TestDescriptorCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		d   MediaOptionDescriptor
		v   any
		bad bool
	}{
		"enum member":      {d: MediaOptionDescriptor{Kind: MediaOptionEnum, Values: []string{"auto", "low"}}, v: "auto"},
		"enum outsider":    {d: MediaOptionDescriptor{Kind: MediaOptionEnum, Values: []string{"auto", "low"}}, v: "high", bad: true},
		"enum non-string":  {d: MediaOptionDescriptor{Kind: MediaOptionEnum, Values: []string{"1"}}, v: 1.0, bad: true},
		"bool false":       {d: MediaOptionDescriptor{Kind: MediaOptionBoolean}, v: false},
		"bool as string":   {d: MediaOptionDescriptor{Kind: MediaOptionBoolean}, v: "false", bad: true},
		"integer in range": {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Min: new(float64(0)), Max: new(float64(100))}, v: 0.0},
		"integer fraction": {d: MediaOptionDescriptor{Kind: MediaOptionInteger}, v: 1.5, bad: true},
		"integer above":    {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Max: new(float64(100))}, v: 101.0, bad: true},
		"number fraction":  {d: MediaOptionDescriptor{Kind: MediaOptionNumber, Min: new(1.5), Max: new(float64(3))}, v: 2.25},
		"string limit":     {d: MediaOptionDescriptor{Kind: MediaOptionString, MaxLength: 3}, v: "abcd", bad: true},
		"unknown kind":     {d: MediaOptionDescriptor{Kind: "object"}, v: "x", bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.d.Check(tc.v); (err != nil) != tc.bad {
				t.Fatalf("Check(%v) = %v, want bad=%v", tc.v, err, tc.bad)
			}
		})
	}
}

var (
	moderation = MediaOptionDescriptor{Key: "moderation", Kind: MediaOptionEnum, Values: []string{"auto", "low"}}
	quality    = MediaOptionDescriptor{Key: "quality", Kind: MediaOptionEnum, Values: []string{"auto", "low", "high"}}
	compress   = MediaOptionDescriptor{Key: "output_compression", Kind: MediaOptionInteger, Min: new(float64(0)), Max: new(float64(100))}
)

func caps() MediaCapabilities {
	return MediaCapabilities{Aggregated: true, Endpoints: []MediaEndpoint{
		{Slug: "openai", Tag: "openai", Options: []MediaOptionDescriptor{quality, compress},
			ProviderOptions: []MediaOptionDescriptor{moderation},
			Unavailable:     []UnavailableMediaOption{{Key: "complexity", Reason: "has no verified type"}}},
		{Slug: "azure", Tag: "azure", Options: []MediaOptionDescriptor{
			{Key: "quality", Kind: MediaOptionEnum, Values: []string{"high", "auto"}},
			{Key: "output_compression", Kind: MediaOptionInteger, Min: new(float64(10)), Max: new(float64(90))},
		}},
		{Slug: "google-vertex/us", Tag: "", Name: "unpinnable"},
	}}
}

func TestCommonNarrowsToEveryEndpoint(t *testing.T) {
	c := caps()
	c.Endpoints = c.Endpoints[:2]
	got := c.Common()
	if len(got) != 2 || !reflect.DeepEqual(got[0].Values, []string{"auto", "high"}) {
		t.Fatalf("common %#v: enum keeps only members every endpoint takes", got)
	}
	if *got[1].Min != 10 || *got[1].Max != 90 {
		t.Errorf("range [%v,%v]: bounds tighten to the narrowest", *got[1].Min, *got[1].Max)
	}
	if !reflect.DeepEqual(c.Endpoints[0].Options[0].Values, []string{"auto", "low", "high"}) {
		t.Error("Common changed the endpoint's own descriptor")
	}
	c.Endpoints = append(c.Endpoints, MediaEndpoint{Slug: "x", Tag: "x"})
	if got := c.Common(); len(got) != 0 {
		t.Errorf("common %#v: an endpoint without the option removes it", got)
	}
}

func TestApply(t *testing.T) {
	opts := func(endpoint string, values map[string]any, po map[string]map[string]any) MediaOptions {
		t.Helper()
		o, err := NewMediaOptions(endpoint, values, po)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	c := caps()
	c.Endpoints = c.Endpoints[:2]

	got, err := c.Apply(MediaOptions{})
	if err != nil || !got.IsZero() {
		t.Fatalf("zero options: %#v %v — nothing to send, nothing to check", got, err)
	}

	got, err = c.Apply(opts("openai", map[string]any{"quality": "auto"}, map[string]map[string]any{
		"openai": {"moderation": "low"}, "azure": {"dormant": true},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := MediaRequestOptions{Pin: "openai", Slug: "openai", Values: map[string]any{"quality": "auto"},
		ProviderOptions: map[string]any{"moderation": "low"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pinned: %#v, want %#v — explicit auto is sent, another slug's set is not", got, want)
	}

	got, err = c.Apply(opts("", map[string]any{"quality": "high"}, map[string]map[string]any{"openai": {"moderation": "low"}}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Pin != "" || got.ProviderOptions != nil || got.Values["quality"] != "high" {
		t.Errorf("automatic: %#v — common values only, provider options stay saved and unsent", got)
	}

	for name, tc := range map[string]struct {
		o    MediaOptions
		want []string
	}{
		"not common":      {opts("", map[string]any{"quality": "low"}, nil), []string{"options.quality must be one of auto, high"}},
		"unknown":         {opts("openai", nil, map[string]map[string]any{"openai": {"steps": 4.0}}), []string{"providerOptions.openai.steps is not an option endpoint openai takes"}},
		"unavailable":     {opts("openai", nil, map[string]map[string]any{"openai": {"complexity": "high"}}), []string{"complexity has no verified type"}},
		"bad value":       {opts("openai", map[string]any{"output_compression": 101.0}, nil), []string{"must be within [0, 100]"}},
		"endpoint gone":   {opts("bedrock", nil, nil), []string{"endpoint bedrock no longer serves"}},
		"every violation": {opts("openai", map[string]any{"quality": 1.0, "x": true}, nil), []string{"options.quality", "options.x"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := c.Apply(tc.o)
			if err == nil {
				t.Fatalf("sent %#v; want a refusal", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err %q, want %q", err, w)
				}
			}
		})
	}

	if _, err := caps().Apply(opts("google-vertex/us", nil, nil)); err == nil || !strings.Contains(err.Error(), "cannot be pinned") {
		t.Errorf("unpinnable endpoint: %v", err)
	}
	if _, err := (MediaCapabilities{Reason: "direct"}).Apply(opts("", map[string]any{"quality": "high"}, nil)); err == nil || !strings.Contains(err.Error(), "direct") {
		t.Errorf("no endpoints: %v — the reason no option can be sent", err)
	}

	nested := MediaCapabilities{Aggregated: true, Endpoints: []MediaEndpoint{{Slug: "google-vertex", Tag: "google-vertex", Nest: "parameters",
		ProviderOptions: []MediaOptionDescriptor{{Key: "negativePrompt", Kind: MediaOptionString}}}}}
	got, err = nested.Apply(opts("google-vertex", nil, map[string]map[string]any{"google-vertex": {"negativePrompt": "blur"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ProviderOptions, map[string]any{"parameters": map[string]any{"negativePrompt": "blur"}}) {
		t.Errorf("nested: %#v", got.ProviderOptions)
	}
}

func TestApplyDirectRejectsProviderOptions(t *testing.T) {
	o, err := NewMediaOptions("", nil, map[string]map[string]any{"openai": {"moderation": "low"}})
	if err != nil {
		t.Fatal(err)
	}
	c := MediaCapabilities{Endpoints: []MediaEndpoint{{Slug: "", Options: []MediaOptionDescriptor{quality}}}}
	if _, err := c.Apply(o); err == nil || !strings.Contains(err.Error(), "providerOptions.openai cannot be sent") {
		t.Fatalf("err %v: direct provider options must fail closed, not drop silently", err)
	}
}
