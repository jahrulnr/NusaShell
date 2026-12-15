package corevideo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

func aggregatorProvider(t *testing.T, endpoint string, a enum.Aggregator) *aggregate.Provider {
	t.Helper()
	p := provider(t, endpoint, enum.StyleCompletion)
	if err := p.SetAggregator(a); err != nil {
		t.Fatal(err)
	}
	return p
}

// 9router: the xAI dialect for an xai/ model, the job polled on the
// connection 9router named, and the file fetched from its URL.
func TestNineRouterVideoJob(t *testing.T) {
	var submitted map[string]any
	var polls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/generations":
			submitted = nil
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			w.Header().Set("X-9router-Connection-Id", "conn-7")
			_, _ = io.WriteString(w, `{"request_id":"r1"}`)
		case r.URL.Path == "/v1/videos/r1":
			if r.Header.Get("X-Connection-Id") != "conn-7" {
				t.Errorf("poll on connection %q — without it 9router asks xAI", r.Header.Get("X-Connection-Id"))
			}
			if polls.Add(1) < 2 {
				_, _ = io.WriteString(w, `{"status":"pending","progress":40}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"done","video":{"url":"`+srv.URL+`/files/v.mp4"}}`)
		case r.URL.Path == "/files/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}), time.Millisecond)
	nine := aggregatorProvider(t, srv.URL+"/v1", enum.AggregatorNineRouter)
	frame := &dservice.Media{MediaType: "image/png", Data: []byte("png")}

	got, err := s.GenerateVideo(context.Background(), nine, "k", model("xai/grok-imagine-video"),
		dservice.VideoRequest{Prompt: "cat", Duration: 6, FirstFrame: frame}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != string(mp4) || got.MediaType != "video/mp4" {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	if submitted["model"] != "xai/grok-imagine-video" || submitted["image"] == nil || submitted["duration"] != 6.0 {
		t.Errorf("body %v — the xAI dialect, model id as 9router names it", submitted)
	}

	if _, err := s.GenerateVideo(context.Background(), nine, "k", model("grok-imagine-video"),
		dservice.VideoRequest{Prompt: "cat", References: []dservice.Media{{MediaType: "audio/mpeg", Data: []byte("a")}}}, nil); err != nil {
		t.Fatal(err)
	}
	if submitted["reference_audios"] == nil {
		t.Errorf("bare id: %v — 9router sends it to xAI, so the xAI dialect", submitted)
	}
}

// A 9router job an executor finished at once, and the Vertex rewrite with
// the file inline, settle without a URL.
func TestNineRouterVideoInline(t *testing.T) {
	inline := base64.StdEncoding.EncodeToString(mp4)
	var posts, polls atomic.Int32
	var submitted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			posts.Add(1)
			submitted = nil
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			if submitted["model"] == "muse-web/video" {
				_, _ = io.WriteString(w, `{"id":"e1","status":"completed","video":{"url":"data:video/mp4;base64,`+inline+`"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"op1","status":"pending"}`)
		default:
			polls.Add(1)
			_, _ = io.WriteString(w, `{"id":"op1","status":"completed","video":{"b64_json":"`+inline+`","mime_type":"video/mp4"}}`)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}), time.Millisecond)
	nine := aggregatorProvider(t, srv.URL+"/v1", enum.AggregatorNineRouter)

	got, err := s.GenerateVideo(context.Background(), nine, "k", model("muse-web/video"), dservice.VideoRequest{Prompt: "cat"}, nil)
	if err != nil || string(got.Data) != string(mp4) || polls.Load() != 0 {
		t.Fatalf("executor: %v %q, polls %d — a finished job is not polled", err, got.Data, polls.Load())
	}

	on := true
	frame := &dservice.Media{MediaType: "image/png", Data: []byte("png")}
	got, err = s.GenerateVideo(context.Background(), nine, "k", model("vertex/veo-3.1"),
		dservice.VideoRequest{Prompt: "cat", FirstFrame: frame, GenerateAudio: &on}, nil)
	if err != nil || string(got.Data) != string(mp4) || got.MediaType != "video/mp4" {
		t.Fatalf("vertex: %v %s %q", err, got.MediaType, got.Data)
	}
	if submitted["image"] != "data:image/png;base64,cG5n" || submitted["generate_audio"] != true {
		t.Errorf("vertex body %v — the fields 9router rebuilds Vertex from", submitted)
	}

	before := posts.Load()
	for name, tc := range map[string]struct {
		model string
		req   dservice.VideoRequest
	}{
		"openrouter upstream": {"openrouter/google/veo-3.1", dservice.VideoRequest{Prompt: "p"}},
		"vertex last frame":   {"vertex/veo-3.1", dservice.VideoRequest{Prompt: "p", FirstFrame: frame, LastFrame: frame}},
		"unread upstream ref": {"kie/video", dservice.VideoRequest{Prompt: "p", FirstFrame: frame}},
	} {
		if _, err := s.GenerateVideo(context.Background(), nine, "k", model(tc.model), tc.req, nil); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if posts.Load() != before {
		t.Error("a refused job reached 9router")
	}
}

// OmniRoute holds the call until the video is made and answers the file:
// inline, or at a URL on its own host read with the key.
func TestOmniRouteVideo(t *testing.T) {
	var submitted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s without key", r.Method, r.URL.Path)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/generations":
			submitted = nil
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			if strings.HasPrefix(submitted["model"].(string), "openrouter/") {
				_, _ = io.WriteString(w, `{"created":1,"data":[{"url":"/v1/media/m1","format":"mp4"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(mp4)+`","format":"mp4"}]}`)
		case r.URL.Path == "/v1/media/m1":
			_, _ = w.Write(mp4)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}), time.Millisecond)
	omni := aggregatorProvider(t, srv.URL+"/v1", enum.AggregatorOmniRoute)
	frame := &dservice.Media{MediaType: "image/png", Data: []byte("png")}

	var seen []string
	got, err := s.GenerateVideo(context.Background(), omni, "k", model("xai/grok-imagine-video"), dservice.VideoRequest{Prompt: "cat"},
		func(s string) { seen = append(seen, s) })
	if err != nil || string(got.Data) != string(mp4) || got.MediaType != "video/mp4" || len(seen) != 1 {
		t.Fatalf("inline: %v %s %q, progress %v", err, got.MediaType, got.Data, seen)
	}

	got, err = s.GenerateVideo(context.Background(), omni, "k", model("openrouter/google/veo-3.1"),
		dservice.VideoRequest{Prompt: "cat", FirstFrame: frame}, nil)
	if err != nil || string(got.Data) != string(mp4) {
		t.Fatalf("url: %v %q", err, got.Data)
	}
	if submitted["frame_images"] == nil {
		t.Errorf("openrouter upstream body %v — OmniRoute passes OpenRouter's fields on", submitted)
	}

	if _, err := s.GenerateVideo(context.Background(), omni, "k", model("vertex/veo-3.1"), dservice.VideoRequest{Prompt: "p", FirstFrame: frame}, nil); err == nil {
		t.Error("a frame went to an upstream whose field is unread")
	}
	if _, err := s.GenerateVideo(context.Background(), omni, "k", model("vertex/veo-3.1"), dservice.VideoRequest{Prompt: "p", Duration: 8}, nil); err != nil {
		t.Fatal(err)
	}
	if submitted["prompt"] != "p" || submitted["duration"] != 8.0 || len(submitted) != 3 {
		t.Errorf("basic body %v", submitted)
	}
}
