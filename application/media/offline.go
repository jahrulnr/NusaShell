package appmedia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// OfflineDeps wires the offline speech use cases: the installer's disk
// side, the live settings probe and voice-selection write, and the
// progress sink the composition root points at the WebSocket hub.
type OfflineDeps struct {
	Installer dservice.OfflineInstaller
	// Settings reads the owner's offline speech choices live: the
	// selected STT catalog model, the language hint, and the selected
	// TTS voice. A read failure answers the zero value — status then
	// shows the catalog default.
	Settings func() OfflineSettings
	// SelectVoice persists "" as media.tts_offline_voice when the
	// installed voice is removed — installing never changes the
	// selection. Nil skips the write.
	SelectVoice func(voiceID string) error
	// Synthesizer is the offline voice's speech engine; nil means this
	// build cannot speak offline — SpeakOffline answers not-ready.
	Synthesizer dservice.OfflineSynthesizer
	// Emit publishes one offline.install progress event; nil drops them.
	Emit func(OfflineInstallEvent)
	// Spawn runs the install goroutine; nil means go.
	Spawn func(func())
}

// OfflineSettings is the owner's offline speech selection at one moment.
type OfflineSettings struct {
	Model    string // STT catalog id; "" = the catalog default
	Language string // STT ISO-639-1 hint; "" or "auto" = detect
	Voice    string // TTS catalog id; "" = none selected
}

// OfflineInstallEvent is the offline.install WebSocket payload.
type OfflineInstallEvent struct {
	Kind         string `json:"kind"`
	Phase        string `json:"phase"`
	BytesFetched int64  `json:"bytesFetched"`
	BytesTotal   int64  `json:"bytesTotal"`
	Message      string `json:"message"`
	Error        string `json:"error"`
}

// OfflineModelStatus is one catalog model's disk state.
type OfflineModelStatus struct {
	ID        string
	Label     string
	SizeBytes int64
	Installed bool
}

// OfflineVoiceLicence is the licence a voice's consent screen names;
// nil on the wire when the catalog voice needs no consent.
type OfflineVoiceLicence struct {
	Name string
	URL  string
}

// OfflineVoiceStatus is one catalog voice's disk state.
type OfflineVoiceStatus struct {
	ID        string
	Label     string
	Language  string
	SizeBytes int64
	Installed bool
	Licence   *OfflineVoiceLicence
}

// OfflineSTTStatus is the speech-to-text half of the offline surface.
type OfflineSTTStatus struct {
	// Supported says the one-click install has an engine for this platform.
	// An engine the owner put there still counts where it is false.
	Supported bool
	// EngineInstalled says the managed engine's files are on disk, not that
	// they run; Engine is what a call would run and whether it starts.
	EngineInstalled bool
	Engine          dservice.OfflineEngine
	Models          []OfflineModelStatus
	SelectedModel   string
	Language        string
	Ready           bool
	Installing      bool
}

// OfflineTTSStatus is the text-to-speech half of the offline surface.
type OfflineTTSStatus struct {
	Supported bool
	// EngineInstalled says the managed engine's files are on disk, not that
	// they run; Engine says whether it starts.
	EngineInstalled bool
	Engine          dservice.OfflineEngine
	PythonFound     bool
	PythonVersion   string
	Voices          []OfflineVoiceStatus
	SelectedVoice   string
	Ready           bool
	Installing      bool
}

// OfflineStatus is the whole offline speech surface for GET
// /api/media/offline.
type OfflineStatus struct {
	Platform string
	STT      OfflineSTTStatus
	TTS      OfflineTTSStatus
}

// Offline install refusals. Each carries its HTTP status so the wire
// answer survives RespondError unchanged; callers compare with
// errors.Is.
var (
	ErrOfflineVoiceUnknown        = apperror.New(400, "unknown voice", nil)
	ErrOfflineConsentRequired     = apperror.New(400, "Accept the voice's licence before you install.", nil)
	ErrOfflinePlatformUnsupported = apperror.New(400, "platform not supported", nil)
	ErrOfflineInstallRunning      = apperror.New(409, "install already running", nil)
)

// errOfflineNotReady is SpeakOffline's answer when the offline voice
// cannot serve — speakRole asks SpeakReady first, so reaching it means
// readiness raced the call.
var errOfflineNotReady = errors.New("offline voice is not ready")

// Offline runs the offline speech install use cases. One install runs at
// a time across every kind — a second start is refused with 409.
type Offline struct {
	installer   dservice.OfflineInstaller
	settings    func() OfflineSettings
	selectVoice func(string) error
	synthesizer dservice.OfflineSynthesizer
	emit        func(OfflineInstallEvent)
	spawn       func(func())

	mu     sync.Mutex
	active bool
	kind   string
	cancel context.CancelFunc
	done   chan struct{}
}

// NewOffline builds the use case. installer may be nil — status then
// reports nothing installed and installs are refused.
func NewOffline(deps OfflineDeps) *Offline {
	o := &Offline{
		installer: deps.Installer,
		emit:      deps.Emit,
	}
	if deps.Settings != nil {
		o.settings = deps.Settings
	}
	if deps.SelectVoice != nil {
		o.selectVoice = deps.SelectVoice
	}
	if deps.Synthesizer != nil {
		o.synthesizer = deps.Synthesizer
	}
	if deps.Spawn != nil {
		o.spawn = deps.Spawn
	} else {
		o.spawn = func(f func()) { go f() }
	}
	return o
}

// UseProgress wires the progress sink after construction — the WebSocket
// hub exists only after compose returns, so serve attaches it then.
func (o *Offline) UseProgress(emit func(OfflineInstallEvent)) {
	o.emit = emit
}

// Status snapshots the offline speech surface: platform support, what is
// on disk, the owner's selection, readiness, and whether an install runs.
func (o *Offline) Status(ctx context.Context) (OfflineStatus, error) {
	goos, goarch := runtime.GOOS, runtime.GOARCH
	out := OfflineStatus{
		Platform: goos + "/" + goarch,
		STT: OfflineSTTStatus{
			Supported: dservice.OfflineSTTSupported(goos, goarch),
			Models:    []OfflineModelStatus{},
		},
		TTS: OfflineTTSStatus{
			Supported: dservice.OfflineTTSSupported(goos, goarch),
			Voices:    []OfflineVoiceStatus{},
		},
	}

	settings := OfflineSettings{}
	if o.settings != nil {
		settings = o.settings()
	}
	selected := settings.Model
	if selected == "" {
		selected = dservice.OfflineSTTDefaultModel
	}
	language := settings.Language
	if language == "" {
		language = "auto"
	}
	out.STT.SelectedModel = selected
	out.STT.Language = language
	out.TTS.SelectedVoice = settings.Voice

	installed := map[string]bool{}
	if o.installer != nil {
		out.STT.EngineInstalled = o.installer.EngineInstalled()
		out.STT.Engine = o.installer.Engine()
		for _, m := range dservice.OfflineSTTModels {
			ok := o.installer.ModelInstalled(m.ID)
			installed[m.ID] = ok
			out.STT.Models = append(out.STT.Models, OfflineModelStatus{
				ID: m.ID, Label: m.Label, SizeBytes: m.SizeBytes, Installed: ok,
			})
		}
		out.TTS.EngineInstalled = o.installer.PiperInstalled()
		out.TTS.Engine = o.installer.PiperEngine()
		out.TTS.PythonVersion, out.TTS.PythonFound = o.installer.DetectPython(ctx)
		for _, v := range dservice.OfflineTTSVoices() {
			ok := o.installer.VoiceInstalled(v)
			var licence *OfflineVoiceLicence
			if dservice.OfflineVoiceNeedsConsent(v) {
				licence = &OfflineVoiceLicence{Name: v.LicenceName, URL: v.LicenceURL}
			}
			out.TTS.Voices = append(out.TTS.Voices, OfflineVoiceStatus{
				ID: v.ID, Label: v.Label, Language: v.Language,
				SizeBytes: v.SizeBytes, Installed: ok, Licence: licence,
			})
		}
	}
	out.STT.Ready = dservice.OfflineSTTReady(out.STT.Engine, selected, installed)
	out.TTS.Ready, _ = o.ttsReady(out.TTS.SelectedVoice)

	o.mu.Lock()
	out.STT.Installing = o.active && o.kind == "stt"
	out.TTS.Installing = o.active && o.kind == "tts"
	o.mu.Unlock()
	return out, nil
}

// InstallSTT starts one offline STT install for a catalog model and
// returns immediately; progress rides Emit as offline.install events
// ending in done or failed. A second start while one runs is a 409.
func (o *Offline) InstallSTT(ctx context.Context, modelID string) error {
	if o.installer == nil {
		return apperror.New(501, "offline speech is not available in this build", nil)
	}
	model, ok := dservice.OfflineSTTModelByID(modelID)
	if !ok {
		return apperror.New(400, "unknown offline speech model "+modelID, nil)
	}
	if !dservice.OfflineSTTInstallable(runtime.GOOS, runtime.GOARCH, o.installer.Engine()) {
		return apperror.New(400, "offline speech-to-text is not available on this platform", nil)
	}
	if !o.begin("stt") {
		return apperror.New(409, "an offline install is already running", nil)
	}
	octx, cancel := context.WithCancel(context.Background())
	o.mu.Lock()
	o.cancel = cancel
	o.done = make(chan struct{})
	o.mu.Unlock()

	o.spawn(func() {
		defer o.end()
		err := o.installer.Install(octx, model, func(p dservice.OfflineInstallProgress) {
			o.emitEvent(OfflineInstallEvent{Kind: "stt", Phase: p.Phase, BytesFetched: p.BytesFetched, BytesTotal: p.BytesTotal, Message: p.Message})
		})
		switch {
		case err == nil:
			o.emitEvent(OfflineInstallEvent{Kind: "stt", Phase: dservice.OfflinePhaseDone, Message: "Offline speech-to-text ready"})
		case errors.Is(err, context.Canceled) || octx.Err() != nil:
			o.emitEvent(OfflineInstallEvent{Kind: "stt", Phase: dservice.OfflinePhaseFailed, Error: "install cancelled"})
		default:
			o.emitEvent(OfflineInstallEvent{Kind: "stt", Phase: dservice.OfflinePhaseFailed, Error: err.Error()})
		}
	})
	return nil
}

// begin claims the single install slot; false when one already runs.
func (o *Offline) begin(kind string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active {
		return false
	}
	o.active = true
	o.kind = kind
	return true
}

// end releases the install slot and closes the done channel.
func (o *Offline) end() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.active = false
	o.kind = ""
	o.cancel = nil
	if o.done != nil {
		close(o.done)
		o.done = nil
	}
}

// CancelSTT stops the in-flight STT install and waits briefly for the
// worker to notice. Cancelling when nothing runs is a no-op.
func (o *Offline) CancelSTT(_ context.Context) error {
	o.mu.Lock()
	if !o.active || o.kind != "stt" {
		o.mu.Unlock()
		return nil
	}
	cancel := o.cancel
	done := o.done
	if cancel != nil {
		cancel()
	}
	o.mu.Unlock()
	if done != nil {
		<-done
	}
	return nil
}

// RemoveSTT deletes the managed engine and every installed STT model.
// A running install is refused with 409 — removing mid-download would
// race the verify-and-rename.
func (o *Offline) RemoveSTT(ctx context.Context) error {
	if o.installer == nil {
		return apperror.New(501, "offline speech is not available in this build", nil)
	}
	o.mu.Lock()
	if o.active {
		o.mu.Unlock()
		return apperror.New(409, "an offline install is running — cancel it before removing", nil)
	}
	o.mu.Unlock()
	return o.installer.Remove(ctx)
}

// InstallTTS starts one offline TTS install for a catalog voice and
// returns immediately; progress rides Emit as offline.install events
// ending in done or failed. A voice whose licence the domain marks as
// consent-gated needs consent=true — the rule lives in
// OfflineVoiceNeedsConsent, not here. A second start while one runs is
// a 409.
func (o *Offline) InstallTTS(ctx context.Context, voiceID string, consent bool) error {
	if o.installer == nil {
		return apperror.New(501, "offline speech is not available in this build", nil)
	}
	voice, ok := dservice.OfflineTTSVoiceByID(voiceID)
	if !ok {
		return ErrOfflineVoiceUnknown
	}
	if dservice.OfflineVoiceNeedsConsent(voice) && !consent {
		return ErrOfflineConsentRequired
	}
	if !dservice.OfflineTTSSupported(runtime.GOOS, runtime.GOARCH) {
		return ErrOfflinePlatformUnsupported
	}
	if !o.begin("tts") {
		return ErrOfflineInstallRunning
	}
	octx, cancel := context.WithCancel(context.Background())
	o.mu.Lock()
	o.cancel = cancel
	o.done = make(chan struct{})
	o.mu.Unlock()

	o.spawn(func() {
		defer o.end()
		err := o.installer.InstallVoice(octx, voice, func(p dservice.OfflineInstallProgress) {
			// The installer reports its own terminal frames; the use
			// case owns done/failed so the voice selection lands
			// before "ready" and a selection failure is reported.
			if p.Phase == dservice.OfflinePhaseDone || p.Phase == dservice.OfflinePhaseFailed {
				return
			}
			o.emitEvent(OfflineInstallEvent{Kind: "tts", Phase: p.Phase, BytesFetched: p.BytesFetched, BytesTotal: p.BytesTotal, Message: p.Message})
		})
		switch {
		case err == nil:
			// Installing never changes the selection — the owner picks
			// the voice in Settings → Models.
			o.emitEvent(OfflineInstallEvent{Kind: "tts", Phase: dservice.OfflinePhaseDone, Message: "Offline voice ready"})
		case errors.Is(err, context.Canceled) || octx.Err() != nil:
			o.emitEvent(OfflineInstallEvent{Kind: "tts", Phase: dservice.OfflinePhaseFailed, Error: "install cancelled"})
		default:
			o.emitEvent(OfflineInstallEvent{Kind: "tts", Phase: dservice.OfflinePhaseFailed, Error: err.Error()})
		}
	})
	return nil
}

// CancelTTS stops the in-flight TTS install and waits briefly for the
// worker to notice. Cancelling when nothing runs is a no-op.
func (o *Offline) CancelTTS() {
	o.mu.Lock()
	if !o.active || o.kind != "tts" {
		o.mu.Unlock()
		return
	}
	cancel := o.cancel
	done := o.done
	if cancel != nil {
		cancel()
	}
	o.mu.Unlock()
	if done != nil {
		<-done
	}
}

// RemoveTTS deletes the piper venv and every installed voice, then
// clears the selected voice. A running install is refused with 409 —
// the same check RemoveSTT uses.
func (o *Offline) RemoveTTS() error {
	if o.installer == nil {
		return apperror.New(501, "offline speech is not available in this build", nil)
	}
	o.mu.Lock()
	if o.active {
		o.mu.Unlock()
		return apperror.New(409, "an offline install is running — cancel it before removing", nil)
	}
	o.mu.Unlock()
	selected := o.VoiceID()
	voice, _ := dservice.OfflineTTSVoiceByID(selected)
	if err := o.installer.RemoveVoice(voice); err != nil {
		return err
	}
	if o.selectVoice != nil {
		return o.selectVoice("")
	}
	return nil
}

// ttsReady is the single definition of tts.ready — the rule Status
// reports and SpeakReady asks: the named voice is selected, that voice's
// files are on disk, and the managed piper engine starts. selected is the
// media.tts_offline_voice value; an empty or unknown id is never ready.
// reason is set only when the engine is there and cannot run.
func (o *Offline) ttsReady(selected string) (ok bool, reason string) {
	if o.installer == nil {
		return false, ""
	}
	voice, ok := dservice.OfflineTTSVoiceByID(selected)
	if !ok || !o.installer.VoiceInstalled(voice) {
		return false, ""
	}
	engine := o.installer.PiperEngine()
	return engine.Usable(), engine.Reason
}

// SpeakReady reports whether the offline voice can serve a speak call
// now — the same readiness SpeakOffline checks before synthesizing, so
// the speech-source rule can pick it without a trial call. reason is set
// only when the selected voice is installed and its engine cannot run.
func (o *Offline) SpeakReady() (ok bool, reason string) {
	if o.installer == nil || o.synthesizer == nil {
		return false, ""
	}
	selected := o.VoiceID()
	return o.ttsReady(selected)
}

// VoiceID names the voice the owner selected, "" when none is.
func (o *Offline) VoiceID() string {
	if o.settings == nil {
		return ""
	}
	return o.settings().Voice
}

// SpeakOffline reads req.Text aloud with the installed piper voice — the
// offline source the speech role runs when it assigns no cloud model. It
// answers errOfflineNotReady when the voice cannot serve — no synthesizer,
// no engine, no selection, or the files absent. A voice argument naming
// another voice is a 400; a synthesis failure is the error itself.
// Instructions and speed are cloud-speech concepts piper does not take;
// the offline path ignores them.
func (o *Offline) SpeakOffline(ctx context.Context, req dservice.SpeechRequest) (dservice.Media, error) {
	if o.installer == nil || o.synthesizer == nil {
		return dservice.Media{}, errOfflineNotReady
	}
	selected := o.VoiceID()
	if ok, reason := o.ttsReady(selected); !ok {
		if reason != "" {
			return dservice.Media{}, fmt.Errorf("%w: %s", errOfflineNotReady, reason)
		}
		return dservice.Media{}, errOfflineNotReady
	}
	if req.Voice != "" && req.Voice != selected {
		return dservice.Media{}, apperror.New(400, fmt.Sprintf("Offline voice %q is not installed. The installed offline voice is %q.", req.Voice, selected), nil)
	}
	tmp, err := os.CreateTemp("", "nusashell-voice-*.wav")
	if err != nil {
		return dservice.Media{}, err
	}
	wavPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		os.Remove(wavPath)
		return dservice.Media{}, err
	}
	defer os.Remove(wavPath)
	if err := o.synthesizer.Synthesize(ctx, dservice.OfflineSynthesisRequest{
		Text: req.Text, VoiceID: selected, OutputPath: wavPath,
	}); err != nil {
		return dservice.Media{}, err
	}
	data, err := os.ReadFile(wavPath)
	if err != nil {
		return dservice.Media{}, err
	}
	return dservice.Media{MediaType: "audio/wav", Data: data}, nil
}

// emitEvent publishes one progress frame when a sink is wired.
func (o *Offline) emitEvent(ev OfflineInstallEvent) {
	if o.emit != nil {
		o.emit(ev)
	}
}
