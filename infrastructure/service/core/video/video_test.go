package corevideo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

var mp4 = []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")

type redirect struct{ srv *httptest.Server }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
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

// OpenRouter: submit the JSON job with frames and an audio reference,
// poll until completed, then fetch the unsigned URL with the key.
func TestOpenRouterVideoJob(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s without key", r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/videos":
			var body struct {
				Model    string `json:"model"`
				Duration int    `json:"duration"`
				Frames   []struct {
					Type      string `json:"type"`
					FrameType string `json:"frame_type"`
				} `json:"frame_images"`
				Refs []struct {
					Type     string `json:"type"`
					AudioURL struct {
						URL string `json:"url"`
					} `json:"audio_url"`
				} `json:"input_references"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model != "google/veo-3.1" || body.Duration != 8 || len(body.Frames) != 1 || body.Frames[0].FrameType != "first_frame" {
				t.Errorf("body = %+v", body)
			}
			if len(body.Refs) != 1 || body.Refs[0].Type != "audio_url" || !strings.HasPrefix(body.Refs[0].AudioURL.URL, "data:audio/mpeg;base64,") {
				t.Errorf("refs = %+v", body.Refs)
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job1","polling_url":"x","status":"pending"}`)
		case r.URL.Path == "/api/v1/videos/job1":
			if polls.Add(1) < 3 {
				_, _ = io.WriteString(w, `{"id":"job1","status":"in_progress","progress":40}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"job1","status":"completed","unsigned_urls":["/api/v1/videos/job1/content?index=0"]}`)
		case r.URL.Path == "/api/v1/videos/job1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}), time.Millisecond)
	var seen []string
	got, err := s.GenerateVideo(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", model("google/veo-3.1"),
		dservice.VideoRequest{
			Prompt: "waves", Duration: 8,
			FirstFrame: &dservice.Media{MediaType: "image/png", Data: []byte("png")},
			References: []dservice.Media{{MediaType: "audio/mpeg", Data: []byte("mp3")}},
		}, func(s string) { seen = append(seen, s) })
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "video/mp4" || string(got.Data) != string(mp4) {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	if len(seen) < 3 || seen[0] != "submitted" || seen[1] != "in_progress 40%" || seen[len(seen)-1] != "completed" {
		t.Fatalf("progress = %q", seen)
	}
}

func TestVideoFailureAndWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			_, _ = io.WriteString(w, `{"id":"j","status":"pending"}`)
		case strings.HasSuffix(r.URL.Path, "/videos/j"):
			_, _ = io.WriteString(w, `{"id":"j","status":"failed","error":"content policy"}`)
		case strings.HasSuffix(r.URL.Path, "/videos/slow"):
			_, _ = io.WriteString(w, `{"id":"slow","status":"in_progress"}`)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}), time.Millisecond)
	_, err := s.GenerateVideo(context.Background(), provider(t, srv.URL+"/v1", enum.StyleCompletion), "k", model("m"), dservice.VideoRequest{Prompt: "p"}, nil)
	if err == nil || !strings.Contains(err.Error(), "content policy") {
		t.Fatalf("err = %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"id":"slow"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"slow","status":"in_progress"}`)
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = s.GenerateVideo(ctx, provider(t, slow.URL+"/v1", enum.StyleCompletion), "k", model("m"), dservice.VideoRequest{Prompt: "p"}, nil)
	if err == nil || !strings.Contains(err.Error(), "still rendering") || !strings.Contains(err.Error(), "slow") {
		t.Fatalf("err = %v", err)
	}
}

// Gemini Omni: one Interactions call answers when the video is made and
// names a Files API entry; the entry is polled until ACTIVE, then its
// download route is fetched with the key header.
func TestGeminiOmniVideo(t *testing.T) {
	var submitted map[string]any
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k" {
			t.Errorf("%s %s without key", r.Method, r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/interactions":
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			_, _ = io.WriteString(w, `{"id":"v1_x","status":"completed","steps":[{"type":"user_input","content":[]},
{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","uri":"https://generativelanguage.googleapis.com/v1beta/files/abc123:download?alt=media"}]}]}`)
		case r.URL.Path == "/v1beta/files/abc123":
			if polls.Add(1) < 2 {
				_, _ = io.WriteString(w, `{"name":"files/abc123","state":"PROCESSING"}`)
				return
			}
			_, _ = io.WriteString(w, `{"name":"files/abc123","state":"ACTIVE","mimeType":"video/mp4"}`)
		case r.URL.Path == "/v1beta/files/abc123:download" && r.URL.Query().Get("alt") == "media":
			_, _ = w.Write(mp4)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}), time.Millisecond)
	gemini := provider(t, "https://generativelanguage.googleapis.com/v1beta", enum.StyleGenerateContent)
	frame := &dservice.Media{MediaType: "image/png", Data: []byte("png")}
	got, err := s.GenerateVideo(context.Background(), gemini, "k", model("models/gemini-omni-1.2-flash"),
		dservice.VideoRequest{Prompt: "bloom", Duration: 8, AspectRatio: "9:16", Resolution: "1080p", FirstFrame: frame, LastFrame: frame}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != string(mp4) || got.MediaType != "video/mp4" {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	raw, _ := json.Marshal(submitted)
	want := `{"generation_config":{"video_config":{"task":"image_to_video"}},"input":[{"data":"cG5n","mime_type":"image/png","type":"image"},{"data":"cG5n","mime_type":"image/png","type":"image"},{"text":"bloom","type":"text"}],"model":"gemini-omni-1.2-flash","response_format":{"aspect_ratio":"9:16","delivery":"uri","duration":"8s","resolution":"1080p","type":"video"},"store":false}`
	if string(raw) != want {
		t.Errorf("body\n got %s\nwant %s — frames in order before the prompt", raw, want)
	}

	submitted = nil
	if _, err := s.GenerateVideo(context.Background(), gemini, "k", model("gemini-omni-1.2-flash"), dservice.VideoRequest{Prompt: "p"}, nil); err != nil {
		t.Fatal(err)
	}
	if submitted["input"] != "p" || submitted["generation_config"] != nil {
		t.Errorf("text only: %v — the prompt is the whole input, no task", submitted)
	}

	off := false
	for name, req := range map[string]dservice.VideoRequest{
		"silent":          {Prompt: "p", GenerateAudio: &off},
		"frames and refs": {Prompt: "p", FirstFrame: frame, References: []dservice.Media{*frame}},
		"last frame only": {Prompt: "p", LastFrame: frame},
		"audio reference": {Prompt: "p", References: []dservice.Media{{MediaType: "audio/mpeg", Data: []byte("a")}}},
		"options":         {Prompt: "p", Options: valueobject.MediaRequestOptions{Values: map[string]any{"seed": 1.0}}},
		"too many refs":   {Prompt: "p", References: make([]dservice.Media, 7)},
	} {
		submitted = nil
		if _, err := s.GenerateVideo(context.Background(), gemini, "k", model("gemini-omni-1.2-flash"), req, nil); err == nil || submitted != nil {
			t.Errorf("%s: err %v, submitted %v — refused before any request", name, err, submitted)
		}
	}
}

// xAI: one JSON submit at videos/generations answers a request_id, the
// poll is videos/{id} until done with the file's URL. A first frame is
// image, the rest image and sound references; a last frame is refused
// before any request.
func TestXAIVideo(t *testing.T) {
	var polls atomic.Int32
	var submitted string
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s without key", r.Method, r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/generations":
			posts.Add(1)
			raw, _ := io.ReadAll(r.Body)
			submitted = string(raw)
			_, _ = io.WriteString(w, `{"request_id":"r1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/r1":
			if polls.Add(1) < 3 {
				_, _ = io.WriteString(w, `{"status":"pending","progress":25}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"done","video":{"url":"http://`+r.Host+`/files/v.mp4"}}`)
		case r.URL.Path == "/files/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}), time.Millisecond)
	on := true
	var seen []string
	got, err := s.GenerateVideo(context.Background(), provider(t, "https://api.x.ai/v1", enum.StyleCompletion), "k", model("grok-imagine-video"),
		dservice.VideoRequest{
			Prompt: "cat", Duration: 6, Resolution: "720p", AspectRatio: "16:9", GenerateAudio: &on,
			FirstFrame: &dservice.Media{MediaType: "image/png", Data: []byte("png")},
			References: []dservice.Media{
				{MediaType: "image/png", Data: []byte("png")},
				{MediaType: "audio/mpeg", Data: []byte("mp3")},
			},
		}, func(s string) { seen = append(seen, s) })
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != string(mp4) || got.MediaType != "video/mp4" {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	want := `{"aspect_ratio":"16:9","duration":6,"generate_audio":true,"image":{"url":"data:image/png;base64,cG5n"},"model":"grok-imagine-video","prompt":"cat","reference_audios":[{"url":"data:audio/mpeg;base64,bXAz"}],"reference_images":[{"url":"data:image/png;base64,cG5n"}],"resolution":"720p"}`
	if submitted != want {
		t.Errorf("body\n got %s\nwant %s", submitted, want)
	}
	if len(seen) < 2 || seen[0] != "submitted" || seen[len(seen)-1] != "done" {
		t.Errorf("progress %q", seen)
	}

	before := posts.Load()
	_, err = s.GenerateVideo(context.Background(), provider(t, "https://api.x.ai/v1", enum.StyleCompletion), "k", model("grok-imagine-video"),
		dservice.VideoRequest{Prompt: "cat", FirstFrame: &dservice.Media{MediaType: "image/png", Data: []byte("png")},
			LastFrame: &dservice.Media{MediaType: "image/png", Data: []byte("png")}}, nil)
	if err == nil || !strings.Contains(err.Error(), "not a last frame") || posts.Load() != before {
		t.Errorf("last frame: %v, posts %d→%d", err, before, posts.Load())
	}
}

// A pinned Veo job carries the pin and its options nested as Veo reads
// them; the video surface never falls back, so no allow_fallbacks field.
func TestOpenRouterVideoOptions(t *testing.T) {
	var submitted string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/videos":
			raw, _ := io.ReadAll(r.Body)
			submitted = string(raw)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job1","status":"pending"}`)
		case r.URL.Path == "/api/v1/videos/job1":
			_, _ = io.WriteString(w, `{"id":"job1","status":"completed","unsigned_urls":["/api/v1/videos/job1/content?index=0"]}`)
		default:
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}), time.Millisecond)
	off := false
	_, err := s.GenerateVideo(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleCompletion), "k", model("google/veo-3.1"),
		dservice.VideoRequest{Prompt: "bloom", Duration: 8, GenerateAudio: &off, Options: valueobject.MediaRequestOptions{
			Pin: "google-vertex", Slug: "google-vertex", Values: map[string]any{"seed": 7.0},
			ProviderOptions: map[string]any{"parameters": map[string]any{"negativePrompt": "blur"}},
		}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"duration":8,"generate_audio":false,"model":"google/veo-3.1","prompt":"bloom","provider":{"only":["google-vertex"],"options":{"google-vertex":{"parameters":{"negativePrompt":"blur"}}}},"seed":7}`
	if submitted != want {
		t.Errorf("body\n got %s\nwant %s", submitted, want)
	}

	_, err = s.GenerateVideo(context.Background(), provider(t, "https://api.openai.com/v1", enum.StyleCompletion), "k", model("sora-2"),
		dservice.VideoRequest{Prompt: "bloom", Options: valueobject.MediaRequestOptions{Values: map[string]any{"seed": 7.0}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "takes no generation options") {
		t.Errorf("OpenAI video took options: %v", err)
	}
}
