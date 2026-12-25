package valueobject

import (
	"maps"
	"reflect"
	"slices"
	"testing"
)

// An absent report, a missing key, and a status this build does not know all
// answer unknown — for parameters and references alike. Unknown is never
// upgraded to a claim, and keys outside the accepted sets never resolve even
// when the report carries them.
func TestStudioCapabilitiesUnknownByDefault(t *testing.T) {
	var zero StudioCapabilities
	for _, key := range []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"} {
		if got := zero.Parameter(key); got.Status != StudioCapabilityUnknown {
			t.Fatalf("Parameter(%q) on an empty report = %+v, want unknown", key, got)
		}
	}
	for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
		if got := zero.Reference(key); got.Status != StudioCapabilityUnknown {
			t.Fatalf("Reference(%q) on an empty report = %+v, want unknown", key, got)
		}
	}

	caps := StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			// Not accepted keys: case and names outside the call-owned set.
			"AspectRatio": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "aspect_ratio", Kind: MediaOptionString}},
			"prompt":      {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "prompt", Kind: MediaOptionString}},
			"":            {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "x", Kind: MediaOptionString}},
		},
		References: map[string]StudioReferenceCapability{
			"Image": {Status: StudioCapabilitySupported, MaxCount: 2},
			"":      {Status: StudioCapabilitySupported, MaxCount: 1},
		},
	}
	for _, key := range []string{"AspectRatio", "prompt", "", "seed", "negativePrompt"} {
		if got := caps.Parameter(key); got.Status != StudioCapabilityUnknown {
			t.Fatalf("Parameter(%q) = %+v, want unknown for an unaccepted key", key, got)
		}
	}
	for _, key := range []string{"Image", "", "mask", "style"} {
		if got := caps.Reference(key); got.Status != StudioCapabilityUnknown {
			t.Fatalf("Reference(%q) = %+v, want unknown for an unaccepted key", key, got)
		}
	}
}

// A missing entry, the zero status, an explicit unknown, and a status this
// build does not recognize all answer unknown — and the answer carries no
// descriptor or count, so nothing downstream can read a claim out of it.
func TestStudioCapabilitiesStatusGate(t *testing.T) {
	caps := StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			"size":       {}, // zero status
			"count":      {Status: "maybe"},
			"duration":   {Status: StudioCapabilityUnknown},
			"resolution": {Status: StudioCapabilityUnsupported},
		},
		References: map[string]StudioReferenceCapability{
			"image":      {},
			"firstFrame": {Status: "maybe"},
			"lastFrame":  {Status: StudioCapabilityUnknown},
			"audio":      {Status: StudioCapabilityUnsupported, MaxCount: 4},
		},
	}
	for _, key := range []string{"size", "count", "duration"} {
		got := caps.Parameter(key)
		if got.Status != StudioCapabilityUnknown {
			t.Fatalf("Parameter(%q) = %+v, want unknown", key, got)
		}
		if got.Descriptor.Key != "" || got.Descriptor.Kind != "" {
			t.Fatalf("Parameter(%q) unknown answer carries a descriptor: %+v", key, got.Descriptor)
		}
	}
	for _, key := range []string{"image", "firstFrame", "lastFrame"} {
		got := caps.Reference(key)
		if got.Status != StudioCapabilityUnknown {
			t.Fatalf("Reference(%q) = %+v, want unknown", key, got)
		}
		if got.MaxCount != 0 {
			t.Fatalf("Reference(%q) unknown answer carries a count: %d", key, got.MaxCount)
		}
	}
	// Explicit claims survive the gate.
	if got := caps.Parameter("resolution"); got.Status != StudioCapabilityUnsupported {
		t.Fatalf("Parameter(resolution) = %+v, want the stored unsupported", got)
	}
	if got := caps.Reference("audio"); got.Status != StudioCapabilityUnsupported || got.MaxCount != 4 {
		t.Fatalf("Reference(audio) = %+v, want the stored unsupported with its inert count", got)
	}
}

// An explicit unsupported is preserved whole — including a descriptor or
// count that would fail the supported checks. Under unsupported status they
// are data, never permission.
func TestStudioCapabilitiesUnsupportedPreserved(t *testing.T) {
	caps := StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			"aspectRatio": {Status: StudioCapabilityUnsupported, Descriptor: MediaOptionDescriptor{
				Key: "aspect_ratio", Kind: MediaOptionEnum, // no Values — invalid if supported
			}},
			"generateAudio": {Status: StudioCapabilityUnsupported}, // no descriptor at all
		},
		References: map[string]StudioReferenceCapability{
			"image":     {Status: StudioCapabilityUnsupported, MaxCount: -3},
			"audio":     {Status: StudioCapabilityUnsupported, MaxCount: 0},
			"lastFrame": {Status: StudioCapabilityUnsupported},
		},
	}
	got := caps.Parameter("aspectRatio")
	if got.Status != StudioCapabilityUnsupported || got.Descriptor.Key != "aspect_ratio" || got.Descriptor.Kind != MediaOptionEnum {
		t.Fatalf("Parameter(aspectRatio) = %+v, want unsupported preserved with its descriptor", got)
	}
	if got := caps.Parameter("generateAudio"); got.Status != StudioCapabilityUnsupported {
		t.Fatalf("Parameter(generateAudio) = %+v, want unsupported", got)
	}
	if got := caps.Reference("image"); got.Status != StudioCapabilityUnsupported || got.MaxCount != -3 {
		t.Fatalf("Reference(image) = %+v, want unsupported preserved with its inert count", got)
	}
	if got := caps.Reference("lastFrame"); got.Status != StudioCapabilityUnsupported {
		t.Fatalf("Reference(lastFrame) = %+v, want unsupported", got)
	}
}

// A supported entry survives only with a descriptor that can describe a
// value: a key, a known kind, and members for an enum. Each invalid shape
// answers unknown instead of carrying a claim the descriptor cannot back.
func TestStudioCapabilitiesSupportedNeedsUsableDescriptor(t *testing.T) {
	cases := map[string]MediaOptionDescriptor{
		"missing key":  {Kind: MediaOptionString},
		"empty kind":   {Key: "size"},
		"invalid kind": {Key: "size", Kind: "weird"},
		"empty enum":   {Key: "aspect_ratio", Kind: MediaOptionEnum},
		// A numeric allowlist with an entry that cannot name a finite
		// decimal is broken evidence — unknown, not a smuggled claim.
		"allowlist malformed":      {Key: "n", Kind: MediaOptionInteger, Values: []string{"4", "x"}},
		"allowlist NaN":            {Key: "n", Kind: MediaOptionInteger, Values: []string{"NaN"}},
		"allowlist Inf":            {Key: "duration", Kind: MediaOptionNumber, Values: []string{"+Inf"}},
		"allowlist hex":            {Key: "n", Kind: MediaOptionInteger, Values: []string{"0x4"}},
		"allowlist underscore":     {Key: "n", Kind: MediaOptionInteger, Values: []string{"1_0"}},
		"allowlist fractional int": {Key: "n", Kind: MediaOptionInteger, Values: []string{"4", "4.5"}},
		"allowlist hex num":        {Key: "duration", Kind: MediaOptionNumber, Values: []string{"0x4.5"}},
		"empty integer interval":   {Key: "n", Kind: MediaOptionInteger, Min: new(1.2), Max: new(1.7)},
	}
	for name, descriptor := range cases {
		caps := StudioCapabilities{Parameters: map[string]StudioParameterCapability{
			"size": {Status: StudioCapabilitySupported, Descriptor: descriptor},
		}}
		got := caps.Parameter("size")
		if got.Status != StudioCapabilityUnknown {
			t.Errorf("%s: Parameter(size) = %+v, want unknown", name, got)
		}
	}
}

// Supported references keep their bound: 0 is "no known bound" and stays
// supported, a positive count is preserved, and a negative count is not a
// bound at all — the entry answers unknown.
func TestStudioCapabilitiesReferenceBounds(t *testing.T) {
	caps := StudioCapabilities{References: map[string]StudioReferenceCapability{
		"image":      {Status: StudioCapabilitySupported, MaxCount: 0},
		"firstFrame": {Status: StudioCapabilitySupported, MaxCount: 1},
		"lastFrame":  {Status: StudioCapabilitySupported, MaxCount: 2},
		"audio":      {Status: StudioCapabilitySupported, MaxCount: -1},
	}}
	for key, want := range map[string]int{"image": 0, "firstFrame": 1, "lastFrame": 2} {
		got := caps.Reference(key)
		if got.Status != StudioCapabilitySupported || got.MaxCount != want {
			t.Fatalf("Reference(%q) = %+v, want supported with max %d", key, got, want)
		}
	}
	if got := caps.Reference("audio"); got.Status != StudioCapabilityUnknown || got.MaxCount != 0 {
		t.Fatalf("Reference(audio) = %+v, want unknown — a negative count is not a bound", got)
	}
}

// Valid supported entries of every parameter kind are preserved whole.
func TestStudioCapabilitiesSupportedPreserved(t *testing.T) {
	min, max := 1.0, 4.0
	caps := StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			"aspectRatio": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "aspect_ratio", Label: "Aspect ratio", Kind: MediaOptionEnum, Values: []string{"16:9", "9:16"},
			}},
			"size": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "size", Kind: MediaOptionString, MaxLength: 32,
			}},
			"resolution": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "resolution", Kind: MediaOptionString,
			}},
			"count": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "n", Kind: MediaOptionInteger, Min: &min, Max: &max,
			}},
			"duration": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "duration", Kind: MediaOptionNumber, Values: []string{"4.5", "6.5"},
			}},
			"generateAudio": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "generate_audio", Kind: MediaOptionBoolean,
			}},
		},
	}
	for key, want := range caps.Parameters {
		if got := caps.Parameter(key); !reflect.DeepEqual(got, want) {
			t.Fatalf("Parameter(%q) = %+v, want the stored %+v", key, got, want)
		}
	}
}

// Reading capabilities never writes: unknown answers and preserved entries
// leave the report's maps exactly as the provider evidence stored them.
func TestStudioCapabilitiesReadsDoNotMutate(t *testing.T) {
	caps := StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			"size":  {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "size", Kind: MediaOptionEnum}},
			"count": {Status: StudioCapabilityUnsupported, Descriptor: MediaOptionDescriptor{Key: "n", Kind: MediaOptionInteger}},
		},
		References: map[string]StudioReferenceCapability{
			"image": {Status: StudioCapabilitySupported, MaxCount: -2},
			"audio": {Status: StudioCapabilityUnsupported, MaxCount: 5},
		},
	}
	paramsBefore := maps.Clone(caps.Parameters)
	refsBefore := maps.Clone(caps.References)
	_ = caps.Parameter("size")
	_ = caps.Parameter("missing")
	_ = caps.Parameter("AspectRatio")
	_ = caps.Reference("image")
	_ = caps.Reference("missing")
	_ = caps.Reference("Image")
	if !reflect.DeepEqual(caps.Parameters, paramsBefore) || !reflect.DeepEqual(caps.References, refsBefore) {
		t.Fatal("capability reads mutated the report")
	}
}

// StudioForEndpoint mirrors the options selection: an empty endpoint list
// or an endpoint that no longer resolves answers the zero report; a named
// selection or the only endpoint answers that endpoint's own evidence;
// an automatic route across several endpoints answers the safe common
// report — never one upstream's claim upgraded into the route's.
func TestStudioForEndpoint(t *testing.T) {
	verified := StudioCapabilities{Parameters: map[string]StudioParameterCapability{
		"size": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
			Key: "size", Kind: MediaOptionEnum, Values: []string{"1024x1024"},
		}},
	}}
	single := MediaCapabilities{Endpoints: []MediaEndpoint{{Name: "OpenAI", Studio: verified}}}
	two := MediaCapabilities{Endpoints: []MediaEndpoint{
		{Slug: "a", Tag: "a", Studio: verified},
		{Slug: "b", Tag: "b"}, // no evidence: every capability unknown
	}}
	both := MediaCapabilities{Endpoints: []MediaEndpoint{
		{Slug: "a", Tag: "a", Studio: verified},
		{Slug: "b", Tag: "b", Studio: verified},
	}}
	none := MediaCapabilities{Reason: "nothing published"}

	for _, tc := range []struct {
		name     string
		caps     MediaCapabilities
		endpoint string
		want     StudioCapabilityStatus
	}{
		{"single endpoint, automatic", single, "", StudioCapabilitySupported},
		{"single endpoint rejects a foreign slug", single, "bedrock", StudioCapabilityUnknown},
		{"named endpoint serves its own evidence", two, "a", StudioCapabilitySupported},
		{"named endpoint without evidence stays unknown", two, "b", StudioCapabilityUnknown},
		{"automatic intersects supported with unknown to unknown", two, "", StudioCapabilityUnknown},
		{"identical evidence intersects to supported", both, "", StudioCapabilitySupported},
		{"multi-endpoint bogus slug", both, "zzz", StudioCapabilityUnknown},
		{"no endpoints never claims", none, "", StudioCapabilityUnknown},
	} {
		if got := tc.caps.StudioForEndpoint(tc.endpoint).Parameter("size").Status; got != tc.want {
			t.Errorf("%s: StudioForEndpoint(%q).Parameter(size) = %q, want %q", tc.name, tc.endpoint, got, tc.want)
		}
	}
}

// The automatic report narrows each capability across every endpoint:
// enums keep the first endpoint's order minus what any endpoint lacks,
// numeric bounds tighten to the narrowest, string length to the smallest
// positive, and a reference's bound is the minimum positive maxCount —
// 0 only when no endpoint declares one. Sources are never mutated.
func TestStudioForEndpointIntersection(t *testing.T) {
	enumA := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "aspect_ratio", Kind: MediaOptionEnum, Values: []string{"16:9", "1:1", "4:3"},
	}}
	enumB := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "aspect_ratio", Kind: MediaOptionEnum, Values: []string{"1:1", "4:3", "9:16"},
	}}
	numA := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "n", Kind: MediaOptionInteger, Min: new(float64(1)), Max: new(float64(10)),
	}}
	numB := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "n", Kind: MediaOptionInteger, Min: new(float64(2)), Max: new(float64(8)),
	}}
	strA := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "size", Kind: MediaOptionString, MaxLength: 64,
	}}
	strB := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "size", Kind: MediaOptionString, MaxLength: 32,
	}}
	refA := StudioReferenceCapability{Status: StudioCapabilitySupported, MaxCount: 16}
	refB := StudioReferenceCapability{Status: StudioCapabilitySupported, MaxCount: 4}
	refOpen := StudioReferenceCapability{Status: StudioCapabilitySupported}

	report := func(params map[string]StudioParameterCapability, refs map[string]StudioReferenceCapability) StudioCapabilities {
		return StudioCapabilities{Parameters: params, References: refs}
	}
	caps := MediaCapabilities{Endpoints: []MediaEndpoint{
		{Slug: "a", Tag: "a", Studio: report(
			map[string]StudioParameterCapability{"aspectRatio": enumA, "count": numA, "size": strA},
			map[string]StudioReferenceCapability{"image": refA, "firstFrame": refOpen})},
		{Slug: "b", Tag: "b", Studio: report(
			map[string]StudioParameterCapability{"aspectRatio": enumB, "count": numB, "size": strB},
			map[string]StudioReferenceCapability{"image": refB, "firstFrame": refB})},
	}}

	got := caps.StudioForEndpoint("")
	ar := got.Parameter("aspectRatio")
	if ar.Status != StudioCapabilitySupported || !slices.Equal(ar.Descriptor.Values, []string{"1:1", "4:3"}) {
		t.Errorf("aspectRatio = %+v — enum keeps first endpoint's order, minus what b lacks", ar)
	}
	n := got.Parameter("count")
	if n.Status != StudioCapabilitySupported || *n.Descriptor.Min != 2 || *n.Descriptor.Max != 8 {
		t.Errorf("count = %+v — bounds tighten to the narrowest", n)
	}
	s := got.Parameter("size")
	if s.Status != StudioCapabilitySupported || s.Descriptor.MaxLength != 32 {
		t.Errorf("size = %+v — the smallest positive length wins", s)
	}
	if img := got.Reference("image"); img.Status != StudioCapabilitySupported || img.MaxCount != 4 {
		t.Errorf("image = %+v — the minimum positive bound wins", img)
	}
	if ff := got.Reference("firstFrame"); ff.Status != StudioCapabilitySupported || ff.MaxCount != 4 {
		t.Errorf("firstFrame = %+v — an undeclared bound yields to the declared one", ff)
	}
	if got.Reference("lastFrame").Status != StudioCapabilityUnknown {
		t.Error("lastFrame: absent everywhere stays unknown")
	}
	// Neither source report changed.
	if caps.Endpoints[0].Studio.Parameters["aspectRatio"].Descriptor.Values[0] != "16:9" ||
		len(caps.Endpoints[0].Studio.Parameters["aspectRatio"].Descriptor.Values) != 3 {
		t.Error("intersection mutated the first endpoint's enum values")
	}
	if *caps.Endpoints[0].Studio.Parameters["count"].Descriptor.Max != 10 {
		t.Error("intersection mutated the first endpoint's bounds")
	}

	// All unsupported intersects to unsupported; a single unknown or
	// unsupported participant makes the mixture unknown; a failed
	// intersection — disjoint enums, inverted bounds, a kind or key
	// mismatch — is unknown too.
	unsup := StudioParameterCapability{Status: StudioCapabilityUnsupported}
	unsupRef := StudioReferenceCapability{Status: StudioCapabilityUnsupported}
	supStr := StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "size", Kind: MediaOptionString,
	}}
	pair := func(a, b StudioParameterCapability) StudioCapabilityStatus {
		c := MediaCapabilities{Endpoints: []MediaEndpoint{
			{Slug: "a", Tag: "a", Studio: report(map[string]StudioParameterCapability{"size": a}, nil)},
			{Slug: "b", Tag: "b", Studio: report(map[string]StudioParameterCapability{"size": b}, nil)},
		}}
		return c.StudioForEndpoint("").Parameter("size").Status
	}
	for _, tc := range []struct {
		name string
		a, b StudioParameterCapability
		want StudioCapabilityStatus
	}{
		{"all unsupported", unsup, unsup, StudioCapabilityUnsupported},
		{"supported meets unsupported", supStr, unsup, StudioCapabilityUnknown},
		{"unknown meets supported", StudioParameterCapability{Status: StudioCapabilityUnknown}, supStr, StudioCapabilityUnknown},
		{"kind mismatch", supStr, StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "size", Kind: MediaOptionBoolean}}, StudioCapabilityUnknown},
		{"key mismatch", supStr, StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "other", Kind: MediaOptionString}}, StudioCapabilityUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pair(tc.a, tc.b); got != tc.want {
				t.Errorf("size = %q, want %q", got, tc.want)
			}
		})
	}

	// Disjoint enums and inverted bounds on matching key and kind fail
	// the intersection the same way.
	disjoint := pair(
		StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "size", Kind: MediaOptionEnum, Values: []string{"a"}}},
		StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "size", Kind: MediaOptionEnum, Values: []string{"b"}}},
	)
	if disjoint != StudioCapabilityUnknown {
		t.Errorf("disjoint enums = %q, want unknown", disjoint)
	}
	inverted := MediaCapabilities{Endpoints: []MediaEndpoint{
		{Slug: "a", Tag: "a", Studio: report(map[string]StudioParameterCapability{
			"count": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "n", Kind: MediaOptionInteger, Min: new(float64(1)), Max: new(float64(4))}},
		}, nil)},
		{Slug: "b", Tag: "b", Studio: report(map[string]StudioParameterCapability{
			"count": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{Key: "n", Kind: MediaOptionInteger, Min: new(float64(9)), Max: new(float64(2))}},
		}, nil)},
	}}
	if got := inverted.StudioForEndpoint("").Parameter("count").Status; got != StudioCapabilityUnknown {
		t.Errorf("inverted bounds = %q, want unknown", got)
	}

	// References follow the same rule: all unsupported stays unsupported,
	// any mixture is unknown.
	refPair := func(a, b StudioReferenceCapability) StudioCapabilityStatus {
		c := MediaCapabilities{Endpoints: []MediaEndpoint{
			{Slug: "a", Tag: "a", Studio: report(nil, map[string]StudioReferenceCapability{"image": a})},
			{Slug: "b", Tag: "b", Studio: report(nil, map[string]StudioReferenceCapability{"image": b})},
		}}
		return c.StudioForEndpoint("").Reference("image").Status
	}
	if got := refPair(refA, unsupRef); got != StudioCapabilityUnknown {
		t.Errorf("supported meets unsupported reference = %q, want unknown", got)
	}
	if got := refPair(unsupRef, unsupRef); got != StudioCapabilityUnsupported {
		t.Errorf("all unsupported references = %q, want unsupported", got)
	}
	if got := refPair(StudioReferenceCapability{Status: StudioCapabilityUnknown}, refA); got != StudioCapabilityUnknown {
		t.Errorf("unknown meets supported reference = %q, want unknown", got)
	}
}

// Numeric descriptors intersect by their values: two allowlists keep the
// shared numbers in the first endpoint's order, an allowlist inside a
// continuous range keeps only the listed values inside the bounds — in
// the discrete endpoint's order when it is not first — and an empty
// result fails the intersection into unknown. Sources are never mutated.
func TestStudioForEndpointNumericIntersection(t *testing.T) {
	discrete := func(values ...string) MediaOptionDescriptor {
		return MediaOptionDescriptor{Key: "duration", Kind: MediaOptionInteger, Values: values}
	}
	continuous := func(min, max float64) MediaOptionDescriptor {
		return MediaOptionDescriptor{Key: "duration", Kind: MediaOptionInteger, Min: &min, Max: &max}
	}
	pair := func(a, b MediaOptionDescriptor) (StudioParameterCapability, MediaCapabilities) {
		c := MediaCapabilities{Endpoints: []MediaEndpoint{
			{Slug: "a", Tag: "a", Studio: StudioCapabilities{Parameters: map[string]StudioParameterCapability{
				"duration": {Status: StudioCapabilitySupported, Descriptor: a}}}},
			{Slug: "b", Tag: "b", Studio: StudioCapabilities{Parameters: map[string]StudioParameterCapability{
				"duration": {Status: StudioCapabilitySupported, Descriptor: b}}}},
		}}
		return c.StudioForEndpoint("").Parameter("duration"), c
	}

	got, c := pair(discrete("4", "6", "8"), discrete("8", "6", "10"))
	if got.Status != StudioCapabilitySupported || !slices.Equal(got.Descriptor.Values, []string{"6", "8"}) {
		t.Errorf("discrete ∩ discrete = %+v — shared values in first endpoint's order", got)
	}
	if got.Descriptor.Min != nil || got.Descriptor.Max != nil {
		t.Errorf("discrete result bounds = %v/%v, want none", got.Descriptor.Min, got.Descriptor.Max)
	}
	if !slices.Equal(c.Endpoints[0].Studio.Parameters["duration"].Descriptor.Values, []string{"4", "6", "8"}) ||
		!slices.Equal(c.Endpoints[1].Studio.Parameters["duration"].Descriptor.Values, []string{"8", "6", "10"}) {
		t.Error("intersection mutated a source allowlist")
	}

	got, _ = pair(discrete("4", "6", "8"), continuous(5, 10))
	if got.Status != StudioCapabilitySupported || !slices.Equal(got.Descriptor.Values, []string{"6", "8"}) {
		t.Errorf("discrete ∩ continuous = %+v — listed values inside the bounds", got)
	}
	got, _ = pair(continuous(1, 10), discrete("8", "4", "6"))
	if got.Status != StudioCapabilitySupported || !slices.Equal(got.Descriptor.Values, []string{"8", "4", "6"}) {
		t.Errorf("continuous ∩ discrete = %+v — the discrete endpoint's order", got)
	}
	// A non-decimal entry makes the endpoint's whole allowlist unusable
	// evidence — the accessor answers unknown before intersection ever
	// sees it, so the mixture stays unknown.
	got, _ = pair(discrete("0x4", "6"), discrete("6", "8"))
	if got.Status != StudioCapabilityUnknown {
		t.Errorf("non-decimal entry = %s, want unknown — unusable evidence", got.Status)
	}
	// A tightened integer interval must still hold a whole number:
	// [1.2,2.7] keeps 2, but [1.2,1.7] accepts nothing and the
	// intersection is empty.
	got, _ = pair(continuous(1.2, 2.7), continuous(0.5, 3))
	if got.Status != StudioCapabilitySupported || *got.Descriptor.Min != 1.2 || *got.Descriptor.Max != 2.7 {
		t.Errorf("fractional integer bounds = %+v — tightened but still integral", got)
	}
	for name, tc := range map[string][2]MediaOptionDescriptor{
		"disjoint allowlists": {discrete("4"), discrete("6")},
		"allowlist outside":   {discrete("2", "4"), continuous(5, 9)},
		"bounds outside":      {continuous(1, 3), discrete("8", "10")},
		"no whole second":     {continuous(1.2, 1.7), continuous(1.2, 1.7)},
		"empty integer span":  {continuous(0.2, 0.9), continuous(-1, 5)},
	} {
		if got, _ := pair(tc[0], tc[1]); got.Status != StudioCapabilityUnknown {
			t.Errorf("%s = %s, want unknown", name, got.Status)
		}
	}
}

// studioValidateCaps is a report that supports every call-owned field, so
// acceptance tests exercise the whole request at once.
func studioValidateCaps() StudioCapabilities {
	min1, max4, max10 := 1.0, 4.0, 10.0
	return StudioCapabilities{
		Parameters: map[string]StudioParameterCapability{
			"aspectRatio": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "aspect_ratio", Kind: MediaOptionEnum, Values: []string{"16:9", "9:16"},
			}},
			"size": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "size", Kind: MediaOptionString, MaxLength: 32,
			}},
			"resolution": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "resolution", Kind: MediaOptionEnum, Values: []string{"1k", "2k"},
			}},
			"count": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "n", Kind: MediaOptionInteger, Min: &min1, Max: &max4,
			}},
			"duration": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "duration", Kind: MediaOptionNumber, Min: new(float64(0)), Max: &max10,
			}},
			"generateAudio": {Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
				Key: "generate_audio", Kind: MediaOptionBoolean,
			}},
		},
		References: map[string]StudioReferenceCapability{
			"image":      {Status: StudioCapabilitySupported, MaxCount: 16},
			"firstFrame": {Status: StudioCapabilitySupported, MaxCount: 1},
			"lastFrame":  {Status: StudioCapabilitySupported, MaxCount: 0}, // no declared bound
			"audio":      {Status: StudioCapabilityUnsupported},
		},
	}
}

func studioParams(t *testing.T, aspectRatio, size, resolution string, count, duration int, generateAudio *bool) StudioParams {
	t.Helper()
	p, err := NewStudioParams(aspectRatio, size, resolution, count, duration, generateAudio)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// An empty request is always valid — the model's defaults need no
// capability — and a fully set request passes when every field is one the
// report supports. An explicit false generateAudio is a set value, not an
// absent one, and validates like any other.
func TestStudioValidateAccepts(t *testing.T) {
	caps := studioValidateCaps()
	if err := caps.Validate(studioParams(t, "", "", "", 0, 0, nil), nil); err != nil {
		t.Fatalf("empty request: %v", err)
	}
	off := false
	errs := caps.Validate(
		studioParams(t, "16:9", "1024x1024", "2k", 3, 8, &off),
		map[string]int{"image": 16, "firstFrame": 1, "lastFrame": 99},
	)
	if errs != nil {
		t.Fatalf("fully supported request: %v", errs)
	}
}

// A set parameter refuses only on positive evidence: an unsupported
// capability, or a supported descriptor that rejects the value. Unknown —
// an absent report, a missing key, a status this build does not know — is
// unverified, not denied: the value passes through to the provider.
func TestStudioValidateRejectsParameters(t *testing.T) {
	caps := studioValidateCaps()
	unknownCaps := StudioCapabilities{}
	unsupportedSize := studioValidateCaps()
	unsupportedSize.Parameters["size"] = StudioParameterCapability{Status: StudioCapabilityUnsupported}
	missingSize := studioValidateCaps()
	delete(missingSize.Parameters, "size")
	garbageStatus := studioValidateCaps()
	garbageStatus.Parameters["resolution"] = StudioParameterCapability{Status: "maybe"}
	tightCount := studioValidateCaps()
	tightCount.Parameters["count"] = StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "n", Kind: MediaOptionInteger, Min: new(float64(1)), Max: new(float64(2)),
	}}
	tightSize := studioValidateCaps()
	tightSize.Parameters["size"] = StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "size", Kind: MediaOptionString, MaxLength: 8,
	}}
	discreteCount := studioValidateCaps()
	discreteCount.Parameters["count"] = StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: MediaOptionDescriptor{
		Key: "n", Kind: MediaOptionInteger, Values: []string{"2", "4"},
	}}

	for _, tc := range []struct {
		name   string
		caps   StudioCapabilities
		params StudioParams
		want   string
	}{
		{"unsupported parameter", unsupportedSize, studioParams(t, "", "1024x1024", "", 0, 0, nil),
			"studio parameter size is unsupported"},
		{"enum miss", caps, studioParams(t, "4:3", "", "", 0, 0, nil),
			"studio parameter aspectRatio: must be one of 16:9, 9:16"},
		{"string too long", tightSize, studioParams(t, "", "1024x1024", "", 0, 0, nil),
			"studio parameter size: must be text of at most 8 bytes"},
		{"integer above bound", tightCount, studioParams(t, "", "", "", 3, 0, nil),
			"studio parameter count: must be within [1, 2]"},
		{"integer off allowlist", discreteCount, studioParams(t, "", "", "", 3, 0, nil),
			"studio parameter count: must be one of 2, 4"},
		{"integer on allowlist", discreteCount, studioParams(t, "", "", "", 4, 0, nil), ""},
		{"number above bound", caps, studioParams(t, "", "", "", 0, 11, nil),
			"studio parameter duration: must be within [0, 10]"},
		{"empty report passes", unknownCaps, studioParams(t, "16:9", "1024x1024", "1k", 2, 5, nil), ""},
		{"absent key passes", missingSize, studioParams(t, "", "1024x1024", "", 0, 0, nil), ""},
		{"unrecognized status passes", garbageStatus, studioParams(t, "", "", "1k", 0, 0, nil), ""},
		{"unset fields skip checks", caps, studioParams(t, "", "", "", 0, 0, nil), ""},
	} {
		err := tc.caps.Validate(tc.params, nil)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}

	// Failures accumulate in field order, so a request bad in two places
	// reports both, deterministically.
	err := caps.Validate(studioParams(t, "4:3", "", "9:16", 0, 0, nil), nil)
	want := "studio parameter aspectRatio: must be one of 16:9, 9:16\n" +
		"studio parameter resolution: must be one of 1k, 2k"
	if err == nil || err.Error() != want {
		t.Errorf("multi-field error = %v, want %q", err, want)
	}
}

// Reference counts validate against the reported bound: zero is skipped,
// negative is invalid, unsupported refuses, and a positive MaxCount is the
// only ceiling — 0 means no declared maximum. Unknown — an absent report,
// a missing key, an unrecognized status — is unverified, not denied, and
// the count reaches the provider. Keys outside the accepted set are
// rejected, sorted for deterministic errors.
func TestStudioValidateRejectsReferences(t *testing.T) {
	caps := studioValidateCaps()
	unknownCaps := StudioCapabilities{}
	missingImage := studioValidateCaps()
	delete(missingImage.References, "image")
	unknownStatus := studioValidateCaps()
	unknownStatus.References["firstFrame"] = StudioReferenceCapability{Status: StudioCapabilityUnknown, MaxCount: 9}

	for _, tc := range []struct {
		name       string
		caps       StudioCapabilities
		references map[string]int
		want       string
	}{
		{"zero counts skipped", caps, map[string]int{"image": 0, "bogus": 0}, ""},
		{"exact max accepted", caps, map[string]int{"image": 16}, ""},
		{"exceeds max", caps, map[string]int{"image": 17},
			"studio reference image exceeds the supported limit"},
		{"firstFrame bound of one", caps, map[string]int{"firstFrame": 2},
			"studio reference firstFrame exceeds the supported limit"},
		{"zero max is unbounded", caps, map[string]int{"lastFrame": 500}, ""},
		{"unsupported reference", caps, map[string]int{"audio": 1},
			"studio reference audio is unsupported"},
		{"empty report passes", unknownCaps, map[string]int{"image": 1, "audio": 2}, ""},
		{"absent key passes", missingImage, map[string]int{"image": 3}, ""},
		{"explicit unknown passes", unknownStatus, map[string]int{"firstFrame": 12}, ""},
		{"negative count", caps, map[string]int{"image": -1},
			"studio reference image has invalid count"},
		{"unrecognized key", caps, map[string]int{"mask": 2},
			"studio reference mask is unrecognized"},
	} {
		err := tc.caps.Validate(StudioParams{}, tc.references)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}

	// Unrecognized keys report in sorted order.
	err := caps.Validate(StudioParams{}, map[string]int{"zeta": 1, "alpha": 1})
	want := "studio reference alpha is unrecognized\nstudio reference zeta is unrecognized"
	if err == nil || err.Error() != want {
		t.Errorf("unrecognized order = %v, want %q", err, want)
	}
}

// Validate reads the report and the request; it never rewrites either —
// the references map and the capability maps are byte-identical after a
// run that both accepts and rejects.
func TestStudioValidateDoesNotMutate(t *testing.T) {
	caps := studioValidateCaps()
	paramsBefore := maps.Clone(caps.Parameters)
	refsBefore := maps.Clone(caps.References)
	references := map[string]int{"image": 3, "mask": 1}
	referencesBefore := maps.Clone(references)
	params := studioParams(t, "16:9", "1024x1024", "", 2, 0, nil)

	_ = caps.Validate(params, references)

	if !reflect.DeepEqual(caps.Parameters, paramsBefore) || !reflect.DeepEqual(caps.References, refsBefore) {
		t.Fatal("Validate mutated the capability report")
	}
	if !reflect.DeepEqual(references, referencesBefore) {
		t.Fatal("Validate mutated the references map")
	}
	if params.AspectRatio() != "16:9" || params.Size() != "1024x1024" || params.Count() != 2 {
		t.Fatal("Validate mutated the params")
	}
}
