package appmedia

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeInstaller is the disk side of one offline kind, scripted per test.
type fakeInstaller struct {
	mu            sync.Mutex
	engine        bool   // managed engine copy on disk
	resolvable    bool   // a call could find an engine (managed, WHISPER_BIN, PATH)
	engineReason  string // why the engine found does not start
	piperReason   string // why piper does not start
	models        map[string]bool
	installErr    error
	installFn     func(ctx context.Context, model dservice.OfflineSpeechModel, report func(dservice.OfflineInstallProgress))
	removeErr     error
	removed       bool
	installed     []string
	piper         bool            // managed piper venv on disk
	voices        map[string]bool // installed voice ids
	pythonVersion string
	pythonFound   bool
	voiceErr      error
	voiceFn       func(ctx context.Context, voice dservice.OfflineVoice, report func(dservice.OfflineInstallProgress))
	voiceCalls    int
	voiceRemoved  []string
	voiceRemErr   error
}

func (f *fakeInstaller) EngineInstalled() bool { return f.engine }

func (f *fakeInstaller) Engine() dservice.OfflineEngine {
	if !f.resolvable {
		return dservice.OfflineEngine{}
	}
	return dservice.OfflineEngine{Path: "/fake/whisper-cli", Reason: f.engineReason}
}

func (f *fakeInstaller) PiperEngine() dservice.OfflineEngine {
	if !f.piper {
		return dservice.OfflineEngine{}
	}
	return dservice.OfflineEngine{Path: "/fake/piper", Reason: f.piperReason}
}

func (f *fakeInstaller) ModelInstalled(id string) bool { return f.models[id] }

func (f *fakeInstaller) Install(ctx context.Context, model dservice.OfflineSpeechModel, report func(dservice.OfflineInstallProgress)) error {
	f.mu.Lock()
	f.installed = append(f.installed, model.ID)
	f.mu.Unlock()
	if f.installFn != nil {
		f.installFn(ctx, model, report)
		return ctx.Err()
	}
	return f.installErr
}

func (f *fakeInstaller) Remove(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = true
	return f.removeErr
}

func (f *fakeInstaller) PiperInstalled() bool { return f.piper }

func (f *fakeInstaller) VoiceInstalled(v dservice.OfflineVoice) bool { return f.voices[v.ID] }

func (f *fakeInstaller) InstallVoice(ctx context.Context, voice dservice.OfflineVoice, report func(dservice.OfflineInstallProgress)) error {
	f.mu.Lock()
	f.voiceCalls++
	f.mu.Unlock()
	if f.voiceFn != nil {
		f.voiceFn(ctx, voice, report)
		return ctx.Err()
	}
	return f.voiceErr
}

func (f *fakeInstaller) RemoveVoice(v dservice.OfflineVoice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.voiceRemoved = append(f.voiceRemoved, v.ID)
	return f.voiceRemErr
}

func (f *fakeInstaller) DetectPython(context.Context) (string, bool) {
	return f.pythonVersion, f.pythonFound
}

// eventLog collects emitted progress events.
type eventLog struct {
	mu  sync.Mutex
	evs []OfflineInstallEvent
}

func (l *eventLog) emit(ev OfflineInstallEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evs = append(l.evs, ev)
}

func (l *eventLog) last() OfflineInstallEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evs[len(l.evs)-1]
}

func (l *eventLog) all() []OfflineInstallEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]OfflineInstallEvent(nil), l.evs...)
}

func newOfflineForTest(inst *fakeInstaller, settings OfflineSettings, log *eventLog) *Offline {
	return NewOffline(OfflineDeps{
		Installer: inst,
		Settings:  func() OfflineSettings { return settings },
		Emit:      log.emit,
	})
}

// ttsSelection captures the voice id SelectVoice persists.
type ttsSelection struct {
	mu    sync.Mutex
	id    string
	calls int
	err   error
}

func (s *ttsSelection) set(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.id = id
	return s.err
}

func (s *ttsSelection) value() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

func (s *ttsSelection) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func newOfflineTTSForTest(inst *fakeInstaller, settings OfflineSettings, log *eventLog, sel *ttsSelection) *Offline {
	return NewOffline(OfflineDeps{
		Installer:   inst,
		Settings:    func() OfflineSettings { return settings },
		SelectVoice: sel.set,
		Emit:        log.emit,
	})
}

// fakeSynthesizer is the offline voice engine, scripted per test: it
// records the request and leaves data at OutputPath like piper would.
type fakeSynthesizer struct {
	mu    sync.Mutex
	calls int
	req   dservice.OfflineSynthesisRequest
	err   error
	data  []byte
}

func (f *fakeSynthesizer) Synthesize(_ context.Context, req dservice.OfflineSynthesisRequest) error {
	f.mu.Lock()
	f.calls++
	f.req = req
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.data != nil {
		return os.WriteFile(req.OutputPath, f.data, 0o644)
	}
	return nil
}

// speakOfflineForTest builds an Offline with the given installer state
// and synthesizer; settings.Voice is the selected voice.
func speakOfflineForTest(inst *fakeInstaller, voice string, synth dservice.OfflineSynthesizer) *Offline {
	return NewOffline(OfflineDeps{
		Installer:   inst,
		Settings:    func() OfflineSettings { return OfflineSettings{Voice: voice} },
		Synthesizer: synth,
	})
}

func TestSpeakOfflineNotReady(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	synth := &fakeSynthesizer{data: []byte("RIFF")}
	ready := func() *fakeInstaller {
		return &fakeInstaller{piper: true, voices: map[string]bool{voice: true}}
	}

	cases := map[string]*Offline{
		"no installer":          NewOffline(OfflineDeps{Synthesizer: synth}),
		"no synthesizer":        speakOfflineForTest(ready(), voice, nil),
		"no selection":          speakOfflineForTest(&fakeInstaller{piper: true, voices: map[string]bool{voice: true}}, "", synth),
		"engine missing":        speakOfflineForTest(&fakeInstaller{voices: map[string]bool{voice: true}}, voice, synth),
		"voice not on disk":     speakOfflineForTest(&fakeInstaller{piper: true}, voice, synth),
		"selection not catalog": speakOfflineForTest(&fakeInstaller{piper: true, voices: map[string]bool{"x": true}}, "x", synth),
	}
	for name, o := range cases {
		if _, err := o.SpeakOffline(context.Background(), dservice.SpeechRequest{Text: "x"}); !errors.Is(err, errOfflineNotReady) {
			t.Fatalf("%s: err = %v, want errOfflineNotReady", name, err)
		}
	}
	if synth.calls != 0 {
		t.Fatalf("synthesizer called %d times while not ready", synth.calls)
	}
}

// A piper that is on disk and does not start is not a voice: the status, the
// source rule, and the call all say why instead of trying it.
func TestBrokenPiperIsNotReady(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	synth := &fakeSynthesizer{data: []byte("RIFF")}
	inst := &fakeInstaller{piper: true, piperReason: "No module named 'onnxruntime'", voices: map[string]bool{voice: true}}
	o := speakOfflineForTest(inst, voice, synth)

	st, err := o.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.TTS.Ready || !st.TTS.EngineInstalled || st.TTS.Engine.Usable() || st.TTS.Engine.Reason != inst.piperReason {
		t.Fatalf("status = %+v", st.TTS)
	}
	if ok, reason := o.SpeakReady(); ok || reason != inst.piperReason {
		t.Fatalf("SpeakReady = %v %q", ok, reason)
	}
	if _, err := o.SpeakOffline(context.Background(), dservice.SpeechRequest{Text: "x"}); !errors.Is(err, errOfflineNotReady) || !strings.Contains(err.Error(), "onnxruntime") {
		t.Fatalf("err = %v", err)
	}
	if synth.calls != 0 {
		t.Fatal("a broken piper was run")
	}
	// No selected voice: nothing is set, so nothing is broken either.
	if ok, reason := speakOfflineForTest(inst, "", synth).SpeakReady(); ok || reason != "" {
		t.Fatalf("no selection: %v %q", ok, reason)
	}
}

func TestSpeakOffline(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	inst := &fakeInstaller{piper: true, voices: map[string]bool{voice: true}}
	synth := &fakeSynthesizer{data: []byte("RIFFwav-bytes")}
	o := speakOfflineForTest(inst, voice, synth)

	out, err := o.SpeakOffline(context.Background(), dservice.SpeechRequest{Text: "halo dunia"})
	if err != nil {
		t.Fatal(err)
	}
	if out.MediaType != "audio/wav" || string(out.Data) != "RIFFwav-bytes" {
		t.Fatalf("media = %q %q", out.MediaType, out.Data)
	}
	if synth.calls != 1 {
		t.Fatalf("synthesizer calls = %d", synth.calls)
	}
	if synth.req.Text != "halo dunia" || synth.req.VoiceID != voice {
		t.Fatalf("req = %+v", synth.req)
	}
	if synth.req.OutputPath == "" {
		t.Fatal("OutputPath empty")
	}
	if _, err := os.Stat(synth.req.OutputPath); !os.IsNotExist(err) {
		t.Fatalf("temp wav %q still exists after the call", synth.req.OutputPath)
	}
}

func TestSpeakOfflineVoiceMismatch(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	inst := &fakeInstaller{piper: true, voices: map[string]bool{voice: true}}
	synth := &fakeSynthesizer{data: []byte("RIFF")}
	o := speakOfflineForTest(inst, voice, synth)

	_, err := o.SpeakOffline(context.Background(), dservice.SpeechRequest{Text: "x", Voice: "other-voice"})
	want := "Offline voice \"other-voice\" is not installed. The installed offline voice is \"" + voice + "\"."
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	var ae *apperror.AppError
	if !errors.As(err, &ae) || ae.StatusCode() != 400 {
		t.Fatalf("status = %v, want 400", err)
	}
	if synth.calls != 0 {
		t.Fatal("synthesizer ran for a mismatched voice")
	}
}

func TestSpeakOfflineSynthError(t *testing.T) {
	voice := dservice.OfflineTTSVoices()[0].ID
	inst := &fakeInstaller{piper: true, voices: map[string]bool{voice: true}}
	synth := &fakeSynthesizer{err: errors.New("piper exploded")}
	o := speakOfflineForTest(inst, voice, synth)

	_, err := o.SpeakOffline(context.Background(), dservice.SpeechRequest{Text: "x"})
	if err == nil || err.Error() != "piper exploded" {
		t.Fatalf("err = %v", err)
	}
}

func waitInstallDone(t *testing.T, o *Offline) {
	t.Helper()
	waitInstallDoneKind(t, o, func(st OfflineStatus) bool { return st.STT.Installing })
}

func waitTTSInstallDone(t *testing.T, o *Offline) {
	t.Helper()
	waitInstallDoneKind(t, o, func(st OfflineStatus) bool { return st.TTS.Installing })
}

func waitInstallDoneKind(t *testing.T, o *Offline, installing func(OfflineStatus) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := o.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !installing(st) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("install did not finish")
}

func TestOfflineStatusEmptyInstall(t *testing.T) {
	inst := &fakeInstaller{}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	st, err := o.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Fatalf("platform = %q", st.Platform)
	}
	if st.STT.Supported != dservice.OfflineSTTSupported(runtime.GOOS, runtime.GOARCH) {
		t.Fatal("stt.supported must come from the platform asset map")
	}
	if st.STT.EngineInstalled || st.STT.Ready || st.STT.Installing {
		t.Fatalf("empty install reported %+v", st.STT)
	}
	if st.STT.SelectedModel != dservice.OfflineSTTDefaultModel {
		t.Fatalf("selectedModel = %q, want the catalog default", st.STT.SelectedModel)
	}
	if st.STT.Language != "auto" {
		t.Fatalf("language = %q, want auto", st.STT.Language)
	}
	if len(st.STT.Models) != len(dservice.OfflineSTTModels) {
		t.Fatalf("models = %d", len(st.STT.Models))
	}
	for _, m := range st.STT.Models {
		if m.Installed {
			t.Fatalf("model %s reported installed on empty disk", m.ID)
		}
	}
	if st.TTS.Supported != dservice.OfflineTTSSupported(runtime.GOOS, runtime.GOARCH) {
		t.Fatal("tts.supported must come from the platform")
	}
	if st.TTS.EngineInstalled || st.TTS.Ready || st.TTS.Installing || st.TTS.SelectedVoice != "" {
		t.Fatalf("empty install reported %+v", st.TTS)
	}
	if st.TTS.PythonFound || st.TTS.PythonVersion != "" {
		t.Fatalf("python = %q/%v, want none on the fake installer", st.TTS.PythonVersion, st.TTS.PythonFound)
	}
	if len(st.TTS.Voices) != len(dservice.OfflineTTSVoices()) {
		t.Fatalf("voices = %d, want the catalog", len(st.TTS.Voices))
	}
	for _, v := range st.TTS.Voices {
		if v.Installed {
			t.Fatalf("voice %s reported installed on empty disk", v.ID)
		}
		if v.Licence == nil || v.Licence.Name == "" {
			t.Fatalf("voice %s licence = %+v, want the catalog licence", v.ID, v.Licence)
		}
	}
}

func TestOfflineStatusReady(t *testing.T) {
	inst := &fakeInstaller{engine: true, resolvable: true, models: map[string]bool{"ggml-small": true}}
	o := newOfflineForTest(inst, OfflineSettings{Model: "ggml-small", Language: "id"}, &eventLog{})
	st, err := o.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.STT.Ready {
		t.Fatal("engine + selected model installed must be ready")
	}
	if st.STT.Language != "id" {
		t.Fatalf("language = %q", st.STT.Language)
	}
}

func TestOfflineStatusNotReadyWhenSelectedMissing(t *testing.T) {
	inst := &fakeInstaller{engine: true, resolvable: true, models: map[string]bool{"ggml-tiny": true}}
	o := newOfflineForTest(inst, OfflineSettings{Model: "ggml-small"}, &eventLog{})
	st, _ := o.Status(context.Background())
	if st.STT.Ready {
		t.Fatal("ready with the selected model absent")
	}
}

// An engine whose files are there but that does not start is installed, never
// ready.
func TestOfflineStatusBrokenEngine(t *testing.T) {
	o := newOfflineForTest(&fakeInstaller{engine: true, resolvable: true, engineReason: "missing system libraries: libgomp.so.1",
		models: map[string]bool{"ggml-small": true}}, OfflineSettings{Model: "ggml-small"}, &eventLog{})
	st, err := o.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.STT.Ready || !st.STT.EngineInstalled || st.STT.Engine.Usable() || st.STT.Engine.Reason == "" {
		t.Fatalf("status = %+v", st.STT)
	}
}

// A PATH/WHISPER_BIN engine is resolvable but not installed: the status
// reports engineInstalled false, while ready still follows resolution.
func TestOfflineStatusResolvableEngineIsNotInstalled(t *testing.T) {
	models := map[string]bool{"ggml-small": true}

	pathOnly := newOfflineForTest(&fakeInstaller{resolvable: true, models: models},
		OfflineSettings{Model: "ggml-small"}, &eventLog{})
	st, err := pathOnly.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.STT.EngineInstalled {
		t.Fatal("a PATH-only engine reported as installed")
	}
	if !st.STT.Ready {
		t.Fatal("resolvable engine + installed selected model must be ready")
	}

	noModel := newOfflineForTest(&fakeInstaller{resolvable: true},
		OfflineSettings{Model: "ggml-small"}, &eventLog{})
	st, err = noModel.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.STT.EngineInstalled || st.STT.Ready {
		t.Fatalf("PATH engine with no managed model = %+v, want neither installed nor ready", st.STT)
	}
}

func TestInstallSTTUnknownModel(t *testing.T) {
	o := newOfflineForTest(&fakeInstaller{}, OfflineSettings{}, &eventLog{})
	err := o.InstallSTT(context.Background(), "ggml-nope")
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 400 {
		t.Fatalf("err = %v, want a 400", err)
	}
}

func TestInstallSTTRunningConflict(t *testing.T) {
	release := make(chan struct{})
	inst := &fakeInstaller{installFn: func(ctx context.Context, _ dservice.OfflineSpeechModel, _ func(dservice.OfflineInstallProgress)) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	log := &eventLog{}
	o := newOfflineForTest(inst, OfflineSettings{}, log)
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatalf("first install: %v", err)
	}
	// Wait until the install is actually in flight.
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.STT.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	err := o.InstallSTT(context.Background(), "ggml-base")
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 409 {
		t.Fatalf("err = %v, want a 409", err)
	}
	close(release)
	waitInstallDone(t, o)
}

func TestInstallSTTSuccessEmitsDone(t *testing.T) {
	inst := &fakeInstaller{}
	log := &eventLog{}
	o := newOfflineForTest(inst, OfflineSettings{}, log)
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatalf("install: %v", err)
	}
	waitInstallDone(t, o)
	evs := log.all()
	if len(evs) == 0 {
		t.Fatal("no progress events")
	}
	last := evs[len(evs)-1]
	if last.Phase != dservice.OfflinePhaseDone || last.Kind != "stt" {
		t.Fatalf("final event = %+v, want done/stt", last)
	}
	if len(inst.installed) != 1 || inst.installed[0] != "ggml-tiny" {
		t.Fatalf("installed = %v", inst.installed)
	}
}

func TestInstallSTTFailureEmitsFailed(t *testing.T) {
	inst := &fakeInstaller{installErr: errors.New("boom download")}
	log := &eventLog{}
	o := newOfflineForTest(inst, OfflineSettings{}, log)
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatalf("install: %v", err)
	}
	waitInstallDone(t, o)
	last := log.last()
	if last.Phase != dservice.OfflinePhaseFailed || last.Error != "boom download" {
		t.Fatalf("final event = %+v, want failed with the error", last)
	}
}

func TestCancelSTT(t *testing.T) {
	inst := &fakeInstaller{installFn: func(ctx context.Context, _ dservice.OfflineSpeechModel, _ func(dservice.OfflineInstallProgress)) {
		<-ctx.Done()
	}}
	log := &eventLog{}
	o := newOfflineForTest(inst, OfflineSettings{}, log)
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.STT.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := o.CancelSTT(context.Background()); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	last := log.last()
	if last.Phase != dservice.OfflinePhaseFailed || last.Error != "install cancelled" {
		t.Fatalf("final event = %+v, want failed/cancelled", last)
	}
	// Cancelling with nothing running is a no-op.
	if err := o.CancelSTT(context.Background()); err != nil {
		t.Fatalf("second cancel: %v", err)
	}
}

func TestRemoveSTT(t *testing.T) {
	inst := &fakeInstaller{}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	if err := o.RemoveSTT(context.Background()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !inst.removed {
		t.Fatal("installer.Remove not called")
	}
}

func TestRemoveSTTRefusedWhileInstalling(t *testing.T) {
	release := make(chan struct{})
	inst := &fakeInstaller{installFn: func(ctx context.Context, _ dservice.OfflineSpeechModel, _ func(dservice.OfflineInstallProgress)) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.STT.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	err := o.RemoveSTT(context.Background())
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 409 {
		t.Fatalf("err = %v, want a 409", err)
	}
	close(release)
	waitInstallDone(t, o)
}

func TestOfflineStatusNilInstaller(t *testing.T) {
	o := NewOffline(OfflineDeps{Settings: func() OfflineSettings { return OfflineSettings{} }})
	st, err := o.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.STT.EngineInstalled || st.STT.Ready {
		t.Fatal("nil installer reported installed/ready")
	}
	if st.TTS.EngineInstalled || st.TTS.Ready || st.TTS.PythonFound {
		t.Fatal("nil installer reported tts installed/ready/python")
	}
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err == nil {
		t.Fatal("install accepted with no installer")
	}
	if err := o.InstallTTS(context.Background(), "id_id-voice", true); err == nil {
		t.Fatal("tts install accepted with no installer")
	}
	if err := o.RemoveTTS(); err == nil {
		t.Fatal("tts remove accepted with no installer")
	}
}

func ttsVoiceID(t *testing.T) string {
	t.Helper()
	voices := dservice.OfflineTTSVoices()
	if len(voices) == 0 {
		t.Fatal("the TTS catalog is empty")
	}
	return voices[0].ID
}

func TestInstallTTSUnknownVoice(t *testing.T) {
	inst := &fakeInstaller{}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	err := o.InstallTTS(context.Background(), "no-such-voice", true)
	if !errors.Is(err, ErrOfflineVoiceUnknown) {
		t.Fatalf("err = %v, want ErrOfflineVoiceUnknown", err)
	}
	if inst.voiceCalls != 0 {
		t.Fatal("installer called for an unknown voice")
	}
}

func TestInstallTTSConsentRequired(t *testing.T) {
	inst := &fakeInstaller{}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	err := o.InstallTTS(context.Background(), ttsVoiceID(t), false)
	if !errors.Is(err, ErrOfflineConsentRequired) {
		t.Fatalf("err = %v, want ErrOfflineConsentRequired", err)
	}
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 400 || ae.Error() != "Accept the voice's licence before you install." {
		t.Fatalf("err = %v, want a 400 with the licence message", err)
	}
	if inst.voiceCalls != 0 {
		t.Fatal("installer called without consent")
	}
}

// A successful install never writes the selection — installing changes
// what is on disk, not which source the speech role runs; the owner
// picks the voice in Settings → Models.
func TestInstallTTSSuccessDoesNotSelectVoice(t *testing.T) {
	voiceID := ttsVoiceID(t)
	inst := &fakeInstaller{voiceFn: func(_ context.Context, v dservice.OfflineVoice, report func(dservice.OfflineInstallProgress)) {
		report(dservice.OfflineInstallProgress{Phase: dservice.OfflinePhaseEngine, Message: "engine"})
		report(dservice.OfflineInstallProgress{Phase: dservice.OfflinePhaseDone, Message: "done"})
	}}
	log := &eventLog{}
	sel := &ttsSelection{}
	o := newOfflineTTSForTest(inst, OfflineSettings{}, log, sel)
	if err := o.InstallTTS(context.Background(), voiceID, true); err != nil {
		t.Fatalf("install: %v", err)
	}
	waitTTSInstallDone(t, o)
	if inst.voiceCalls != 1 {
		t.Fatalf("InstallVoice calls = %d, want 1", inst.voiceCalls)
	}
	if sel.count() != 0 || sel.value() != "" {
		t.Fatalf("SelectVoice called %d times with %q — install must not change the selection", sel.count(), sel.value())
	}
	evs := log.all()
	if len(evs) == 0 {
		t.Fatal("no progress events")
	}
	for _, ev := range evs {
		if ev.Kind != "tts" {
			t.Fatalf("event kind = %q, want tts", ev.Kind)
		}
	}
	last := evs[len(evs)-1]
	if last.Phase != dservice.OfflinePhaseDone {
		t.Fatalf("final event = %+v, want done — the installer's own done is not doubled", last)
	}
	// The installer's own terminal frames are swallowed: exactly one
	// done, and it is the use case's.
	dones := 0
	for _, ev := range evs {
		if ev.Phase == dservice.OfflinePhaseDone {
			dones++
		}
	}
	if dones != 1 {
		t.Fatalf("done events = %d, want exactly 1", dones)
	}
}

func TestInstallTTSFailureEmitsFailed(t *testing.T) {
	inst := &fakeInstaller{voiceErr: errors.New("boom piper")}
	log := &eventLog{}
	o := newOfflineTTSForTest(inst, OfflineSettings{}, log, &ttsSelection{})
	if err := o.InstallTTS(context.Background(), ttsVoiceID(t), true); err != nil {
		t.Fatalf("install: %v", err)
	}
	waitTTSInstallDone(t, o)
	last := log.last()
	if last.Phase != dservice.OfflinePhaseFailed || last.Kind != "tts" || last.Error != "boom piper" {
		t.Fatalf("final event = %+v, want failed/tts with the error", last)
	}
}

func TestInstallTTSRunningConflict(t *testing.T) {
	release := make(chan struct{})
	inst := &fakeInstaller{installFn: func(ctx context.Context, _ dservice.OfflineSpeechModel, _ func(dservice.OfflineInstallProgress)) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	o := newOfflineForTest(inst, OfflineSettings{}, &eventLog{})
	if err := o.InstallSTT(context.Background(), "ggml-tiny"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.STT.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	err := o.InstallTTS(context.Background(), ttsVoiceID(t), true)
	if !errors.Is(err, ErrOfflineInstallRunning) {
		t.Fatalf("err = %v, want ErrOfflineInstallRunning", err)
	}
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 409 {
		t.Fatalf("err = %v, want a 409", err)
	}
	close(release)
	waitInstallDone(t, o)
}

func TestOfflineTTSStatusReady(t *testing.T) {
	voiceID := ttsVoiceID(t)
	newStatus := func(piper, voiceInstalled bool, selected string) OfflineTTSStatus {
		inst := &fakeInstaller{
			piper: piper,
			voices: map[string]bool{
				voiceID: voiceInstalled,
			},
			pythonVersion: "3.12.4",
			pythonFound:   true,
		}
		o := newOfflineForTest(inst, OfflineSettings{Voice: selected}, &eventLog{})
		st, err := o.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st.TTS
	}

	// ready needs all three: engine, a selection, and that voice on disk.
	if !newStatus(true, true, voiceID).Ready {
		t.Fatal("engine + selected installed voice must be ready")
	}
	if newStatus(false, true, voiceID).Ready {
		t.Fatal("ready without the engine")
	}
	if newStatus(true, false, voiceID).Ready {
		t.Fatal("ready with the selected voice absent")
	}
	if newStatus(true, true, "").Ready {
		t.Fatal("ready without a selection")
	}
	// A selection naming a voice that is not the installed one is not ready.
	if newStatus(true, true, "other-voice").Ready {
		t.Fatal("ready when the selected id is not the installed voice")
	}

	full := newStatus(true, true, voiceID)
	if !full.PythonFound || full.PythonVersion != "3.12.4" {
		t.Fatalf("python = %q/%v, want 3.12.4/true", full.PythonVersion, full.PythonFound)
	}
	if full.SelectedVoice != voiceID {
		t.Fatalf("selectedVoice = %q", full.SelectedVoice)
	}
	var licensed *OfflineVoiceStatus
	for i := range full.Voices {
		if full.Voices[i].ID == voiceID {
			licensed = &full.Voices[i]
		}
	}
	if licensed == nil || licensed.Licence == nil || licensed.Licence.Name != "CC BY-NC-SA 4.0" {
		t.Fatalf("voice licence = %+v, want the catalog licence", licensed)
	}
}

func TestCancelTTS(t *testing.T) {
	inst := &fakeInstaller{voiceFn: func(ctx context.Context, _ dservice.OfflineVoice, _ func(dservice.OfflineInstallProgress)) {
		<-ctx.Done()
	}}
	log := &eventLog{}
	o := newOfflineTTSForTest(inst, OfflineSettings{}, log, &ttsSelection{})
	if err := o.InstallTTS(context.Background(), ttsVoiceID(t), true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.TTS.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	o.CancelTTS()
	last := log.last()
	if last.Phase != dservice.OfflinePhaseFailed || last.Kind != "tts" || last.Error != "install cancelled" {
		t.Fatalf("final event = %+v, want failed/cancelled", last)
	}
	// Cancelling with nothing running is a no-op.
	o.CancelTTS()
}

func TestRemoveTTS(t *testing.T) {
	voiceID := ttsVoiceID(t)
	inst := &fakeInstaller{}
	sel := &ttsSelection{id: voiceID}
	o := newOfflineTTSForTest(inst, OfflineSettings{Voice: voiceID}, &eventLog{}, sel)
	if err := o.RemoveTTS(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if len(inst.voiceRemoved) != 1 {
		t.Fatalf("RemoveVoice calls = %v", inst.voiceRemoved)
	}
	if sel.value() != "" {
		t.Fatalf("selected voice = %q after remove, want cleared", sel.value())
	}
}

func TestRemoveTTSRefusedWhileInstalling(t *testing.T) {
	release := make(chan struct{})
	inst := &fakeInstaller{voiceFn: func(ctx context.Context, _ dservice.OfflineVoice, _ func(dservice.OfflineInstallProgress)) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	o := newOfflineTTSForTest(inst, OfflineSettings{}, &eventLog{}, &ttsSelection{})
	if err := o.InstallTTS(context.Background(), ttsVoiceID(t), true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := o.Status(context.Background())
		if st.TTS.Installing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("install never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	err := o.RemoveTTS()
	var ae apperror.IAppError
	if !errors.As(err, &ae) || ae.StatusCode() != 409 {
		t.Fatalf("err = %v, want a 409", err)
	}
	close(release)
	waitTTSInstallDone(t, o)
}
