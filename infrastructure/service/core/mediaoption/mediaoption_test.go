package coremediaoption

import (
	"context"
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
{"provider_name":"Google Vertex","provider_slug":"google-vertex/us","provider_tag":"google-vertex/us","supported_parameters":{"resolution":{"type":"enum","values":["1K","2K"]}},"allowed_passthrough_parameters":["cachedContent"]},
{"provider_name":"Google AI Studio","provider_slug":"google-ai-studio","provider_tag":null,"supported_parameters":{"resolution":{"type":"enum","values":["1K"]}},"allowed_passthrough_parameters":["cachedContent"]}]}`
	videoModels = `{"data":[
{"id":"google/veo-3.1","seed":true,"allowed_passthrough_parameters":["personGeneration","negativePrompt"]},
{"id":"bytedance/seedance-2.0","seed":false,"allowed_passthrough_parameters":["watermark","req_key"]},
{"id":"minimax/hailuo-2.3","seed":null,"allowed_passthrough_parameters":["prompt_optimizer"]}]}`
	veoEndpoints     = `{"data":{"id":"google/veo-3.1","endpoints":[{"provider_name":"Google","tag":"google-vertex"},{"provider_name":"Google","tag":"google-vertex"}]}}`
	seedEndpoints    = `{"data":{"id":"bytedance/seedance-2.0","endpoints":[{"provider_name":"Seed","tag":"seed"}]}}`
	minimaxEndpoints = `{"data":{"id":"minimax/hailuo-2.3","endpoints":[]}}`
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
