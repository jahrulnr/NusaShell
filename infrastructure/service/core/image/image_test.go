package coreimage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

var png = []byte("\x89PNG\r\n\x1a\n0000IHDR")

// redirect sends every request to srv, keeping the path, so a provider
// keyed off its real host (openrouter.ai) can be served locally.
type redirect struct{ srv *httptest.Server }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func service(srv *httptest.Server) *Service {
	return New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}))
}

func provider(t *testing.T, endpoint string, style enum.Style) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("p", "", endpoint, style)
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

func TestOpenRouterImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/images" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body struct {
			Model          string `json:"model"`
			Prompt         string `json:"prompt"`
			N              int    `json:"n"`
			AspectRatio    string `json:"aspect_ratio"`
			ResponseFormat string `json:"response_format"`
			Refs           []struct {
				Type     string `json:"type"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"input_references"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "recraft/x" || body.Prompt != "a fox" || body.N != 2 || body.AspectRatio != "16:9" || body.ResponseFormat != "b64_json" {
			t.Errorf("body = %+v", body)
		}
		if len(body.Refs) != 1 || body.Refs[0].Type != "image_url" || !strings.HasPrefix(body.Refs[0].ImageURL.URL, "data:image/png;base64,") {
			t.Errorf("refs = %+v", body.Refs)
		}
		b64 := base64.StdEncoding.EncodeToString(png)
		_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"`+b64+`","media_type":"image/png"},{"b64_json":"`+b64+`"}]}`)
	}))
	defer srv.Close()
	got, err := service(srv).GenerateImage(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", "", model("recraft/x"),
		dservice.ImageRequest{Prompt: "a fox", AspectRatio: "16:9", Count: 2, References: []dservice.Media{{MediaType: "image/png", Data: png}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].MediaType != "image/png" || got[1].MediaType != "image/png" || string(got[1].Data) != string(png) {
		t.Fatalf("got %+v", got)
	}
}

// A provider whose text turns speak messages still serves images through
// its OpenAI-shaped surface: the wire style chooses the text path only,
// never whether the provider's other surfaces exist.
func TestMessagesStyleKeepsTheOpenAIImageSurface(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/v1/images" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		b64 := base64.StdEncoding.EncodeToString(png)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+b64+`","media_type":"image/png"}]}`)
	}))
	defer srv.Close()
	got, err := service(srv).GenerateImage(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleMessages), "k", "", model("recraft/x"),
		dservice.ImageRequest{Prompt: "a fox"})
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || len(got) != 1 || got[0].MediaType != "image/png" {
		t.Fatalf("requests %d got %+v", requests, got)
	}
}

// The compatible long tail answers /images/generations, sometimes with a
// URL; the adapter fetches it, with the key only on the provider's host.
func TestCompatibleGenerationsDownloadsURL(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["aspect_ratio"] != "1:1" || body["model"] != "flux" {
				t.Errorf("body = %v", body)
			}
			_, _ = io.WriteString(w, `{"data":[{"url":"`+srv.URL+`/files/a.png"}]}`)
		case "/files/a.png":
			if r.Header.Get("Authorization") != "Bearer k" {
				t.Errorf("same-host download lost its key")
			}
			_, _ = w.Write(png)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}))
	got, err := s.GenerateImage(context.Background(), provider(t, srv.URL+"/v1", enum.StyleCompletion), "k", "", model("flux"),
		dservice.ImageRequest{Prompt: "p", AspectRatio: "1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MediaType != "image/png" {
		t.Fatalf("got %+v", got)
	}
}

func TestOpenAIEditsSendFilesAndMapAspect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/edits" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("size") != "1024x1536" || r.FormValue("model") != "gpt-image-1" || len(r.MultipartForm.File["image[]"]) != 2 {
			t.Errorf("form = %v files %v", r.MultipartForm.Value, r.MultipartForm.File)
		}
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`"}]}`)
	}))
	defer srv.Close()
	ref := dservice.Media{MediaType: "image/png", Data: png}
	_, err := service(srv).GenerateImage(context.Background(), provider(t, "https://api.openai.com/v1", enum.StyleResponses), "k", "", model("gpt-image-1"),
		dservice.ImageRequest{Prompt: "p", AspectRatio: "9:16", References: []dservice.Media{ref, ref}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestGeminiImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-3.1-flash-image:generateContent" || r.Header.Get("x-goog-api-key") != "k" {
			t.Errorf("request %s key %q", r.URL.Path, r.Header.Get("x-goog-api-key"))
		}
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"responseModalities":["TEXT","IMAGE"]`) || !strings.Contains(string(raw), `"aspectRatio":"4:3"`) {
			t.Errorf("body = %s", raw)
		}
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"here"},{"inlineData":{"mimeType":"image/png","data":"`+base64.StdEncoding.EncodeToString(png)+`"}}]}}]}`)
	}))
	defer srv.Close()
	got, err := New(coremedia.New(coremedia.Options{})).GenerateImage(context.Background(),
		provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k", "", model("google/gemini-3.1-flash-image"),
		dservice.ImageRequest{Prompt: "p", AspectRatio: "4:3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0].Data) != string(png) {
		t.Fatalf("got %+v", got)
	}
}

func TestImageRejectionKeepsProviderMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down","code":429}}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", "", model("m"),
		dservice.ImageRequest{Prompt: "p"})
	var ae *apperror.AppError
	if !errors.As(err, &ae) || ae.StatusCode() != 429 || ae.Message != "slow down" || ae.RetryAfter() == 0 {
		t.Fatalf("err = %#v", err)
	}
	if _, err := service(srv).GenerateImage(context.Background(), provider(t, "https://api.anthropic.com/v1", enum.StyleMessages), "k", "", model("m"),
		dservice.ImageRequest{Prompt: "p"}); err == nil {
		t.Fatal("messages surface accepted an image request")
	}
}

// The model's checked options ride the OpenRouter body: values at the top
// level beside the call's own fields, the pin strict, provider options
// under the exact slug. With none, the body carries no provider object.
func TestOpenRouterImageOptions(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(png) + `"}]}`))
	}))
	defer srv.Close()
	s := service(srv)
	or := provider(t, "https://openrouter.ai/api/v1", enum.StyleCompletion)
	if _, err := s.GenerateImage(context.Background(), or, "k", "", model("openai/gpt-image-2"), dservice.ImageRequest{Prompt: "cat"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := bodies[0]["provider"]; ok {
		t.Errorf("no options sent a provider object: %v", bodies[0])
	}
	_, err := s.GenerateImage(context.Background(), or, "k", "", model("openai/gpt-image-2"), dservice.ImageRequest{Prompt: "cat", Size: "1024x1024",
		Options: valueobject.MediaRequestOptions{Pin: "openai", Slug: "openai",
			Values: map[string]any{"quality": "high", "size": "9x9"}, ProviderOptions: map[string]any{"moderation": "low"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(bodies[1])
	want := `{"model":"openai/gpt-image-2","n":1,"prompt":"cat","provider":{"allow_fallbacks":false,"only":["openai"],"options":{"openai":{"moderation":"low"}}},"quality":"high","response_format":"b64_json","size":"1024x1024"}`
	if string(got) != want {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}

	direct := provider(t, "https://api.openai.com/v1", enum.StyleCompletion)
	_, err = s.GenerateImage(context.Background(), direct, "k", "", model("gpt-image-2"), dservice.ImageRequest{Prompt: "cat", AspectRatio: "16:9",
		Options: valueobject.MediaRequestOptions{Values: map[string]any{"moderation": "low", "output_compression": 80.0, "size": "9x9"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = json.Marshal(bodies[2])
	want = `{"model":"gpt-image-2","moderation":"low","n":1,"output_compression":80,"prompt":"cat","size":"1536x1024"}`
	if string(got) != want {
		t.Errorf("direct body\n got %s\nwant %s — values beside the call's own fields, no provider object", got, want)
	}

	gemini := provider(t, "https://generativelanguage.googleapis.com/v1beta", enum.StyleGenerateContent)
	_, err = s.GenerateImage(context.Background(), gemini, "k", "", model("gemini-3.1-flash-image"), dservice.ImageRequest{Prompt: "cat",
		Options: valueobject.MediaRequestOptions{Values: map[string]any{"quality": "high"}}})
	if err == nil || len(bodies) != 3 {
		t.Errorf("a surface without options took them: err %v, requests %d", err, len(bodies))
	}
}

func TestOpenAIEditsCarryOptions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		if r.FormValue("quality") != "high" || r.FormValue("output_compression") != "80" {
			t.Errorf("form = %v", r.MultipartForm.Value)
		}
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`"}]}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), provider(t, "https://api.openai.com/v1", enum.StyleResponses), "k", "", model("gpt-image-2"),
		dservice.ImageRequest{Prompt: "p", References: []dservice.Media{{MediaType: "image/png", Data: png}},
			Options: valueobject.MediaRequestOptions{Values: map[string]any{"quality": "high", "output_compression": 80.0}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestXAIImagesAreJSON(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content type %q: xAI refuses multipart", r.Header.Get("Content-Type"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`","mime_type":"image/png"}]}`)
	}))
	defer srv.Close()
	s := service(srv)
	xai := provider(t, "https://api.x.ai/v1", enum.StyleCompletion)
	ref := dservice.Media{MediaType: "image/png", Data: png}

	got, err := s.GenerateImage(context.Background(), xai, "k", "", model("grok-imagine-image-2.0"), dservice.ImageRequest{Prompt: "cat", AspectRatio: "16:9", Size: "2K",
		Options: valueobject.MediaRequestOptions{Values: map[string]any{"quality": "medium"}}})
	if err != nil || len(got) != 1 || got[0].MediaType != "image/png" {
		t.Fatalf("got %+v %v", got, err)
	}
	b, _ := json.Marshal(bodies[0])
	if want := `{"aspect_ratio":"16:9","model":"grok-imagine-image-2.0","n":1,"prompt":"cat","quality":"medium","resolution":"2k","response_format":"b64_json"}`; string(b) != want {
		t.Errorf("body\n got %s\nwant %s — a size tier becomes xAI's resolution, no size field", b, want)
	}

	if _, err := s.GenerateImage(context.Background(), xai, "k", "", model("grok-imagine-image"), dservice.ImageRequest{Prompt: "p", References: []dservice.Media{ref}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GenerateImage(context.Background(), xai, "k", "", model("grok-imagine-image"), dservice.ImageRequest{Prompt: "p", References: []dservice.Media{ref, ref}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []string{"/v1/images/generations", "/v1/images/edits", "/v1/images/edits"}) {
		t.Errorf("paths %v", paths)
	}
	one, _ := bodies[1]["image"].(map[string]any)
	many, _ := bodies[2]["images"].([]any)
	if !strings.HasPrefix(fmt.Sprint(one["url"]), "data:image/png;base64,") || len(many) != 2 || bodies[2]["image"] != nil {
		t.Errorf("edit references: one %v, many %v", bodies[1], bodies[2])
	}

	n := len(paths)
	if _, err := s.GenerateImage(context.Background(), xai, "k", "", model("grok-imagine-image"), dservice.ImageRequest{Prompt: "p", Size: "1024x1024"}); err == nil {
		t.Error("a pixel size reached xAI, which takes a tier")
	}
	if _, err := s.GenerateImage(context.Background(), xai, "k", "", model("grok-imagine-image"), dservice.ImageRequest{Prompt: "p", References: make([]dservice.Media, 6)}); err == nil {
		t.Error("more references than xAI takes were sent")
	}
	if len(paths) != n {
		t.Error("a refused call reached the provider")
	}
}

func TestImageCountCeiling(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), provider(t, "https://api.openai.com/v1", enum.StyleResponses), "k", "", model("gpt-image-2"),
		dservice.ImageRequest{Prompt: "p", Count: maxCount + 1})
	if err == nil || !strings.Contains(err.Error(), "count must be at most") {
		t.Fatalf("err %v: an over-ceiling count must stop before the wire", err)
	}
	if hits != 0 {
		t.Fatalf("provider was called %d times", hits)
	}
}

func TestImageAnswerAboveCeilingFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.StdEncoding.EncodeToString(png)
		var rows []string
		for range maxCount + 1 {
			rows = append(rows, `{"b64_json":"`+b64+`","media_type":"image/png"}`)
		}
		_, _ = io.WriteString(w, `{"created":1,"data":[`+strings.Join(rows, ",")+`]}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", "", model("recraft/x"),
		dservice.ImageRequest{Prompt: "p"})
	if err == nil || !strings.Contains(err.Error(), "above the") {
		t.Fatalf("err %v: excess upstream images must fail, not silently pass through", err)
	}
}

// 9router has no edit route: references go in the generations body as
// data URLs; without them the plain generations body serves.
func TestNineRouterImageReferences(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`"}]}`)
	}))
	defer srv.Close()
	s := service(srv)
	nine := provider(t, "http://localhost:20128/v1", enum.StyleCompletion)
	if err := nine.SetAggregator(enum.AggregatorNineRouter); err != nil {
		t.Fatal(err)
	}
	ref := dservice.Media{MediaType: "image/png", Data: png}
	for _, refs := range [][]dservice.Media{{ref}, {ref, ref}, nil} {
		if _, err := s.GenerateImage(context.Background(), nine, "k", "", model("gemini/gemini-3.1-flash-image"), dservice.ImageRequest{Prompt: "p", References: refs}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(paths, []string{"/v1/images/generations", "/v1/images/generations", "/v1/images/generations"}) {
		t.Errorf("paths %v — 9router has no images/edits", paths)
	}
	if one, _ := bodies[0]["image"].(string); !strings.HasPrefix(one, "data:image/png;base64,") {
		t.Errorf("one reference: %v", bodies[0])
	}
	if many, _ := bodies[1]["images"].([]any); len(many) != 2 {
		t.Errorf("references: %v", bodies[1])
	}
	if bodies[2]["image"] != nil || bodies[2]["images"] != nil {
		t.Errorf("no reference: %v", bodies[2])
	}
}

// The ChatGPT plan's Codex image surface: JSON generations and edits,
// the account header a sign-in carries, and base64-only answers.
func chatGPTProvider(t *testing.T) *aggregate.Provider {
	t.Helper()
	return provider(t, "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
}

func TestChatGPTImageGeneration(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/codex/images/generations" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer t2" || r.Header.Get("ChatGPT-Account-ID") != "acct-1" || r.Header.Get("originator") != "codex_cli_rs" {
			t.Errorf("headers auth=%q account=%q originator=%q", r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-ID"), r.Header.Get("originator"))
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content type %q — the plan surface is JSON only", ct)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`","media_type":"image/png"}]}`)
	}))
	defer srv.Close()
	got, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "acct-1", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "a fox", AspectRatio: "16:9",
			Options: valueobject.MediaRequestOptions{Values: map[string]any{"quality": "high"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MediaType != "image/png" || string(got[0].Data) != string(png) {
		t.Fatalf("got %+v", got)
	}
	want := map[string]any{"model": "gpt-image-1.5", "prompt": "a fox", "size": "1536x1024", "quality": "high"}
	if !reflect.DeepEqual(bodies[0], want) {
		t.Errorf("body\n got %v\nwant %v — model, prompt, pixel size, checked options; never n or aspect_ratio", bodies[0], want)
	}
}

func TestChatGPTImageEditIsJSONDataURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/codex/images/edits" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body struct {
			Images []struct {
				ImageURL string `json:"image_url"`
			} `json:"images"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Images) != 2 {
			t.Fatalf("images = %+v", body.Images)
		}
		for _, im := range body.Images {
			if !strings.HasPrefix(im.ImageURL, "data:image/png;base64,") {
				t.Errorf("image_url %q — a data URL, not multipart", im.ImageURL)
			}
		}
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(png)+`"}]}`)
	}))
	defer srv.Close()
	ref := dservice.Media{MediaType: "image/png", Data: png}
	got, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "add a hat", References: []dservice.Media{ref, ref}})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestChatGPTImageCountIsOne(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p", Count: 2})
	if apperror.As(err).StatusCode() != 400 || err.Error() != "the ChatGPT plan makes one image per call" {
		t.Fatalf("err %v", err)
	}
	if hits != 0 {
		t.Fatalf("provider was called %d times", hits)
	}
}

func TestChatGPTImageB64Cap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+strings.Repeat("A", chatGPTImageMaxB64+1)+`"}]}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p"})
	if apperror.As(err).StatusCode() != 502 || err.Error() != "the ChatGPT plan answered an image above 32 MiB" {
		t.Fatalf("err %v", err)
	}
}

func TestChatGPTImageBodyOverLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Over the request Limit (cap + 1 MiB slack) before decode ever runs.
		_, _ = io.WriteString(w, `{"data":[{"b64_json":"`+strings.Repeat("A", chatGPTImageMaxB64+1<<20)+`"}]}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p"})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err %v — a body past the limit must fail as too large", err)
	}
}

func TestChatGPTImagePlanLimit(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unix resets_at", `{"error":{"type":"usage_limit_reached","message":"slow down","resets_at":1765800000}}`,
			"the ChatGPT plan's usage limit is reached; it resets at " + time.Unix(1765800000, 0).UTC().Format(time.RFC3339)},
		{"rfc3339 resets_at", `{"error":{"type":"usage_limit_reached","message":"slow down","resets_at":"2026-01-02T03:04:05Z"}}`,
			"the ChatGPT plan's usage limit is reached; it resets at 2026-01-02T03:04:05Z"},
		{"top-level resets_at", `{"type":"usage_limit_reached","resets_at":1765800000}`,
			"the ChatGPT plan's usage limit is reached; it resets at " + time.Unix(1765800000, 0).UTC().Format(time.RFC3339)},
		{"no reset", `{"error":{"code":"usage_limit_reached","message":"slow down"}}`,
			"the ChatGPT plan's usage limit is reached"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
				dservice.ImageRequest{Prompt: "p"})
			ae := apperror.As(err)
			if ae.StatusCode() != 429 || ae.Code() != "provider_plan_limit_reached" || ae.Error() != tc.want {
				t.Fatalf("err = %v (code %q)", ae, ae.Code())
			}
			if !ae.IsUpstream() {
				t.Error("the remapped 429 lost its upstream mark")
			}
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"rate_limit","message":"slow down"}}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p"})
	if ae := apperror.As(err); ae.StatusCode() != 429 || ae.Code() == "provider_plan_limit_reached" {
		t.Fatalf("a plain 429 must keep the generic mapping: %v (code %q)", ae, ae.Code())
	}
}

func TestChatGPTImageSignInRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"token expired"}}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p"})
	ae := apperror.As(err)
	if ae.StatusCode() != 401 || ae.Error() != "the ChatGPT plan did not accept the sign-in — sign in again on its card in Settings → Providers" {
		t.Fatalf("err = %v", ae)
	}
}

func TestChatGPTImageRejectsURLAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"url":"https://files.example.com/a.png"}]}`)
	}))
	defer srv.Close()
	_, err := service(srv).GenerateImage(context.Background(), chatGPTProvider(t), "t2", "", model("gpt-image-1.5"),
		dservice.ImageRequest{Prompt: "p"})
	if apperror.As(err).StatusCode() != 502 || err.Error() != "the ChatGPT plan answered an image link, not image data" {
		t.Fatalf("err %v", err)
	}
}
