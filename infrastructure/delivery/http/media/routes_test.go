package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

type routeUpload struct {
	field, filename, mediaType string
	data                       []byte
}
type routeFake struct {
	t                      *testing.T
	forbidden              bool
	calls                  map[string]int
	err                    error
	provider, model, query string
	texts, documents       []string
	describe               appmedia.DescribeRequest
	image                  dservice.ImageRequest
	video                  dservice.VideoRequest
	speech                 dservice.SpeechRequest
	music                  dservice.MusicRequest
	description            appmedia.Description
	vectors                [][]float32
	ranked                 []appmedia.RankedDocument
	images                 []dservice.Media
	videoOut               dservice.Media
	speechOut              dservice.Media
	musicOut               dservice.MusicResult
	identity               string
}

func newRouteFake(t *testing.T) *routeFake {
	return &routeFake{t: t, calls: map[string]int{}, description: appmedia.Description{Text: "answer", Model: "p/m"}, vectors: [][]float32{{2}, {1}}, ranked: []appmedia.RankedDocument{{Index: 1, Score: .9}, {Index: 0, Score: .2}}, images: []dservice.Media{{MediaType: "image/png", Data: []byte("first")}, {MediaType: "image/jpeg", Data: []byte("second")}}, videoOut: dservice.Media{MediaType: "video/mp4", Data: []byte("video")}, speechOut: dservice.Media{MediaType: "audio/mpeg", Data: []byte("voice")}, musicOut: dservice.MusicResult{MediaType: "audio/mpeg", Audio: []byte("music")}, identity: "provider/model"}
}
func (f *routeFake) call(name string) {
	f.calls[name]++
	if f.forbidden {
		f.t.Errorf("service method %s must not be called", name)
	}
}
func (f *routeFake) Transcribe(context.Context, dservice.TranscriptionRequest) (string, error) {
	f.call("transcribe")
	return "", nil
}
func (f *routeFake) Describe(_ context.Context, p, m string, r appmedia.DescribeRequest) (appmedia.Description, error) {
	f.call("describe")
	f.provider, f.model, f.describe = p, m, r
	return f.description, f.err
}
func (f *routeFake) EmbedFor(_ context.Context, p, m string, texts []string) ([][]float32, string, error) {
	f.call("embed")
	f.provider, f.model, f.texts = p, m, append([]string(nil), texts...)
	return f.vectors, "p/m", f.err
}
func (f *routeFake) RerankFor(_ context.Context, p, m, q string, docs []string) ([]appmedia.RankedDocument, string, error) {
	f.call("rerank")
	f.provider, f.model, f.query, f.documents = p, m, q, append([]string(nil), docs...)
	return f.ranked, "p/m", f.err
}
func (f *routeFake) GenerateImageFor(_ context.Context, p, m string, r dservice.ImageRequest) ([]dservice.Media, string, error) {
	f.call("image")
	f.provider, f.model, f.image = p, m, r
	return f.images, f.identity, f.err
}
func (f *routeFake) GenerateVideoFor(_ context.Context, p, m string, r dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, string, error) {
	f.call("video")
	f.provider, f.model, f.video = p, m, r
	return f.videoOut, f.identity, f.err
}
func (f *routeFake) SpeakFor(_ context.Context, p, m string, r dservice.SpeechRequest) (dservice.Media, string, error) {
	f.call("speech")
	f.provider, f.model, f.speech = p, m, r
	return f.speechOut, f.identity, f.err
}
func (f *routeFake) GenerateMusicFor(_ context.Context, p, m string, r dservice.MusicRequest) (dservice.MusicResult, string, error) {
	f.call("music")
	f.provider, f.model, f.music = p, m, r
	return f.musicOut, f.identity, f.err
}

func routeRequest(t *testing.T, svc Service, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}
func multipartRequest(t *testing.T, svc Service, path string, fields map[string]string, uploads []routeUpload) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := w.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range uploads {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, u.field, u.filename))
		if u.mediaType != "" {
			h.Set("Content-Type", u.mediaType)
		}
		part, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write(u.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return routeRequest(t, svc, http.MethodPost, path, w.FormDataContentType(), body.Bytes())
}
func jsonRequest(t *testing.T, svc Service, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return routeRequest(t, svc, http.MethodPost, path, "application/json", body)
}

func TestDescribeRouteValidationTable(t *testing.T) {
	oversized := bytes.Repeat([]byte{'x'}, MaxImageBytes+1)
	cases := []struct {
		name     string
		fields   map[string]string
		files    []routeUpload
		want     int
		contains string
	}{
		{"missing kind", map[string]string{"prompt": "p"}, []routeUpload{{"file", "a.png", "image/png", []byte("x")}}, 400, "kind"},
		{"unknown kind", map[string]string{"kind": "sound", "prompt": "p"}, []routeUpload{{"file", "a.png", "image/png", []byte("x")}}, 400, "kind"},
		{"two file parts", map[string]string{"kind": "image", "prompt": "p"}, []routeUpload{{"file", "a.png", "image/png", []byte("x")}, {"file", "b.png", "image/png", []byte("y")}}, 400, "exactly one"},
		{"wrong media type", map[string]string{"kind": "image", "prompt": "p"}, []routeUpload{{"file", "a.mp3", "audio/mpeg", []byte("x")}}, 400, "file"},
		{"oversized image", map[string]string{"kind": "image", "prompt": "p"}, []routeUpload{{"file", "a.png", "image/png", oversized}}, 413, "10 MB"},
		{"bad model", map[string]string{"kind": "image", "prompt": "p", "model": "nomodel"}, []routeUpload{{"file", "a.png", "image/png", []byte("x")}}, 400, "provider-id/model-id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRouteFake(t)
			svc.forbidden = true
			rec := multipartRequest(t, svc, "/api/media/describe", tc.fields, tc.files)
			if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.contains) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
}
func TestDescribeRouteModelSplitHappyAndServiceError(t *testing.T) {
	t.Run("split first slash", func(t *testing.T) {
		svc := newRouteFake(t)
		rec := multipartRequest(t, svc, "/api/media/describe", map[string]string{"kind": "image", "prompt": "  prompt as-is  ", "model": "openrouter/google/gemini"}, []routeUpload{{"file", "x.png", "image/png", []byte("image")}})
		if rec.Code != 200 || svc.provider != "openrouter" || svc.model != "google/gemini" || svc.describe.Prompt != "  prompt as-is  " {
			t.Fatalf("status=%d got=%+v body=%s", rec.Code, svc, rec.Body)
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["text"] != "answer" || out["model"] != "p/m" {
			t.Fatalf("response=%s err=%v", rec.Body, err)
		}
	})
	t.Run("service error", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.err = apperror.New(409, "consent off", nil)
		rec := multipartRequest(t, svc, "/api/media/describe", map[string]string{"kind": "image", "prompt": "p"}, []routeUpload{{"file", "x.png", "image/png", []byte("x")}})
		if rec.Code != 409 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
}

func TestEmbeddingsRouteValidationTable(t *testing.T) {
	cases := []struct {
		name, body string
		want       int
		contains   string
	}{
		{"empty", `{"texts":[]}`, 400, "1 to 256"},
		{"too many", fmt.Sprintf(`{"texts":[%s]}`, strings.TrimSuffix(strings.Repeat(`"x",`, 257), ",")), 400, "1 to 256"},
		{"blank item", `{"texts":["a","  "]}`, 400, "must not be blank"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRouteFake(t)
			svc.forbidden = true
			rec := jsonRequest(t, svc, "/api/media/embeddings", []byte(tc.body))
			if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.contains) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
	t.Run("body cap", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.forbidden = true
		body := []byte(`{"texts":["` + strings.Repeat("x", maxJSONBytes) + `"]}`)
		rec := jsonRequest(t, svc, "/api/media/embeddings", body)
		if rec.Code != 413 {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("happy order", func(t *testing.T) {
		svc := newRouteFake(t)
		rec := jsonRequest(t, svc, "/api/media/embeddings", []byte(`{"model":"openrouter/google/embed","texts":["b","a"]}`))
		if rec.Code != 200 || svc.provider != "openrouter" || svc.model != "google/embed" || strings.Join(svc.texts, ",") != "b,a" {
			t.Fatalf("status=%d fake=%+v body=%s", rec.Code, svc, rec.Body)
		}
		var out struct {
			Model   string      `json:"model"`
			Vectors [][]float32 `json:"vectors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Model != "p/m" || len(out.Vectors) != 2 || out.Vectors[0][0] != 2 || out.Vectors[1][0] != 1 {
			t.Fatalf("out=%+v err=%v", out, err)
		}
	})
}

func TestRerankRouteValidationAndRanking(t *testing.T) {
	for _, tc := range []struct{ name, body, contains string }{{"blank query", `{"query":"  ","documents":["a"]}`, "query"}, {"empty docs", `{"query":"q","documents":[]}`, "1 to 256"}} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRouteFake(t)
			svc.forbidden = true
			rec := jsonRequest(t, svc, "/api/media/rerank", []byte(tc.body))
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.contains) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
	svc := newRouteFake(t)
	rec := jsonRequest(t, svc, "/api/media/rerank", []byte(`{"query":"q","documents":["first","second"]}`))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var out struct {
		Model   string `json:"model"`
		Results []struct {
			Index    int     `json:"index"`
			Score    float64 `json:"score"`
			Document string  `json:"document"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Model != "p/m" || len(out.Results) != 2 || out.Results[0].Index != 1 || out.Results[0].Document != "second" || out.Results[1].Document != "first" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestGenerationRouteValidationTable(t *testing.T) {
	tiny := []byte("x")
	cases := []struct {
		name     string
		fields   map[string]string
		files    []routeUpload
		contains string
	}{
		{"tts reference", map[string]string{"kind": "tts", "prompt": "say"}, []routeUpload{{"reference", "x.png", "image/png", tiny}}, "reference does not apply to --tts"},
		{"image first frame", map[string]string{"kind": "image", "prompt": "draw"}, []routeUpload{{"first_frame", "x.png", "image/png", tiny}}, "--first-frame does not apply to --image"},
		{"music multiple refs", map[string]string{"kind": "music", "prompt": "song"}, []routeUpload{{"reference", "a.png", "image/png", tiny}, {"reference", "b.png", "image/png", tiny}}, "too many files"},
		{"video multiple first frames", map[string]string{"kind": "video", "prompt": "clip"}, []routeUpload{{"first_frame", "a.png", "image/png", tiny}, {"first_frame", "b.png", "image/png", tiny}}, "too many files"},
		{"image ref audio", map[string]string{"kind": "image", "prompt": "draw"}, []routeUpload{{"reference", "a.wav", "audio/wav", tiny}}, "reference"},
		{"blank prompt", map[string]string{"kind": "tts", "prompt": "  "}, nil, "prompt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRouteFake(t)
			svc.forbidden = true
			rec := multipartRequest(t, svc, "/api/media/generations", tc.fields, tc.files)
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.contains) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
}
func TestGenerationRouteHappyPathsAndServiceError(t *testing.T) {
	t.Run("image", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.identity = "p/img"
		rec := multipartRequest(t, svc, "/api/media/generations", map[string]string{"kind": "image", "prompt": "draw"}, []routeUpload{{"reference", "ref.png", "image/png", []byte("ref")}})
		if rec.Code != 200 || rec.Body.String() != "first" || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-NusaShell-Model") != "p/img" || svc.image.Count != 1 || len(svc.image.References) != 1 {
			t.Fatalf("status=%d headers=%v body=%s request=%+v", rec.Code, rec.Header(), rec.Body, svc.image)
		}
	})
	t.Run("video references", func(t *testing.T) {
		svc := newRouteFake(t)
		rec := multipartRequest(t, svc, "/api/media/generations", map[string]string{"kind": "video", "prompt": "animate"}, []routeUpload{{"first_frame", "first.png", "image/png", []byte("first")}, {"last_frame", "last.jpg", "image/jpeg", []byte("last")}, {"audio_reference", "sound.wav", "audio/wav", []byte("sound")}})
		if rec.Code != 200 || svc.video.FirstFrame == nil || string(svc.video.FirstFrame.Data) != "first" || svc.video.LastFrame == nil || string(svc.video.LastFrame.Data) != "last" || len(svc.video.References) != 1 || svc.video.References[0].MediaType != "audio/wav" {
			t.Fatalf("status=%d request=%+v body=%s", rec.Code, svc.video, rec.Body)
		}
	})
	t.Run("tts offline identity", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.identity = "offline"
		rec := multipartRequest(t, svc, "/api/media/generations", map[string]string{"kind": "tts", "prompt": "read exactly"}, nil)
		if rec.Code != 200 || svc.speech.Text != "read exactly" || rec.Header().Get("X-NusaShell-Model") != "offline" {
			t.Fatalf("status=%d speech=%+v header=%v", rec.Code, svc.speech, rec.Header())
		}
	})
	t.Run("empty image response", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.images = nil
		rec := multipartRequest(t, svc, "/api/media/generations", map[string]string{"kind": "image", "prompt": "draw"}, nil)
		if rec.Code != 502 || !strings.Contains(rec.Body.String(), "the model returned no image") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("service error", func(t *testing.T) {
		svc := newRouteFake(t)
		svc.err = apperror.New(501, "no adapter", nil)
		rec := multipartRequest(t, svc, "/api/media/generations", map[string]string{"kind": "tts", "prompt": "say"}, nil)
		if rec.Code != 501 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
}

func TestMediaCapsMatchWire(t *testing.T) {
	if int64(MaxImageBytes) != wire.MaxAttachmentBytes(enum.ModalityImage) || int64(MaxAudioBytes) != wire.MaxAttachmentBytes(enum.ModalityAudio) || int64(MaxVideoBytes) != wire.MaxAttachmentBytes(enum.ModalityVideo) {
		t.Fatalf("caps image/audio/video = %d/%d/%d, wire = %d/%d/%d", MaxImageBytes, MaxAudioBytes, MaxVideoBytes, wire.MaxAttachmentBytes(enum.ModalityImage), wire.MaxAttachmentBytes(enum.ModalityAudio), wire.MaxAttachmentBytes(enum.ModalityVideo))
	}
}
