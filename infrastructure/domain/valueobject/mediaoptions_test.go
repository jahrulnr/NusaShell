package valueobject

import (
	"math"
	"reflect"
	"slices"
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
		// Numeric kinds with values are a closed decimal allowlist:
		// membership is numeric, and bounds do not widen it.
		"integer listed":        {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4", "6", "8"}}, v: 6.0},
		"integer decimal form":  {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4.0"}}, v: 4.0},
		"integer unlisted":      {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4", "8"}, Min: new(float64(1)), Max: new(float64(10))}, v: 6.0, bad: true},
		"integer listed fract":  {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4"}}, v: 4.5, bad: true},
		"integer listed string": {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4"}}, v: "4", bad: true},
		"number listed":         {d: MediaOptionDescriptor{Kind: MediaOptionNumber, Values: []string{"0.5", "1.5"}}, v: 1.5},
		"number unlisted":       {d: MediaOptionDescriptor{Kind: MediaOptionNumber, Values: []string{"0.5", "1.5"}}, v: 1.0, bad: true},
		"integer NaN":           {d: MediaOptionDescriptor{Kind: MediaOptionInteger}, v: math.NaN(), bad: true},
		"number +Inf":           {d: MediaOptionDescriptor{Kind: MediaOptionNumber}, v: math.Inf(1), bad: true},
		// Allowlist entries are decimal strings: exponent and leading-dot
		// forms count, while hex, underscores, and NaN/Inf spellings —
		// all of which ParseFloat would read — never do.
		"integer exponent":    {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"1e1"}}, v: 10.0},
		"number leading dot":  {d: MediaOptionDescriptor{Kind: MediaOptionNumber, Values: []string{".5"}}, v: 0.5},
		"integer signed":      {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"+4", "-2"}}, v: -2.0},
		"integer hex entry":   {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"0x4"}}, v: 4.0, bad: true},
		"integer underscore":  {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"1_0"}}, v: 10.0, bad: true},
		"integer NaN entry":   {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"NaN"}}, v: 4.0, bad: true},
		"number Inf entry":    {d: MediaOptionDescriptor{Kind: MediaOptionNumber, Values: []string{"+Inf"}}, v: 4.0, bad: true},
		"integer space entry": {d: MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{" 4"}}, v: 4.0, bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.d.Check(tc.v); (err != nil) != tc.bad {
				t.Fatalf("Check(%v) = %v, want bad=%v", tc.v, err, tc.bad)
			}
		})
	}
}

// An unlisted numeric value fails with the allowlist spelled out — the
// same descriptive error an enum member gets.
func TestDescriptorCheckNumericAllowlistMessage(t *testing.T) {
	err := MediaOptionDescriptor{Kind: MediaOptionInteger, Values: []string{"4", "6", "8"}}.Check(5.0)
	if err == nil || err.Error() != "must be one of 4, 6, 8" {
		t.Fatalf("Check(5) = %v, want \"must be one of 4, 6, 8\"", err)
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

// Common narrows numeric options by the same allowlist algebra the
// studio intersection uses: two allowlists share their decimal values in
// the first endpoint's order, an allowlist inside a continuous range —
// in either position — keeps only the listed values inside the bounds,
// continuous bounds still tighten, and an empty result drops the option.
// Sources are never mutated.
func TestCommonNumericAllowlist(t *testing.T) {
	discrete := func(values ...string) MediaOptionDescriptor {
		return MediaOptionDescriptor{Key: "n", Kind: MediaOptionInteger, Values: values}
	}
	continuous := func(min, max float64) MediaOptionDescriptor {
		return MediaOptionDescriptor{Key: "n", Kind: MediaOptionInteger, Min: &min, Max: &max}
	}
	capsWith := func(a, b MediaOptionDescriptor) MediaCapabilities {
		return MediaCapabilities{Endpoints: []MediaEndpoint{
			{Slug: "a", Tag: "a", Options: []MediaOptionDescriptor{a}},
			{Slug: "b", Tag: "b", Options: []MediaOptionDescriptor{b}},
		}}
	}

	got := capsWith(discrete("4", "6", "8"), discrete("8", "6", "10")).Common()
	if len(got) != 1 || !slices.Equal(got[0].Values, []string{"6", "8"}) || got[0].Min != nil {
		t.Errorf("discrete ∩ discrete = %#v — shared values, first endpoint's order", got)
	}
	got = capsWith(discrete("8", "4", "6"), continuous(1, 10)).Common()
	if len(got) != 1 || !slices.Equal(got[0].Values, []string{"8", "4", "6"}) {
		t.Errorf("discrete ∩ continuous = %#v — the discrete endpoint's order", got)
	}
	got = capsWith(continuous(1, 10), discrete("8", "4", "6")).Common()
	if len(got) != 1 || !slices.Equal(got[0].Values, []string{"8", "4", "6"}) {
		t.Errorf("continuous ∩ discrete = %#v — the discrete endpoint's order", got)
	}
	got = capsWith(continuous(1.2, 2.7), continuous(0.5, 3)).Common()
	if len(got) != 1 || got[0].Min == nil || *got[0].Min != 1.2 || got[0].Max == nil || *got[0].Max != 2.7 {
		t.Errorf("continuous tightening = %#v — [1.2,2.7] still holds 2", got)
	}
	if got := capsWith(discrete("4"), discrete("6")).Common(); len(got) != 0 {
		t.Errorf("disjoint allowlists = %#v — the option leaves Common", got)
	}
	if got := capsWith(continuous(1.2, 1.7), continuous(1.2, 1.7)).Common(); len(got) != 0 {
		t.Errorf("integer-empty intersection = %#v — [1.2,1.7] holds no whole number", got)
	}
	// Option descriptors carry no usability gate, so the algebra itself
	// must refuse non-decimal entries: they name no value and drop out.
	if got := capsWith(discrete("0x4", "6"), discrete("6", "8")).Common(); len(got) != 1 ||
		!slices.Equal(got[0].Values, []string{"6"}) {
		t.Errorf("non-decimal entry = %#v — hex names no value and drops", got)
	}

	// Neither source descriptor changed.
	src := capsWith(discrete("4", "6", "8"), discrete("8", "6", "10"))
	src.Common()
	if !slices.Equal(src.Endpoints[0].Options[0].Values, []string{"4", "6", "8"}) ||
		!slices.Equal(src.Endpoints[1].Options[0].Values, []string{"8", "6", "10"}) {
		t.Error("Common mutated a source allowlist")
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
