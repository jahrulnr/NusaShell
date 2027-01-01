package whisper

import (
	"context"
	"path/filepath"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Transcriber implements dservice.OfflineTranscriber on top of the
// external whisper-cli binary. It is built once at wiring time and holds
// zero native state — every call re-resolves binary + model from disk,
// which delivers the degradation contract: never fails at construction,
// fails per-call with an actionable reason when files disappear, and
// sees newly installed models immediately without a restart.
type Transcriber struct {
	model    func() string // lazy settings probe: current model selection
	language func() string
	dataDir  string
}

// NewTranscriber builds the runtime wrapper. dataDir is the data
// directory (<data>/models/stt holds GGML models; <data>/whisper/<platform>/
// may hold the one-click-installed engine). model/language are evaluated
// per call so settings edits take effect live.
func NewTranscriber(dataDir string, model, language func() string) *Transcriber {
	if model == nil {
		model = func() string { return "" }
	}
	if language == nil {
		language = func() string { return "" }
	}
	return &Transcriber{model: model, language: language, dataDir: dataDir}
}

// engine builds an Engine bound to the managed layout <data>/models/stt.
// A fresh Engine per call keeps model-dir changes live.
func (t *Transcriber) engine() *Engine {
	return New("", filepath.Join(t.dataDir, "models", "stt"))
}

func (t *Transcriber) request(req dservice.OfflineTranscriptionRequest) dservice.OfflineTranscriptionRequest {
	if req.Model == "" {
		req.Model = t.model()
	}
	if req.Language == "" {
		req.Language = t.language()
	}
	return req
}

// Transcribe runs one whisper-cli invocation with the settings probes
// filling what the caller left empty.
func (t *Transcriber) Transcribe(ctx context.Context, req dservice.OfflineTranscriptionRequest) (string, error) {
	return t.engine().TranscribeOffline(ctx, t.request(req))
}

// Identity names the reader for transcript cache keys: the engine, the
// selected model, and the language hint. "" when the settings probes
// cannot name a model at all.
func (t *Transcriber) Identity() string {
	model := strings.TrimSpace(t.model())
	if model == "" {
		return ""
	}
	id := "offline/whisper/" + model
	if lang := strings.TrimSpace(t.language()); lang != "" && lang != "auto" {
		id += "/" + lang
	}
	return id
}

// Available reports whether Transcribe would run now: the engine starts and
// the selected model (the first installed when none is named) is on disk.
func (t *Transcriber) Available() (ok bool, reason string) {
	return t.engine().Available(strings.TrimSpace(t.model()))
}
