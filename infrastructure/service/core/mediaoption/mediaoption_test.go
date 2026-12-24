package coremediaoption

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

// Shapes as OpenRouter answered them on 30 Nov 2026.
const (
	gptImage2 = `{"id":"openai/gpt-image-2","endpoints":[{"provider_name":"OpenAI","provider_slug":"openai","provider_tag":"openai",
"supported_parameters":{"aspect_ratio":{"type":"enum","values":["1:1","16:9"]},"output_format":{"type":"enum","values":["png","jpeg","webp"]},
"quality":{"type":"enum","values":["auto","low","medium","high"]},"n":{"type":"range","min":1,"max":10},
"input_references":{"type":"range","min":0,"max":16},"output_compression":{"type":"range","min":0,"max":100},
"seed":{"type":"boolean"},"size":{"type":"boolean"},"mystery":{"type":"boolean"}},
"allowed_passthrough_parameters":["moderation","complexity"]}]}`
	gemini = `{"id":"google/gemini-3.1-flash-image","endpoints":[
{"provider_name":"Google Vertex","provider_slug":"google-vertex/us","provider_tag":"google-vertex/us","supported_parameters":{"resolution":{"type":"enum","values":["1K","2K"]},"input_references":{"type":"range","min":0,"max":16}},"input_modalities":[{"type":"image","supported_inputs":{"references":{"type":"range","min":0,"max":4}}}],"allowed_passthrough_parameters":["cachedContent"]},
{"provider_name":"Google AI Studio","provider_slug":"google-ai-studio","provider_tag":null,"supported_parameters":{"resolution":{"type":"enum","values":["1K"]}},"allowed_passthrough_parameters":["cachedContent"]}]}`
	videoModels = `{"data":[
{"id":"google/veo-3.1","seed":true,"allowed_passthrough_parameters":["personGeneration","negativePrompt"],
"supported_resolutions":["720p","1080p"],"supported_aspect_ratios":["16:9","9:16"],"supported_durations":[4,6,8],
"supported_frame_images":["first_frame","last_frame"],"generate_audio":true,
"input_modalities":[{"type":"audio"},{"type":"image","supported_inputs":{"role":{"type":"enum","values":["first_frame"]}}}],
"output_modalities":[{"type":"video","supported_parameters":{
"aspect_ratio":{"type":"enum","values":["16:9","9:16"]},
"resolution":{"type":"enum","values":["720p","1080p","4k"]},
"duration":{"type":"enum","values":[4,6,8]},
"generate_audio":{"type":"boolean"}}}]},
{"id":"bytedance/seedance-2.0","seed":false,"allowed_passthrough_parameters":["watermark","req_key"],
"supported_aspect_ratios":["16:9","9:16"],"supported_durations":[6,10],
"supported_frame_images":["first_frame"],"generate_audio":true},
{"id":"minimax/hailuo-2.3","seed":null,"allowed_passthrough_parameters":["prompt_optimizer"]},
{"id":"alibaba/wan-2.6","supported_resolutions":[],"supported_durations":[-1,2,3,4,5.5,700],
"supported_frame_images":["first_frame"],"generate_audio":false,"input_modalities":[],
"output_modalities":[{"type":"video","supported_parameters":{"generate_audio":{"type":"boolean"}}}]},
{"id":"openai/sora-2","seed":false}]}`
	veoEndpoints     = `{"data":{"id":"google/veo-3.1","endpoints":[{"provider_name":"Google","tag":"google-vertex"},{"provider_name":"Google","tag":"google-vertex"}]}}`
	seedEndpoints    = `{"data":{"id":"bytedance/seedance-2.0","endpoints":[{"provider_name":"Seed","tag":"seed"}]}}`
	minimaxEndpoints = `{"data":{"id":"minimax/hailuo-2.3","endpoints":[]}}`
	wanEndpoints     = `{"data":{"id":"alibaba/wan-2.6","endpoints":[{"provider_name":"Alibaba","tag":"alibaba"},{"provider_name":"Alibaba EU","tag":"alibaba-eu"}]}}`
	soraEndpoints    = `{"data":{"id":"openai/sora-2","endpoints":[{"provider_name":"OpenAI","tag":"openai"}]}}`
)

type redirect struct{ srv *httptest.Server }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func fixture(t *testing.T) (*Service, *[]string) {
	t.Helper()
	var hits []string
	routes := map[string]string{
		"/api/v1/images/models/openai/gpt-image-2/endpoints":            gptImage2,
		"/api/v1/images/models/google/gemini-3.1-flash-image/endpoints": gemini,
		"/api/v1/videos/models":                           videoModels,
		"/api/v1/models/google/veo-3.1/endpoints":         veoEndpoints,
		"/api/v1/models/bytedance/seedance-2.0/endpoints": seedEndpoints,
		"/api/v1/models/minimax/hailuo-2.3/endpoints":     minimaxEndpoints,
		"/api/v1/models/alibaba/wan-2.6/endpoints":        wanEndpoints,
		"/api/v1/models/openai/sora-2/endpoints":          soraEndpoints,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.EscapedPath())
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"message":"No image model found","code":404}}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}})), &hits
}

func provider(t *testing.T, endpoint string) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("or", "", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential("k"))
	return &p
}

func model(id string) entity.Model {
	m, _ := entity.NewModel(id)
	return m
}

func keys(ds []valueobject.MediaOptionDescriptor) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Key)
	}
	return out
}

func TestImageCapabilities(t *testing.T) {
	s, hits := fixture(t)
	or := provider(t, "https://openrouter.ai/api/v1")
	caps, err := s.MediaCapabilities(context.Background(), or, "k", model("openai/gpt-image-2"), enum.ModelTypeImage, false)
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Aggregated || len(caps.Endpoints) != 1 {
		t.Fatalf("caps %#v", caps)
	}
	ep := caps.Endpoints[0]
	if ep.Slug != "openai" || ep.Tag != "openai" || ep.Name != "OpenAI" {
		t.Errorf("endpoint %#v", ep)
	}
	if got := keys(ep.Options); !slices.Equal(got, []string{"output_compression", "output_format", "quality", "seed"}) {
		t.Errorf("options %v — the call's own fields (aspect_ratio, size, n, input_references) are not defaults", got)
	}
	i := slices.IndexFunc(ep.Options, func(d valueobject.MediaOptionDescriptor) bool { return d.Key == "seed" })
	if ep.Options[i].Kind != valueobject.MediaOptionInteger {
		t.Errorf("seed kind %q: a boolean support marker is not the value type", ep.Options[i].Kind)
	}
	if got := keys(ep.ProviderOptions); !slices.Equal(got, []string{"moderation"}) {
		t.Errorf("provider options %v", got)
	}
	var unavailable []string
	for _, u := range ep.Unavailable {
		unavailable = append(unavailable, u.Key)
	}
	if !slices.Equal(unavailable, []string{"mystery", "complexity"}) {
		t.Errorf("unavailable %v — listed but untyped options are shown, never sent", unavailable)
	}

	before := len(*hits)
	if _, err := s.MediaCapabilities(context.Background(), or, "k", model("openai/gpt-image-2"), enum.ModelTypeImage, false); err != nil {
		t.Fatal(err)
	}
	if len(*hits) != before {
		t.Error("a second read within the TTL went to the provider")
	}
	s.now = func() time.Time { return time.Now().Add(TTL + time.Second) }
	if _, err := s.MediaCapabilities(context.Background(), or, "k", model("openai/gpt-image-2"), enum.ModelTypeImage, false); err != nil {
		t.Fatal(err)
	}
	if len(*hits) != before+1 {
		t.Error("an expired read was not refreshed")
	}
	if _, err := s.MediaCapabilities(context.Background(), or, "k", model("openai/gpt-image-2"), enum.ModelTypeImage, true); err != nil {
		t.Fatal(err)
	}
	if len(*hits) != before+2 {
		t.Error("refresh answered from the cache")
	}
}

func TestImageCapabilitiesSlugsAndUnsupported(t *testing.T) {
	s, hits := fixture(t)
	or := provider(t, "https://openrouter.ai/api/v1")
	caps, err := s.MediaCapabilities(context.Background(), or, "k", model("google/gemini-3.1-flash-image"), enum.ModelTypeImage, false)
	if err != nil {
		t.Fatal(err)
	}
	vertex, ok := caps.Endpoint("google-vertex/us")
	if !ok || vertex.Tag != "google-vertex/us" {
		t.Fatalf("slug with / was not kept whole: %#v", caps.Endpoints)
	}
	if len(vertex.ProviderOptions) != 0 || len(vertex.Unavailable) != 1 || vertex.Unavailable[0].Key != "cachedContent" {
		t.Errorf("vertex %#v — cachedContent has no verified type", vertex)
	}
	studio, _ := caps.Endpoint("google-ai-studio")
	if studio.Tag != "" || !strings.Contains(studio.Unavailable[0].Reason, "cannot be pinned") {
		t.Errorf("studio %#v — a null tag cannot be pinned", studio)
	}

	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("recraft/recraft-v4.1-flash-v2:free"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 0 || caps.Reason == "" {
		t.Errorf("unpublished id: %#v %v — a 404 is an answer, not a failure", caps, err)
	}
	if last := (*hits)[len(*hits)-1]; last != "/api/v1/images/models/recraft/recraft-v4.1-flash-v2:free/endpoints" {
		t.Errorf("path %q", last)
	}
	if _, err := s.MediaCapabilities(context.Background(), or, "k", model("a/../b"), enum.ModelTypeImage, false); err == nil {
		t.Error("a .. segment reached the provider")
	}

	// A direct provider answers from the registry, typed from its own
	// documentation — never from a live read.
	direct := provider(t, "https://api.openai.com/v1")
	n := len(*hits)
	caps, err = s.MediaCapabilities(context.Background(), direct, "k", model("gpt-image-2"), enum.ModelTypeImage, false)
	if err != nil || caps.Aggregated || len(caps.Endpoints) != 1 || len(*hits) != n {
		t.Fatalf("direct provider: %#v %v — the registry answers, no read", caps, err)
	}
	if got := keys(caps.Endpoints[0].Options); !slices.Equal(got, []string{"quality", "background", "moderation", "output_format", "output_compression"}) {
		t.Errorf("direct options %v", got)
	}
	caps, err = s.MediaCapabilities(context.Background(), direct, "k", model("text-embedding-3"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 0 || caps.Reason == "" || len(*hits) != n {
		t.Errorf("undocumented direct model: %#v %v — a reason, not a read", caps, err)
	}
}

func TestVideoCapabilities(t *testing.T) {
	s, _ := fixture(t)
	or := provider(t, "https://openrouter.ai/api/v1")

	caps, err := s.MediaCapabilities(context.Background(), or, "k", model("google/veo-3.1"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.Endpoints) != 1 {
		t.Fatalf("endpoints %#v — duplicate tags collapse", caps.Endpoints)
	}
	veo := caps.Endpoints[0]
	if veo.Slug != "google-vertex" || veo.Tag != "google-vertex" || veo.Nest != "parameters" {
		t.Errorf("veo %#v — Veo reads its options from parameters", veo)
	}
	if !slices.Equal(keys(veo.Options), []string{"seed"}) || !slices.Equal(keys(veo.ProviderOptions), []string{"negativePrompt"}) {
		t.Errorf("veo options %v / %v", keys(veo.Options), keys(veo.ProviderOptions))
	}
	if len(veo.Unavailable) != 1 || veo.Unavailable[0].Key != "personGeneration" {
		t.Errorf("veo unavailable %#v", veo.Unavailable)
	}

	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("bytedance/seedance-2.0"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	seed := caps.Endpoints[0]
	if seed.Nest != "" || len(seed.Options) != 0 || !slices.Equal(keys(seed.ProviderOptions), []string{"watermark"}) {
		t.Errorf("seedance %#v", seed)
	}

	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("minimax/hailuo-2.3"), enum.ModelTypeVideo, false)
	if err != nil || len(caps.Endpoints) != 0 || !strings.Contains(caps.Reason, "pinned") {
		t.Errorf("hailuo %#v %v — no published upstream, nothing can be sent", caps, err)
	}
	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("google/veo-9"), enum.ModelTypeVideo, false)
	if err != nil || len(caps.Endpoints) != 0 {
		t.Errorf("unlisted %#v %v", caps, err)
	}
}

// OpenRouter's image endpoint record is authoritative for the call-owned
// fields an image request sends: a listed key converts to the fixed-type
// descriptor — a boolean support marker included — an absent key is
// unsupported, and the image reference prefers the input modality's
// evidence over the supported_parameters fallback. The automatic route
// intersects what each upstream claims.
func TestImageStudioEvidence(t *testing.T) {
	s, _ := fixture(t)
	or := provider(t, "https://openrouter.ai/api/v1")

	// gpt-image-2 lists aspect_ratio (enum), size (a boolean support
	// marker), and n (range 1–10, clamped to the 1–4 a call can send);
	// input_references is the fallback reference evidence at 16.
	caps, err := s.MediaCapabilities(context.Background(), or, "k", model("openai/gpt-image-2"), enum.ModelTypeImage, false)
	if err != nil {
		t.Fatal(err)
	}
	studio := caps.StudioForEndpoint("")
	ar := studio.Parameter("aspectRatio")
	if ar.Status != valueobject.StudioCapabilitySupported || ar.Descriptor.Key != "aspect_ratio" ||
		ar.Descriptor.Label != "Aspect ratio" || ar.Descriptor.Kind != valueobject.MediaOptionEnum ||
		!slices.Equal(ar.Descriptor.Values, []string{"1:1", "16:9"}) {
		t.Errorf("aspectRatio = %+v", ar)
	}
	size := studio.Parameter("size")
	if size.Status != valueobject.StudioCapabilitySupported || size.Descriptor.Key != "size" ||
		size.Descriptor.Kind != valueobject.MediaOptionString {
		t.Errorf("size = %+v — a boolean marker means the parameter is accepted", size)
	}
	count := studio.Parameter("count")
	if count.Status != valueobject.StudioCapabilitySupported || count.Descriptor.Key != "n" ||
		count.Descriptor.Kind != valueobject.MediaOptionInteger ||
		count.Descriptor.Min == nil || *count.Descriptor.Min != 1 ||
		count.Descriptor.Max == nil || *count.Descriptor.Max != 4 {
		t.Errorf("count = %+v — the 1–10 range clamps to what a call sends", count)
	}
	if img := studio.Reference("image"); img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != 16 {
		t.Errorf("image = %+v — the input_references fallback", img)
	}
	for _, key := range []string{"resolution", "duration", "generateAudio"} {
		if got := studio.Parameter(key); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("Parameter(%q) = %+v — not a call-owned image field", key, got)
		}
	}
	for _, key := range []string{"firstFrame", "lastFrame", "audio"} {
		if got := studio.Reference(key); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("Reference(%q) = %+v", key, got)
		}
	}

	// gemini: the Vertex upstream declares image references through
	// input_modalities — the preferred evidence, max 4 — while AI Studio
	// declares none and is unsupported there. Neither lists the
	// call-owned parameters, so they are unsupported on both.
	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("google/gemini-3.1-flash-image"), enum.ModelTypeImage, false)
	if err != nil {
		t.Fatal(err)
	}
	vertex := caps.StudioForEndpoint("google-vertex/us")
	if img := vertex.Reference("image"); img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != 4 {
		t.Errorf("vertex image = %+v — the input modality's references (4) beat the input_references fallback (16)", img)
	}
	if got := vertex.Parameter("aspectRatio"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("vertex aspectRatio = %+v — an absent key is unsupported", got)
	}
	studioEndpoint := caps.StudioForEndpoint("google-ai-studio")
	if img := studioEndpoint.Reference("image"); img.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("ai-studio image = %+v — no evidence object means unsupported", img)
	}
	auto := caps.StudioForEndpoint("")
	if img := auto.Reference("image"); img.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("automatic image = %+v — supported meets unsupported", img)
	}
	if got := auto.Parameter("size"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("automatic size = %+v — unsupported on every endpoint stays unsupported", got)
	}
}

// OpenRouter publishes video capabilities per model and the same report
// rides every upstream the model lists. The typed output_modalities entry
// is preferred per key — its duration enum [4,6,8] is an exact discrete
// allowlist, its resolution beats the shorter flat list, and its
// generate_audio boolean is the only toggle evidence; the typed
// input_modalities list is authoritative for references, so the image
// role enum naming only first_frame refuses last_frame even though the
// flat list names both.
func TestVideoStudioEvidence(t *testing.T) {
	s, _ := fixture(t)
	or := provider(t, "https://openrouter.ai/api/v1")

	caps, err := s.MediaCapabilities(context.Background(), or, "k", model("google/veo-3.1"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	studio := caps.StudioForEndpoint("")
	ar := studio.Parameter("aspectRatio")
	if ar.Status != valueobject.StudioCapabilitySupported || ar.Descriptor.Key != "aspect_ratio" ||
		!slices.Equal(ar.Descriptor.Values, []string{"16:9", "9:16"}) {
		t.Errorf("aspectRatio = %+v", ar)
	}
	res := studio.Parameter("resolution")
	if res.Status != valueobject.StudioCapabilitySupported || res.Descriptor.Key != "resolution" ||
		!slices.Equal(res.Descriptor.Values, []string{"720p", "1080p", "4k"}) {
		t.Errorf("resolution = %+v — the typed entry's 4k beats the flat list", res)
	}
	dur := studio.Parameter("duration")
	if dur.Status != valueobject.StudioCapabilitySupported || dur.Descriptor.Key != "duration" ||
		dur.Descriptor.Kind != valueobject.MediaOptionInteger ||
		!slices.Equal(dur.Descriptor.Values, []string{"4", "6", "8"}) {
		t.Errorf("duration = %+v — the typed enum is an exact allowlist, not a widened range", dur)
	}
	if got := studio.Parameter("generateAudio"); got.Status != valueobject.StudioCapabilitySupported ||
		got.Descriptor.Key != "generate_audio" || got.Descriptor.Kind != valueobject.MediaOptionBoolean {
		t.Errorf("generateAudio = %+v", got)
	}
	for _, key := range []string{"size", "count"} {
		if got := studio.Parameter(key); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("Parameter(%q) = %+v — a video request cannot send it", key, got)
		}
	}
	if got := studio.Reference("firstFrame"); got.Status != valueobject.StudioCapabilitySupported || got.MaxCount != 1 {
		t.Errorf("firstFrame = %+v", got)
	}
	if got := studio.Reference("lastFrame"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("lastFrame = %+v — the typed role enum lists only first_frame", got)
	}
	if got := studio.Reference("audio"); got.Status != valueobject.StudioCapabilitySupported || got.MaxCount != 0 {
		t.Errorf("audio = %+v — an audio modality means unbounded references", got)
	}
	if got := studio.Reference("image"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("image = %+v — video takes frames and audio, not images", got)
	}

	// seedance publishes only flat evidence: sparse durations [6,10]
	// stay an exact allowlist, the flat generate_audio true is the
	// advertised default and never marks the toggle — unknown without a
	// typed key — and the absent input_modalities list falls back to
	// supported_frame_images for frames and unknown for audio.
	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("bytedance/seedance-2.0"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	studio = caps.StudioForEndpoint("")
	if got := studio.Parameter("aspectRatio"); got.Status != valueobject.StudioCapabilitySupported ||
		!slices.Equal(got.Descriptor.Values, []string{"16:9", "9:16"}) {
		t.Errorf("seedance aspectRatio = %+v — flat enum fallback", got)
	}
	if got := studio.Parameter("resolution"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("seedance resolution = %+v — unpublished stays unknown", got)
	}
	if got := studio.Parameter("duration"); got.Status != valueobject.StudioCapabilitySupported ||
		!slices.Equal(got.Descriptor.Values, []string{"6", "10"}) {
		t.Errorf("seedance duration = %+v — flat sparse durations are exact", got)
	}
	if got := studio.Parameter("generateAudio"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("seedance generateAudio = %+v — the flat default is not toggle evidence", got)
	}
	if got := studio.Reference("firstFrame"); got.Status != valueobject.StudioCapabilitySupported || got.MaxCount != 1 {
		t.Errorf("seedance firstFrame = %+v — flat fallback", got)
	}
	if got := studio.Reference("lastFrame"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("seedance lastFrame = %+v", got)
	}
	if got := studio.Reference("audio"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("seedance audio = %+v — nil input list leaves audio unknown", got)
	}

	// wan-2.6 exercises the boundaries: a typed output object carrying
	// only generate_audio leaves the other keys on flat evidence — an
	// explicit empty resolutions list is unsupported, absent aspect
	// ratios stay unknown, durations filter -1, fractions, and >600
	// leaving the exact [2,3,4], the typed boolean beats the flat false,
	// and an explicit empty input_modalities refuses every reference —
	// the flat frame list does not leak through. Both listed upstreams
	// carry the same model report, so the automatic route answers it too.
	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("alibaba/wan-2.6"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.Endpoints) != 2 {
		t.Fatalf("endpoints %#v", caps.Endpoints)
	}
	for i, ep := range caps.Endpoints {
		if got := ep.Studio.Parameter("duration"); got.Status != valueobject.StudioCapabilitySupported ||
			!slices.Equal(got.Descriptor.Values, []string{"2", "3", "4"}) {
			t.Errorf("endpoint %d duration = %+v — filtered values stay exact", i, got)
		}
	}
	studio = caps.StudioForEndpoint("")
	if got := studio.Parameter("resolution"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("resolution = %+v — an explicit empty list is unsupported", got)
	}
	if got := studio.Parameter("aspectRatio"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("aspectRatio = %+v — an absent list stays unknown", got)
	}
	if got := studio.Parameter("generateAudio"); got.Status != valueobject.StudioCapabilitySupported ||
		got.Descriptor.Kind != valueobject.MediaOptionBoolean {
		t.Errorf("generateAudio = %+v — the typed boolean beats the flat false", got)
	}
	for _, key := range []string{"firstFrame", "lastFrame", "audio"} {
		if got := studio.Reference(key); got.Status != valueobject.StudioCapabilityUnsupported {
			t.Errorf("Reference(%q) = %+v — an explicit empty input list refuses", key, got)
		}
	}
	if named := caps.StudioForEndpoint("alibaba"); named.Parameter("duration").Status != valueobject.StudioCapabilitySupported {
		t.Errorf("named endpoint duration = %+v", named.Parameter("duration"))
	}

	// sora-2 publishes none of the studio fields: every key stays
	// unknown, on the endpoint and on the automatic route alike.
	caps, err = s.MediaCapabilities(context.Background(), or, "k", model("openai/sora-2"), enum.ModelTypeVideo, false)
	if err != nil {
		t.Fatal(err)
	}
	studio = caps.StudioForEndpoint("")
	for _, key := range []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"} {
		if got := studio.Parameter(key); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("Parameter(%q) = %+v, want unknown", key, got)
		}
	}
	for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
		if got := studio.Reference(key); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("Reference(%q) = %+v, want unknown", key, got)
		}
	}
}

// The count converter clamps reported bounds to what StudioParams can
// send and refuses shapes that cannot describe a count at all.
func TestImageCountParam(t *testing.T) {
	param := func(typ string, values ...string) parameter {
		p := parameter{Type: typ}
		for _, v := range values {
			p.Values = append(p.Values, json.RawMessage(v))
		}
		return p
	}
	rng := func(min, max float64) parameter {
		return parameter{Type: "range", Min: &min, Max: &max}
	}
	bounds := func(d valueobject.MediaOptionDescriptor) (float64, float64) {
		if d.Min == nil || d.Max == nil {
			return -1, -1
		}
		return *d.Min, *d.Max
	}

	d, ok := imageCountParam(rng(1, 10))
	if !ok {
		t.Fatal("range 1–10")
	}
	if lo, hi := bounds(d); lo != 1 || hi != 4 {
		t.Errorf("range 1–10 clamps to [%v,%v], want [1,4]", lo, hi)
	}
	if _, ok := imageCountParam(rng(2, 3)); !ok {
		t.Error("range 2–3 inside the clamp")
	}
	// A numeric enum is an exact allowlist inside the 1–4 domain —
	// sparse sets stay sparse, duplicates collapse, and values outside
	// the domain drop out rather than fail the entry.
	for name, tc := range map[string]struct {
		p    parameter
		want []string
	}{
		"contiguous enum":     {param("enum", "1", "2", "2", "3"), []string{"1", "2", "3"}},
		"sparse enum":         {param("enum", "1", "3"), []string{"1", "3"}},
		"out-of-domain drops": {param("enum", "1", "5", "9"), []string{"1"}},
		"zero drops":          {param("enum", "0", "2"), []string{"2"}},
		"fractional drops":    {param("enum", "1.5", "2"), []string{"2"}},
	} {
		d, ok := imageCountParam(tc.p)
		if !ok {
			t.Errorf("%s: no descriptor", name)
			continue
		}
		if !slices.Equal(d.Values, tc.want) || d.Min != nil || d.Max != nil {
			t.Errorf("%s = values %v bounds %v/%v, want %v discrete", name, d.Values, d.Min, d.Max, tc.want)
		}
	}
	for name, p := range map[string]parameter{
		"non-numeric enum":  param("enum", `"1"`, `"2"`),
		"all out of domain": param("enum", "5", "6"),
		"all fractional":    param("enum", "1.5", "2.5"),
		"empty enum":        param("enum"),
		"out-of-range":      rng(5, 10),
		"negative range":    rng(-3, -1),
		"object type":       {Type: "object"},
	} {
		if _, ok := imageCountParam(p); ok {
			t.Errorf("%s produced a descriptor", name)
		}
	}
	d, ok = imageCountParam(param("boolean"))
	if !ok {
		t.Fatal("boolean support marker")
	}
	if lo, hi := bounds(d); lo != 1 || hi != 4 {
		t.Errorf("boolean marker clamps to [%v,%v], want [1,4]", lo, hi)
	}
}

// The evidence readers keep the authoritative-record rule straight: an
// absent call-owned key is unsupported, a present key whose shape cannot
// describe the fixed type is unknown, and the reference object's max
// decides supported/unsupported/unknown on its own.
func TestImageStudioEdges(t *testing.T) {
	f := 4.5
	zero := 0.0
	neg := -2.0
	studio := imageStudio(map[string]parameter{
		"aspect_ratio": {Type: "integer"}, // present but not string-like
		"size":         {Type: "enum", Values: []json.RawMessage{json.RawMessage(`"auto"`), json.RawMessage(`"large"`)}},
		// n absent → unsupported
	}, nil)
	if got := studio.Parameter("aspectRatio"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("aspectRatio = %+v — a present unusable type is unknown, not unsupported", got)
	}
	if got := studio.Parameter("size"); got.Status != valueobject.StudioCapabilitySupported ||
		!slices.Equal(got.Descriptor.Values, []string{"auto", "large"}) {
		t.Errorf("size = %+v — a string enum keeps its values", got)
	}
	if got := studio.Parameter("count"); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("count = %+v — an absent key is unsupported", got)
	}

	ref := func(p *parameter, inputs []inputModality) valueobject.StudioReferenceCapability {
		supported := map[string]parameter{}
		if p != nil {
			supported["input_references"] = *p
		}
		return imageReferenceCapability(supported, inputs)
	}
	if got := ref(&parameter{Type: "range", Max: &f}, nil); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("fractional max = %+v — cannot be honored", got)
	}
	if got := ref(&parameter{Type: "range", Max: &zero}, nil); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("max 0 = %+v — declares no references", got)
	}
	if got := ref(&parameter{Type: "range", Max: &neg}, nil); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("negative max = %+v", got)
	}
	if got := ref(&parameter{Type: "range"}, nil); got.Status != valueobject.StudioCapabilitySupported || got.MaxCount != 0 {
		t.Errorf("absent max = %+v — supported with no declared bound", got)
	}
	if got := imageReferenceCapability(nil, nil); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("no evidence object = %+v — the record is authoritative", got)
	}
	// The modality's references object wins over the fallback.
	mod := []inputModality{{Type: "image", SupportedInputs: map[string]parameter{
		"references": {Type: "range", Max: &zero},
	}}}
	if got := imageReferenceCapability(map[string]parameter{"input_references": {Type: "range", Max: new(float64(9))}}, mod); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("modality references = %+v — preferred evidence decides", got)
	}
}

// Typed video evidence that cannot describe the fixed type stays unknown
// — never a refusal and never a silent flat fallback — while the flat
// lists still answer the keys no typed entry claims.
func TestVideoStudioEdges(t *testing.T) {
	enumVals := func(values ...string) parameter {
		p := parameter{Type: "enum"}
		for _, v := range values {
			p.Values = append(p.Values, json.RawMessage(v))
		}
		return p
	}

	// duration: an enum is an exact allowlist; a continuous numeric
	// shape clips to the whole-second domain 1–600; anything else is
	// unknown.
	for name, tc := range map[string]struct {
		p    parameter
		want valueobject.StudioCapabilityStatus
	}{
		"string values":   {enumVals(`"4"`, `"6"`), valueobject.StudioCapabilityUnknown},
		"null member":     {enumVals("4", "null", "8"), valueobject.StudioCapabilityUnknown},
		"all invalid":     {enumVals("-1", "0", "700", "2.5"), valueobject.StudioCapabilityUnsupported},
		"sparse survives": {enumVals("4", "6", "8"), valueobject.StudioCapabilitySupported},
		"dedupe and sort": {enumVals("8", "4", "4", "6"), valueobject.StudioCapabilitySupported},
		"string type":     {parameter{Type: "string"}, valueobject.StudioCapabilityUnknown},
		"boolean type":    {parameter{Type: "boolean"}, valueobject.StudioCapabilityUnknown},
		"values on range": {parameter{Type: "range", Min: new(float64(4)), Max: new(float64(8)),
			Values: []json.RawMessage{json.RawMessage("4")}}, valueobject.StudioCapabilityUnknown},
	} {
		got := videoDurationParam(map[string]parameter{"duration": tc.p}, nil)
		if got.Status != tc.want {
			t.Errorf("duration %s = %s, want %s", name, got.Status, tc.want)
		}
	}
	// A continuous shape keeps clipped bounds as an integer descriptor —
	// never widened into an allowlist — and reports unsupported when no
	// whole positive in-domain second remains.
	for name, tc := range map[string]struct {
		p        parameter
		want     valueobject.StudioCapabilityStatus
		min, max float64
	}{
		"range in domain":   {parameter{Type: "range", Min: new(float64(4)), Max: new(float64(8))}, valueobject.StudioCapabilitySupported, 4, 8},
		"integer type":      {parameter{Type: "integer", Min: new(float64(2)), Max: new(float64(5))}, valueobject.StudioCapabilitySupported, 2, 5},
		"number type":       {parameter{Type: "number", Min: new(float64(3)), Max: new(float64(9))}, valueobject.StudioCapabilitySupported, 3, 9},
		"unbounded clips":   {parameter{Type: "range"}, valueobject.StudioCapabilitySupported, 1, 600},
		"bounds clip":       {parameter{Type: "range", Min: new(float64(0.5)), Max: new(float64(900))}, valueobject.StudioCapabilitySupported, 1, 600},
		"fractional bounds": {parameter{Type: "range", Min: new(float64(1.2)), Max: new(float64(2.7))}, valueobject.StudioCapabilitySupported, 1.2, 2.7},
		"no whole second":   {parameter{Type: "range", Min: new(float64(1.2)), Max: new(float64(1.7))}, valueobject.StudioCapabilityUnsupported, 0, 0},
		"below domain":      {parameter{Type: "range", Min: new(float64(-5)), Max: new(float64(0.5))}, valueobject.StudioCapabilityUnsupported, 0, 0},
		"above domain":      {parameter{Type: "range", Min: new(float64(700)), Max: new(float64(800))}, valueobject.StudioCapabilityUnsupported, 0, 0},
	} {
		got := videoDurationParam(map[string]parameter{"duration": tc.p}, nil)
		if got.Status != tc.want {
			t.Errorf("duration %s = %s, want %s", name, got.Status, tc.want)
			continue
		}
		if tc.want == valueobject.StudioCapabilitySupported {
			d := got.Descriptor
			if d.Kind != valueobject.MediaOptionInteger || len(d.Values) != 0 || d.Min == nil || d.Max == nil ||
				*d.Min != tc.min || *d.Max != tc.max {
				t.Errorf("duration %s descriptor = %+v, want integer [%v,%v] continuous", name, d, tc.min, tc.max)
			}
		}
	}
	if got := videoDurationParam(nil, []float64{4, 6, 8}); got.Status != valueobject.StudioCapabilitySupported ||
		!slices.Equal(got.Descriptor.Values, []string{"4", "6", "8"}) {
		t.Errorf("flat sparse durations = %+v", got)
	}
	if got := videoDurationParam(nil, nil); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("absent durations = %+v", got)
	}
	if got := videoDurationParam(nil, []float64{}); got.Status != valueobject.StudioCapabilityUnsupported {
		t.Errorf("explicit empty durations = %+v", got)
	}

	// generate_audio: only a typed boolean supports the toggle.
	for name, p := range map[string]parameter{
		"string type": {Type: "string"},
		"enum type":   enumVals("true"),
		"integer":     {Type: "integer"},
	} {
		if got := videoGenerateAudioParam(map[string]parameter{"generate_audio": p}); got.Status != valueobject.StudioCapabilityUnknown {
			t.Errorf("generate_audio %s = %+v, want unknown", name, got)
		}
	}
	if got := videoGenerateAudioParam(nil); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("absent typed generate_audio = %+v, want unknown", got)
	}
	if got := videoGenerateAudioParam(map[string]parameter{"generate_audio": {Type: "boolean"}}); got.Status != valueobject.StudioCapabilitySupported {
		t.Errorf("typed boolean generate_audio = %+v", got)
	}

	// aspect_ratio/resolution: a typed key that cannot describe the
	// string-like value is unknown; an absent typed key falls back.
	if got := videoStringParam(map[string]parameter{"aspect_ratio": {Type: "integer"}}, "aspect_ratio",
		[]string{"16:9"}, "Aspect ratio"); got.Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("unusable typed aspect_ratio = %+v", got)
	}
	if got := videoStringParam(map[string]parameter{}, "aspect_ratio",
		[]string{"16:9"}, "Aspect ratio"); got.Status != valueobject.StudioCapabilitySupported ||
		!slices.Equal(got.Descriptor.Values, []string{"16:9"}) {
		t.Errorf("typed object without the key falls back = %+v", got)
	}

	// Frame roles: the image modality's role enum decides — listed
	// roles supported, absent roles refused, malformed evidence
	// unknown. An image modality carrying no role evidence at all —
	// the live {"type":"image"} shape — leaves both roles unverified,
	// while an explicit input list with no image modality refuses.
	unknownRefs := func(got, want valueobject.StudioReferenceCapability) {
		t.Helper()
		if got.Status != want.Status || got.MaxCount != want.MaxCount {
			t.Errorf("refs = %+v, want %+v", got, want)
		}
	}
	unk := valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	uns := valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	mod := func(role parameter) []inputModality {
		return []inputModality{{Type: "image", SupportedInputs: map[string]parameter{"role": role}}}
	}
	first, last := videoFrameRefs(mod(enumVals(`"first_frame"`)), []string{"first_frame", "last_frame"})
	unknownRefs(first, valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: 1})
	unknownRefs(last, uns)
	first, last = videoFrameRefs(mod(parameter{Type: "string"}), nil)
	unknownRefs(first, unk)
	unknownRefs(last, unk)
	first, last = videoFrameRefs(mod(enumVals("1", "2")), nil)
	unknownRefs(first, unk)
	unknownRefs(last, unk)
	first, last = videoFrameRefs([]inputModality{{Type: "audio"}}, []string{"first_frame"})
	unknownRefs(first, uns)
	unknownRefs(last, uns)
	first, last = videoFrameRefs([]inputModality{{Type: "image"}}, nil)
	unknownRefs(first, unk)
	unknownRefs(last, unk)
	first, last = videoFrameRefs([]inputModality{{Type: "image", SupportedInputs: map[string]parameter{}}}, nil)
	unknownRefs(first, unk)
	unknownRefs(last, unk)
	first, last = videoFrameRefs(nil, []string{"first_frame"})
	unknownRefs(first, valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: 1})
	unknownRefs(last, uns)
}

func TestDirectCatalog(t *testing.T) {
	s, hits := fixture(t)
	values := func(endpoint, id, key string) []string {
		t.Helper()
		caps, err := s.MediaCapabilities(context.Background(), provider(t, endpoint), "k", model(id), enum.ModelTypeImage, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(caps.Endpoints) == 0 {
			return nil
		}
		for _, d := range caps.Endpoints[0].Options {
			if d.Key == key {
				return d.Values
			}
		}
		return nil
	}
	if got := values("https://api.openai.com/v1", "gpt-image-2.5-sunburst-2026-09-08", "quality"); !slices.Contains(got, "max") {
		t.Errorf("sunburst quality %v — the narrower entry goes first and wins", got)
	}
	if got := values("https://api.openai.com/v1", "gpt-image-2", "quality"); slices.Contains(got, "max") {
		t.Errorf("gpt-image-2 quality %v — max is a 2.5 value", got)
	}
	if got := values("https://api.x.ai/v1", "grok-imagine-image-2.0", "quality"); !slices.Equal(got, []string{"auto", "low", "medium"}) {
		t.Errorf("grok 2.0 quality %v", got)
	}
	if got := values("https://api.x.ai/v1", "grok-imagine-image", "quality"); got != nil {
		t.Errorf("grok-imagine-image quality %v — documented for 2.0 only", got)
	}
	if got := values("https://api.x.ai/v1", "grok-imagine-image", "resolution"); !slices.Equal(got, []string{"1k", "2k"}) {
		t.Errorf("grok resolution %v", got)
	}
	// The ChatGPT plan's Codex image surface documents exactly two
	// options for its gpt-image models — quality and background, no
	// output_format, compression, or moderation.
	caps, err := s.MediaCapabilities(context.Background(), provider(t, "https://chatgpt.com/backend-api/codex"), "k", model("gpt-image-1.5"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 1 || caps.Endpoints[0].Name != "ChatGPT plan" {
		t.Fatalf("chatgpt plan %#v %v", caps, err)
	}
	var keys []string
	for _, d := range caps.Endpoints[0].Options {
		keys = append(keys, d.Key)
	}
	if !slices.Equal(keys, []string{"quality", "background"}) {
		t.Errorf("chatgpt plan options %v — exactly quality and background", keys)
	}
	if got := values("https://chatgpt.com/backend-api/codex", "gpt-image-1.5", "quality"); !slices.Equal(got, []string{"auto", "low", "medium", "high"}) {
		t.Errorf("chatgpt plan quality %v", got)
	}
	if got := values("https://chatgpt.com/backend-api/codex", "gpt-image-1.5", "background"); !slices.Equal(got, []string{"auto", "opaque", "transparent"}) {
		t.Errorf("chatgpt plan background %v", got)
	}
	caps, err = s.MediaCapabilities(context.Background(), provider(t, "https://chatgpt.com/backend-api/codex"), "k", model("flux-schnell"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 0 || !strings.Contains(caps.Reason, "ChatGPT plan") {
		t.Errorf("undocumented plan model %#v %v — the reason names ChatGPT plan", caps, err)
	}
	caps, err = s.MediaCapabilities(context.Background(), provider(t, "http://localhost:20128/v1"), "k", model("openai/gpt-image-2"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 0 || caps.Reason == "" {
		t.Errorf("aggregator %#v %v — no metadata, no options", caps, err)
	}
	caps, err = s.MediaCapabilities(context.Background(), provider(t, "https://api.x.ai/v1"), "k", model("grok-imagine-video"), enum.ModelTypeVideo, false)
	if err != nil || len(caps.Endpoints) != 0 {
		t.Errorf("xAI video %#v %v — the request's own fields cover what xAI documents", caps, err)
	}
	if len(*hits) != 0 {
		t.Errorf("a catalog answer read the network: %v", *hits)
	}
}

// The studio report is verified evidence for the exact listed OpenAI image
// ids only — size, count, and image references are the safe common subset.
// Every other host, media, or id answers all-unknown: never a prefix or
// family guess.
func TestStudioCapabilitiesReport(t *testing.T) {
	s, _ := fixture(t)
	openai := provider(t, "https://api.openai.com/v1")

	assertUnknown := func(t *testing.T, caps valueobject.MediaCapabilities) {
		t.Helper()
		studio := caps.StudioForEndpoint("")
		for _, key := range []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"} {
			if got := studio.Parameter(key); got.Status != valueobject.StudioCapabilityUnknown {
				t.Errorf("Parameter(%q) = %+v, want unknown", key, got)
			}
		}
		for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
			if got := studio.Reference(key); got.Status != valueobject.StudioCapabilityUnknown {
				t.Errorf("Reference(%q) = %+v, want unknown", key, got)
			}
		}
	}

	for _, id := range studioModels {
		caps, err := s.MediaCapabilities(context.Background(), openai, "k", model(id), enum.ModelTypeImage, false)
		if err != nil {
			t.Fatal(err)
		}
		size := caps.StudioForEndpoint("").Parameter("size")
		if size.Status != valueobject.StudioCapabilitySupported || size.Descriptor.Key != "size" ||
			size.Descriptor.Kind != valueobject.MediaOptionEnum ||
			!slices.Equal(size.Descriptor.Values, []string{"1024x1024", "1536x1024", "1024x1536"}) {
			t.Errorf("%s size = %+v", id, size)
		}
		count := caps.StudioForEndpoint("").Parameter("count")
		if count.Status != valueobject.StudioCapabilitySupported || count.Descriptor.Key != "n" ||
			count.Descriptor.Kind != valueobject.MediaOptionInteger ||
			count.Descriptor.Min == nil || *count.Descriptor.Min != 1 ||
			count.Descriptor.Max == nil || *count.Descriptor.Max != 4 {
			t.Errorf("%s count = %+v", id, count)
		}
		if img := caps.StudioForEndpoint("").Reference("image"); img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != 16 {
			t.Errorf("%s image reference = %+v", id, img)
		}
		for _, key := range []string{"aspectRatio", "resolution", "duration", "generateAudio"} {
			if got := caps.StudioForEndpoint("").Parameter(key); got.Status != valueobject.StudioCapabilityUnknown {
				t.Errorf("%s Parameter(%q) = %+v, want unknown", id, key, got)
			}
		}
		for _, key := range []string{"firstFrame", "lastFrame", "audio"} {
			if got := caps.StudioForEndpoint("").Reference(key); got.Status != valueobject.StudioCapabilityUnknown {
				t.Errorf("%s Reference(%q) = %+v, want unknown", id, key, got)
			}
		}
	}

	for _, c := range []struct {
		name     string
		endpoint string
		media    enum.ModelType
		id       string
	}{
		{"older unlisted id", "https://api.openai.com/v1", enum.ModelTypeImage, "gpt-image-2"},
		{"prefix-shaped unlisted id", "https://api.openai.com/v1", enum.ModelTypeImage, "gpt-image-2.5-sunburst-2027"},
		{"right id wrong host", "https://api.x.ai/v1", enum.ModelTypeImage, "gpt-image-2.5-sunburst"},
		{"right host wrong media", "https://api.openai.com/v1", enum.ModelTypeVideo, "gpt-image-2.5-sunburst"},
		{"aggregated route without evidence", "https://openrouter.ai/api/v1", enum.ModelTypeVideo, "openai/sora-2"},
	} {
		caps, err := s.MediaCapabilities(context.Background(), provider(t, c.endpoint), "k", model(c.id), c.media, false)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		assertUnknown(t, caps)
	}
}

// Speech, speech-to-text, and music defaults are the fields their
// adapters send for the provider's API family: a Gemini voice takes no
// speed, Anthropic's own API takes none at all — while a messages text
// wire on an OpenAI-compatible host keeps the OpenAI speech options.
func TestAudioDefaultsFollowTheAPIFamily(t *testing.T) {
	s := New(nil)
	keys := func(endpoint string, style enum.Style, media enum.ModelType) []string {
		t.Helper()
		prov, err := aggregate.NewProvider("p", "", endpoint, style)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := entity.NewModel("m")
		m.SetModelType(media)
		caps, err := s.MediaCapabilities(t.Context(), &prov, "", m, media, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(caps.Endpoints) == 0 {
			return nil
		}
		var out []string
		for _, d := range caps.Endpoints[0].Options {
			out = append(out, d.Key)
		}
		return out
	}
	for _, c := range []struct {
		endpoint string
		style    enum.Style
		media    enum.ModelType
		want     []string
	}{
		{"https://example.test/v1", enum.StyleCompletion, enum.ModelTypeSpeech, []string{"voice", "instructions", "speed"}},
		{"https://api.mistral.ai/v1", enum.StyleCompletion, enum.ModelTypeSpeech, []string{"voice"}},
		{"https://api.mistral.ai/v1", enum.StyleCompletion, enum.ModelTypeTranscription, []string{"language", "prompt"}},
		{"https://example.test/v1", enum.StyleGenerateContent, enum.ModelTypeSpeech, []string{"voice", "instructions"}},
		{"https://example.test/v1", enum.StyleCompletion, enum.ModelTypeTranscription, []string{"language", "prompt"}},
		{"https://example.test/v1", enum.StyleGenerateContent, enum.ModelTypeTranscription, []string{"language", "prompt"}},
		{"https://api.anthropic.com/v1", enum.StyleMessages, enum.ModelTypeSpeech, nil},
		{"https://example.test/v1", enum.StyleMessages, enum.ModelTypeSpeech, []string{"voice", "instructions", "speed"}},
		{"https://example.test/v1", enum.StyleCompletion, enum.ModelTypeMusic, []string{"duration"}},
		{"https://example.test/v1", enum.StyleGenerateContent, enum.ModelTypeMusic, []string{"duration"}},
		{"https://api.anthropic.com/v1", enum.StyleMessages, enum.ModelTypeMusic, nil},
	} {
		if got := keys(c.endpoint, c.style, c.media); !slices.Equal(got, c.want) {
			t.Errorf("%s %s %s: %v, want %v", c.endpoint, c.style, c.media, got, c.want)
		}
	}
}

// NanoGPT's image options live at images/models/<id>/endpoints, read live
// per model. The shape below is the answer NanoGPT gave for
// bytedance/seedream-v5.5, cut to the fields the reader uses.
const nanoSeedream = `{"id":"bytedance/seedream-v5.5","endpoints":[{"provider_name":"Doubao","provider_slug":"doubao","provider_tag":null,
"supported_parameters":{"resolutions":["1k","1.5k","2k"],"aspect_ratio":["auto","1:1","16:9"],"max_output_images":4,"max_input_images":10},
"capabilities":{"image_generation":true,"image_to_image":true,"inpainting":false}}]}`

func nanoFixture(t *testing.T) (*Service, *[]string) {
	t.Helper()
	var hits []string
	routes := map[string]string{
		"/api/v1/images/models/bytedance/seedream-v5.5/endpoints": nanoSeedream,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.EscapedPath())
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}})), &hits
}

// NanoGPT answers one implicit endpoint — no slug, no tag — so nothing
// can be pinned and no provider options exist.
func TestNanoGPTImageCapabilities(t *testing.T) {
	s, hits := nanoFixture(t)
	nano := provider(t, "https://nano-gpt.com/api/v1")

	caps, err := s.MediaCapabilities(context.Background(), nano, "k", model("bytedance/seedream-v5.5"), enum.ModelTypeImage, false)
	if err != nil {
		t.Fatal(err)
	}
	if caps.Aggregated || len(caps.Endpoints) != 1 {
		t.Fatalf("caps %#v", caps)
	}
	ep := caps.Endpoints[0]
	if ep.Name != "NanoGPT" || ep.Slug != "" || ep.Tag != "" {
		t.Errorf("endpoint %#v — one implicit endpoint, never pinnable", ep)
	}
	if got := keys(ep.Options); !slices.Equal(got, []string{"resolution"}) {
		t.Errorf("options %v", got)
	}
	res := ep.Options[0]
	if res.Kind != valueobject.MediaOptionEnum || !slices.Equal(res.Values, []string{"1k", "1.5k", "2k"}) {
		t.Errorf("resolution %#v", res)
	}
	st := caps.StudioForEndpoint("")
	ar := st.Parameter("aspectRatio")
	if ar.Status != valueobject.StudioCapabilitySupported || ar.Descriptor.Key != "aspect_ratio" ||
		ar.Descriptor.Label != "Aspect ratio" || !slices.Equal(ar.Descriptor.Values, []string{"auto", "1:1", "16:9"}) {
		t.Errorf("aspectRatio %#v", ar)
	}
	count := st.Parameter("count")
	if count.Status != valueobject.StudioCapabilitySupported || count.Descriptor.Key != "n" ||
		count.Descriptor.Label != "Count" || count.Descriptor.Kind != valueobject.MediaOptionInteger ||
		*count.Descriptor.Min != 1 || *count.Descriptor.Max != 4 {
		t.Errorf("count %#v", count)
	}
	if st.Parameter("size").Status != valueobject.StudioCapabilityUnknown {
		t.Errorf("size %#v — NanoGPT takes no size field", st.Parameter("size"))
	}
	img := st.Reference("image")
	if img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != 10 {
		t.Errorf("image reference %#v", img)
	}

	// The implicit endpoint applies like a direct provider's: a saved
	// resolution option is sendable, and nothing can be pinned.
	opts, err := valueobject.NewMediaOptions("", map[string]any{"resolution": "2k"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := caps.Apply(opts)
	if err != nil || applied.Values["resolution"] != "2k" || applied.Pin != "" {
		t.Fatalf("apply = %#v err %v", applied, err)
	}

	// The read is cached like the OpenRouter answer.
	before := len(*hits)
	if _, err := s.MediaCapabilities(context.Background(), nano, "k", model("bytedance/seedream-v5.5"), enum.ModelTypeImage, false); err != nil {
		t.Fatal(err)
	}
	if len(*hits) != before {
		t.Error("a second read within the TTL went to the provider")
	}
}

// Fields of another shape never fail the read: an aspect_ratio object
// reads unknown, an absent one unsupported, and a missing max makes the
// reference evidence fall back to image_to_image.
func TestNanoGPTImageCapabilitiesOddShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		params string
		caps   string
		want   valueobject.StudioCapabilityStatus
		max    int
	}{
		"aspect object":  {`"aspect_ratio":{"min":"1:4","max":"4:1"},"max_input_images":10`, `"image_to_image":true`, valueobject.StudioCapabilityUnknown, 10},
		"aspect absent":  {`"max_input_images":10`, `"image_to_image":true`, valueobject.StudioCapabilityUnsupported, 10},
		"no input max":   {`"aspect_ratio":["1:1"]`, `"image_to_image":true`, valueobject.StudioCapabilitySupported, 0},
		"i2i false":      {`"max_input_images":10`, `"image_to_image":false`, valueobject.StudioCapabilityUnsupported, 10},
		"i2i not stated": {`"aspect_ratio":["1:1"],"max_input_images":10`, ``, valueobject.StudioCapabilitySupported, 10},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"id":"m/x","endpoints":[{"supported_parameters":{` + tc.params + `},"capabilities":{` + tc.caps + `}}]}`))
			}))
			defer srv.Close()
			s := New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}))
			nano := provider(t, "https://nano-gpt.com/api/v1")
			caps, err := s.MediaCapabilities(context.Background(), nano, "k", model("m/x"), enum.ModelTypeImage, false)
			if err != nil {
				t.Fatal(err)
			}
			st := caps.StudioForEndpoint("")
			if got := st.Parameter("aspectRatio").Status; got != tc.want {
				t.Errorf("aspectRatio = %v, want %v", got, tc.want)
			}
			img := st.Reference("image")
			if tc.max == 0 {
				if img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != 0 {
					t.Errorf("image = %#v, want supported with no maximum", img)
				}
			} else if img.Status != valueobject.StudioCapabilitySupported || img.MaxCount != tc.max {
				t.Errorf("image = %#v, want supported MaxCount %d", img, tc.max)
			}
		})
	}
}

// A model NanoGPT does not publish options for gets a reason, not an
// error; video keeps the generic "publishes no generation options".
func TestNanoGPTImageCapabilitiesNotFound(t *testing.T) {
	s, hits := nanoFixture(t)
	nano := provider(t, "https://nano-gpt.com/api/v1")
	caps, err := s.MediaCapabilities(context.Background(), nano, "k", model("unknown/model"), enum.ModelTypeImage, false)
	if err != nil || len(caps.Endpoints) != 0 || !strings.Contains(caps.Reason, "publishes no image options") {
		t.Fatalf("caps %#v err %v — a 404 is an answer, not a failure", caps, err)
	}
	if (*hits)[len(*hits)-1] != "/api/v1/images/models/unknown/model/endpoints" {
		t.Errorf("path %q", (*hits)[len(*hits)-1])
	}

	caps, err = s.MediaCapabilities(context.Background(), nano, "k", model("bytedance/seedream-v5.5"), enum.ModelTypeVideo, false)
	if err != nil || len(caps.Endpoints) != 0 || !strings.Contains(caps.Reason, "publishes no generation options") {
		t.Fatalf("video caps %#v err %v", caps, err)
	}
}
