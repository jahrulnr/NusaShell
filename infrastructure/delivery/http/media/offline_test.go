package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeOffline scripts the offline surface per test.
type fakeOffline struct {
	status       appmedia.OfflineStatus
	statusErr    error
	installErr   error
	installModel string
	cancelErr    error
	removeErr    error
	removed      bool
	cancelled    bool
	ttsErr       error
	ttsVoice     string
	ttsConsent   bool
	ttsCancelled bool
	ttsRemoved   bool
}

func (f *fakeOffline) Status(context.Context) (appmedia.OfflineStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeOffline) InstallSTT(_ context.Context, modelID string) error {
	f.installModel = modelID
	return f.installErr
}

func (f *fakeOffline) CancelSTT(context.Context) error {
	f.cancelled = true
	return f.cancelErr
}

func (f *fakeOffline) RemoveSTT(context.Context) error {
	f.removed = true
	return f.removeErr
}

func (f *fakeOffline) InstallTTS(_ context.Context, voiceID string, consent bool) error {
	f.ttsVoice = voiceID
	f.ttsConsent = consent
	return f.ttsErr
}

func (f *fakeOffline) CancelTTS() {
	f.ttsCancelled = true
}

func (f *fakeOffline) RemoveTTS() error {
	f.ttsRemoved = true
	return f.ttsErr
}

func offlineRouter(svc OfflineService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterOffline(r.Group("/api"), svc)
	return r
}

func TestOfflineStatusShape(t *testing.T) {
	svc := &fakeOffline{status: appmedia.OfflineStatus{
		Platform: "linux/amd64",
		STT: appmedia.OfflineSTTStatus{
			Supported: true, EngineInstalled: true, Engine: dservice.OfflineEngine{Path: "/d/whisper-cli"}, SelectedModel: "ggml-small",
			Language: "auto", Ready: true,
			Models: []appmedia.OfflineModelStatus{
				{ID: "ggml-tiny", Label: "Whisper tiny", SizeBytes: 77691713, Installed: true},
				{ID: "ggml-small", Label: "Whisper small", SizeBytes: 487601967},
			},
		},
		TTS: appmedia.OfflineTTSStatus{
			Supported: true, EngineInstalled: true, Engine: dservice.OfflineEngine{Path: "/d/piper", Reason: "needs /usr/bin/python3.12, which is no longer there"}, PythonFound: true, PythonVersion: "3.12.4",
			SelectedVoice: "id_ID-news_tts-medium", Ready: true,
			Voices: []appmedia.OfflineVoiceStatus{
				{
					ID: "id_ID-news_tts-medium", Label: "Indonesian news voice (medium)",
					Language: "id_ID", SizeBytes: 63221984, Installed: true,
					Licence: &appmedia.OfflineVoiceLicence{Name: "CC BY-NC-SA 4.0", URL: "https://creativecommons.org/licenses/by-nc-sa/4.0/"},
				},
			},
		},
	}}
	r := offlineRouter(svc)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/media/offline", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["platform"] != "linux/amd64" {
		t.Fatalf("platform = %v", out["platform"])
	}
	stt := out["stt"].(map[string]any)
	for _, k := range []string{"supported", "engineInstalled", "engineUsable", "enginePath", "engineReason", "models", "selectedModel", "language", "ready", "installing"} {
		if _, ok := stt[k]; !ok {
			t.Fatalf("stt missing %q: %v", k, stt)
		}
	}
	if stt["ready"] != true || stt["selectedModel"] != "ggml-small" {
		t.Fatalf("stt = %v", stt)
	}
	models := stt["models"].([]any)
	if len(models) != 2 || models[0].(map[string]any)["id"] != "ggml-tiny" {
		t.Fatalf("models = %v", models)
	}
	tts := out["tts"].(map[string]any)
	voices, ok := tts["voices"].([]any)
	if !ok || len(voices) != 1 {
		t.Fatalf("tts.voices = %v, want one catalog voice", tts["voices"])
	}
	voice := voices[0].(map[string]any)
	if voice["id"] != "id_ID-news_tts-medium" || voice["installed"] != true {
		t.Fatalf("voice = %v", voice)
	}
	licence, ok := voice["licence"].(map[string]any)
	if !ok || licence["name"] != "CC BY-NC-SA 4.0" {
		t.Fatalf("voice.licence = %v", voice["licence"])
	}
	for _, k := range []string{"supported", "engineInstalled", "engineUsable", "engineReason", "pythonFound", "pythonVersion", "selectedVoice", "ready", "installing"} {
		if _, ok := tts[k]; !ok {
			t.Fatalf("tts missing %q", k)
		}
	}
	if stt["engineUsable"] != true || stt["enginePath"] != "/d/whisper-cli" || stt["engineReason"] != "" {
		t.Fatalf("stt engine = %v", stt)
	}
	if tts["engineUsable"] != false || !strings.Contains(tts["engineReason"].(string), "python3.12") {
		t.Fatalf("tts engine = %v", tts)
	}
	if tts["pythonVersion"] != "3.12.4" || tts["selectedVoice"] != "id_ID-news_tts-medium" || tts["ready"] != true {
		t.Fatalf("tts = %v", tts)
	}
}

func TestOfflineInstallSTT(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	body := strings.NewReader(`{"model":"ggml-tiny"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/media/offline/stt/install", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out["kind"] != "stt" {
		t.Fatalf("body = %v", out)
	}
	if svc.installModel != "ggml-tiny" {
		t.Fatalf("model = %q", svc.installModel)
	}
}

func TestOfflineInstallErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"unknown model", apperror.New(400, "unknown offline speech model ggml-nope", nil), 400},
		{"running", apperror.New(409, "an offline install is already running", nil), 409},
		{"unsupported", apperror.New(400, "not available on this platform", nil), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeOffline{installErr: tc.err}
			r := offlineRouter(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/media/offline/stt/install", strings.NewReader(`{"model":"ggml-tiny"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

func TestOfflineInstallBadBody(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/api/media/offline/stt/install", strings.NewReader(`{"model":`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestOfflineCancelAndRemove(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/media/offline/stt/cancel", http.StatusNoContent},
		{http.MethodDelete, "/api/media/offline/stt", http.StatusNoContent},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
	if !svc.cancelled || !svc.removed {
		t.Fatal("cancel/remove did not reach the service")
	}
}

func TestOfflineRemoveConflict(t *testing.T) {
	svc := &fakeOffline{removeErr: apperror.New(409, "an offline install is running", nil)}
	r := offlineRouter(svc)
	req := httptest.NewRequest(http.MethodDelete, "/api/media/offline/stt", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestOfflineRoutesAbsentWithoutService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterOffline(r.Group("/api"), nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/media/offline", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestOfflineInstallTTS(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	body := strings.NewReader(`{"voice":"id_ID-news_tts-medium","consent":true}`)
	req := httptest.NewRequest(http.MethodPost, "/api/media/offline/tts/install", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out["kind"] != "tts" {
		t.Fatalf("body = %v", out)
	}
	if svc.ttsVoice != "id_ID-news_tts-medium" || !svc.ttsConsent {
		t.Fatalf("voice/consent = %q/%v", svc.ttsVoice, svc.ttsConsent)
	}
}

func TestOfflineInstallTTSErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"unknown voice", apperror.New(400, "unknown voice", nil), 400},
		{"missing consent", apperror.New(400, "Accept the voice's licence before you install.", nil), 400},
		{"unsupported platform", apperror.New(400, "platform not supported", nil), 400},
		{"running", apperror.New(409, "install already running", nil), 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeOffline{ttsErr: tc.err}
			r := offlineRouter(svc)
			req := httptest.NewRequest(http.MethodPost, "/api/media/offline/tts/install", strings.NewReader(`{"voice":"id_ID-news_tts-medium","consent":true}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

func TestOfflineInstallTTSBadBody(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	req := httptest.NewRequest(http.MethodPost, "/api/media/offline/tts/install", strings.NewReader(`{"voice":`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestOfflineCancelAndRemoveTTS(t *testing.T) {
	svc := &fakeOffline{}
	r := offlineRouter(svc)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/media/offline/tts/cancel", http.StatusNoContent},
		{http.MethodDelete, "/api/media/offline/tts", http.StatusNoContent},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
	if !svc.ttsCancelled || !svc.ttsRemoved {
		t.Fatal("tts cancel/remove did not reach the service")
	}
}

func TestOfflineRemoveTTSConflict(t *testing.T) {
	svc := &fakeOffline{ttsErr: apperror.New(409, "an offline install is running — cancel it before removing", nil)}
	r := offlineRouter(svc)
	req := httptest.NewRequest(http.MethodDelete, "/api/media/offline/tts", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}
