package service

import (
	"context"
	"strconv"
	"strings"
)

// Offline speech is the local engine pair behind the media offline
// surface: whisper.cpp transcribes and (once its catalog is cleared)
// piper speaks, on this machine. ResolveSpeechSource is the one rule
// that decides when they run instead of an assigned cloud model.
// Nothing here runs at startup — engines resolve per call and a
// missing binary or model is a per-call error, so the app boots with
// nothing installed.
//
// Catalog values were verified against upstream on 2026-12-16 (ticket
// #276 licensing gate): the engine releases and every model file are MIT;
// sizes are exact byte counts and SHA-256 is the Hugging Face LFS oid.
// The app downloads these at install time and never ships them.

// OfflineSpeechModel is one installable offline speech model file: the
// stable picker id, its upstream file name, exact size, and SHA-256 the
// installer verifies before the file is renamed into place.
type OfflineSpeechModel struct {
	ID        string
	Label     string
	SizeBytes int64
	SHA256    string
	File      string // file name inside the upstream repository
	Default   bool   // pre-selected in the picker when nothing is chosen
}

// OfflineSTTDefaultModel is the catalog id Settings pre-selects.
const OfflineSTTDefaultModel = "ggml-small"

// OfflineSTTModels is the curated multilingual whisper.cpp catalog —
// every entry serves Indonesian and English; the `.en` variants are
// deliberately excluded.
var OfflineSTTModels = []OfflineSpeechModel{
	{ID: "ggml-tiny", Label: "Whisper tiny — fastest, rough accuracy", SizeBytes: 77_691_713, SHA256: "be07e048e1e599ad46341c8d2a135645097a538221678b7acdd1b1919c6e1b21", File: "ggml-tiny.bin"},
	{ID: "ggml-base", Label: "Whisper base — light", SizeBytes: 147_951_465, SHA256: "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe", File: "ggml-base.bin"},
	{ID: "ggml-small-q5_1", Label: "Whisper small (q5_1) — compact, close to full small", SizeBytes: 190_085_487, SHA256: "ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb", File: "ggml-small-q5_1.bin"},
	{ID: "ggml-small", Label: "Whisper small — recommended default (id + en)", SizeBytes: 487_601_967, SHA256: "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b", File: "ggml-small.bin", Default: true},
	{ID: "ggml-large-v3-turbo-q5_0", Label: "Whisper large-v3-turbo (q5_0) — very accurate, compact", SizeBytes: 574_041_195, SHA256: "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2", File: "ggml-large-v3-turbo-q5_0.bin"},
	{ID: "ggml-large-v3-turbo", Label: "Whisper large-v3-turbo — most accurate", SizeBytes: 1_624_555_275, SHA256: "1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69", File: "ggml-large-v3-turbo.bin"},
}

// OfflineSTTModelByID resolves one catalog entry; ok is false for an id
// the catalog does not list.
func OfflineSTTModelByID(id string) (OfflineSpeechModel, bool) {
	for _, m := range OfflineSTTModels {
		if m.ID == id {
			return m, true
		}
	}
	return OfflineSpeechModel{}, false
}

// OfflineEngineAsset is one official engine release archive for a
// platform.
type OfflineEngineAsset struct {
	Name   string // asset file name inside the pinned release
	Kind   string // "tar.gz" | "zip"
	DiskMB int64  // rough extracted size hint for the progress UI
}

// offlineSTTEngineAssets mirrors the whisper.cpp b4938 release manifest —
// ggml ships no macOS CLI, so darwin is absent on purpose.
var offlineSTTEngineAssets = map[string]OfflineEngineAsset{
	"linux/amd64":   {Name: "whisper-bin-ubuntu-x64.tar.gz", Kind: "tar.gz", DiskMB: 10},
	"linux/arm64":   {Name: "whisper-bin-ubuntu-arm64.tar.gz", Kind: "tar.gz", DiskMB: 5},
	"windows/amd64": {Name: "whisper-bin-x64.zip", Kind: "zip", DiskMB: 9},
	"windows/386":   {Name: "whisper-bin-Win32.zip", Kind: "zip", DiskMB: 6},
}

// OfflineSTTEngineAsset resolves the pinned whisper.cpp release archive
// for a platform.
func OfflineSTTEngineAsset(goos, goarch string) (OfflineEngineAsset, bool) {
	a, ok := offlineSTTEngineAssets[goos+"/"+goarch]
	return a, ok
}

// OfflineSTTSupported reports whether this platform has an installable
// whisper.cpp engine. An engine already on PATH or under WHISPER_BIN still
// serves transcription on an unsupported platform — support here means the
// one-click install can run.
func OfflineSTTSupported(goos, goarch string) bool {
	_, ok := offlineSTTEngineAssets[goos+"/"+goarch]
	return ok
}

// OfflineTTSSupported reports whether this platform has an installable
// piper engine: a pinned piper-tts wheel the one-click install can fetch.
func OfflineTTSSupported(goos, goarch string) bool {
	_, ok := OfflinePiperWheelFor(goos, goarch)
	return ok
}

// Piper engine pin: wheels from PyPI piper-tts 1.9.1 (= GitHub v1.9.1).
const PiperVersion = "1.9.1"

// Interpreter range, inclusive. Python 3.14 is excluded on Intel macOS.
const PiperPythonMin = "3.11"
const PiperPythonMax = "3.13"

// OfflinePiperWheel is the pinned piper-tts wheel for one platform: the
// file name inside the PyPI release, its exact size, and SHA-256 the
// installer verifies before pip touches it.
type OfflinePiperWheel struct {
	Platform  string // "linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64"
	File      string
	SizeBytes int64
	SHA256    string
}

// offlinePiperWheels pins every piper_tts 1.9.1 wheel, verified against
// the PyPI digests (ticket #282, 2026-12-16).
var offlinePiperWheels = []OfflinePiperWheel{
	{Platform: "linux-amd64", File: "piper_tts-1.9.1-cp39-abi3-manylinux_2_17_x86_64.manylinux2014_x86_64.manylinux_2_28_x86_64.whl", SizeBytes: 34_808_703, SHA256: "caf5a2daf52232266ba32e3f6084bec162ad1a56d81e72f5bae27bdee1ef5b63"},
	{Platform: "linux-arm64", File: "piper_tts-1.9.1-cp39-abi3-manylinux_2_17_aarch64.manylinux2014_aarch64.manylinux_2_28_aarch64.whl", SizeBytes: 34_809_035, SHA256: "3e836518b8d8d2567d639399b974a99f97c9d0e990c3ca79470c837e21201224"},
	{Platform: "darwin-amd64", File: "piper_tts-1.9.1-cp39-abi3-macosx_10_9_x86_64.whl", SizeBytes: 34_789_287, SHA256: "0a9d0b451c16d1d8288053d3ab475937763363e8a14c301536e3ab0984871b86"},
	{Platform: "darwin-arm64", File: "piper_tts-1.9.1-cp39-abi3-macosx_11_0_arm64.whl", SizeBytes: 34_797_080, SHA256: "5cf6ae3c0af4803fc8c3a41fc91e8723d334bb42e0d0f10968487962502f70d0"},
	{Platform: "windows-amd64", File: "piper_tts-1.9.1-cp39-abi3-win_amd64.whl", SizeBytes: 34_801_230, SHA256: "0bd30481bbdddb5f1f4744986fed02951e73b994c03685070dd0f379f8525e54"},
}

// OfflinePiperWheelFor resolves the pinned piper-tts wheel for a
// GOOS/GOARCH pair.
func OfflinePiperWheelFor(goos, goarch string) (OfflinePiperWheel, bool) {
	platform := ""
	switch goos + "/" + goarch {
	case "linux/amd64":
		platform = "linux-amd64"
	case "linux/arm64":
		platform = "linux-arm64"
	case "darwin/amd64":
		platform = "darwin-amd64"
	case "darwin/arm64":
		platform = "darwin-arm64"
	case "windows/amd64":
		platform = "windows-amd64"
	}
	if platform == "" {
		return OfflinePiperWheel{}, false
	}
	for _, w := range offlinePiperWheels {
		if w.Platform == platform {
			return w, true
		}
	}
	return OfflinePiperWheel{}, false
}

// OfflineVoice is one installable piper voice: the stable picker id, its
// upstream file pair (the .onnx model and its .onnx.json config), exact
// sizes and SHA-256 pins, and the licence the consent screen shows.
// LicenceName empty means no consent screen.
type OfflineVoice struct {
	ID              string // "id_ID-news_tts-medium"
	Label           string // "Indonesian news voice (medium)"
	Language        string // "id_ID"
	SizeBytes       int64  // onnx
	SHA256          string // onnx
	ConfigSizeBytes int64  // onnx.json
	ConfigSHA256    string // onnx.json
	LicenceName     string // "CC BY-NC-SA 4.0"; empty = no consent screen
	LicenceURL      string
	Default         bool
}

// offlineTTSVoices is the cleared voice catalog — the licence gate ran
// 2026-12-16 (ticket #282): the dataset is CC BY-NC-SA 4.0, installable
// with the owner's consent decision; the base voice hifi_tts_92 is CC BY 4.0.
var offlineTTSVoices = []OfflineVoice{
	{
		ID: "id_ID-news_tts-medium", Label: "Indonesian news voice (medium)", Language: "id_ID",
		SizeBytes: 63_221_984, SHA256: "8c57c071ceef15308b56d7a6860b096d4c85d18195ad62fb118bfa7e7e48163f",
		ConfigSizeBytes: 6141, ConfigSHA256: "aaf5db003f2cfcd478340b52abe7cdea2f68dbdfe503c677f03470fa4f90b8fd",
		LicenceName: "CC BY-NC-SA 4.0", LicenceURL: "https://creativecommons.org/licenses/by-nc-sa/4.0/",
		Default: true,
	},
}

// OfflineTTSVoices returns the cleared voice catalog.
func OfflineTTSVoices() []OfflineVoice {
	return offlineTTSVoices
}

// OfflineTTSVoiceByID resolves one catalog voice; ok is false for an id
// the catalog does not list.
func OfflineTTSVoiceByID(id string) (OfflineVoice, bool) {
	for _, v := range offlineTTSVoices {
		if v.ID == id {
			return v, true
		}
	}
	return OfflineVoice{}, false
}

// PiperPythonSupported reports whether a "X.Y.Z" version string is inside
// the inclusive interpreter range the pinned wheel resolves on.
func PiperPythonSupported(version string) bool {
	parts := strings.SplitN(strings.TrimSpace(version), ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	return major == 3 && minor >= 11 && minor <= 13
}

// OfflineVoiceNeedsConsent reports whether installing v must pass the
// licence consent screen: any voice whose licence the catalog names.
func OfflineVoiceNeedsConsent(v OfflineVoice) bool {
	return v.LicenceName != ""
}

// Install phases an OfflineInstaller reports, in order. The final event
// of a run is done or failed.
const (
	OfflinePhaseEngine = "engine"
	OfflinePhaseModel  = "model"
	OfflinePhaseVerify = "verify"
	OfflinePhaseDone   = "done"
	OfflinePhaseFailed = "failed"
)

// OfflineInstallProgress reports one step of an install to the progress
// stream. BytesFetched/BytesTotal count within the current phase;
// BytesTotal 0 means the size is not known yet.
type OfflineInstallProgress struct {
	Phase        string
	BytesFetched int64
	BytesTotal   int64
	Message      string
}

// OfflineEngine is what looking for an offline engine found: the program a
// call would run, and why it cannot run here when asking it to start failed.
// A file that is there but does not start is never usable — its loader, a
// library, or its Python may be missing, or it is built for another machine.
type OfflineEngine struct {
	Path   string // "" when no engine was found
	Reason string // one plain clause; "" when the engine started, or none was found
}

// Usable reports whether the engine was found and started.
func (e OfflineEngine) Usable() bool { return e.Path != "" && e.Reason == "" }

// OfflineSTTReady is the offline transcription source's readiness rule: the
// engine a call would run starts, and the selected catalog model is on disk
// in the managed location. installed maps catalog id → present; selectedModel
// is the owner's choice (the catalog default when unset).
func OfflineSTTReady(engine OfflineEngine, selectedModel string, installed map[string]bool) bool {
	return engine.Usable() && installed[selectedModel]
}

// OfflineSTTInstallable reports whether an offline speech-to-text install can
// run: the platform has an engine the install can fetch, or the owner already
// put one there that works, and then only the model is missing.
func OfflineSTTInstallable(goos, goarch string, engine OfflineEngine) bool {
	return OfflineSTTSupported(goos, goarch) || engine.Usable()
}

// SpeechSource is the engine a speech role runs: the assigned cloud model,
// the installed offline engine, or nothing.
type SpeechSource int

const (
	SpeechSourceUnset SpeechSource = iota
	SpeechSourceCloud
	SpeechSourceOffline
)

// ResolveSpeechSource is the one rule every speech path follows, for both
// transcription and speech: the cloud model when the role assigns one, else
// the offline engine when it and the selected offline model or voice are
// ready, else unset. A cloud call that fails never falls back to offline.
func ResolveSpeechSource(cloudAssigned, offlineReady bool) SpeechSource {
	switch {
	case cloudAssigned:
		return SpeechSourceCloud
	case offlineReady:
		return SpeechSourceOffline
	}
	return SpeechSourceUnset
}

// OfflineTranscriptionRequest asks the local engine for the words in
// Audio. Language is an ISO-639-1 hint; "" or "auto" detects. Model is a
// catalog id; "" means the configured selection.
type OfflineTranscriptionRequest struct {
	Audio    Media
	Language string
	Model    string
}

// OfflineTranscriber reads audio with a locally installed speech engine.
// Nothing leaves the machine, so it needs no role assignment and no send
// consent — ResolveSpeechSource picks it when the role assigns no cloud
// model and the engine is ready.
type OfflineTranscriber interface {
	Transcribe(ctx context.Context, req OfflineTranscriptionRequest) (string, error)
	// Identity names the reader for transcript cache keys — the engine,
	// model, and language hint that produced the words — or "" when the
	// engine cannot serve right now.
	Identity() string
	// Available reports whether a call would run now: the engine starts and
	// the selected model is installed. reason is set only when an engine is
	// there and cannot run, so the caller can say that instead of "nothing
	// is set". A pass is remembered, so asking per call costs no process.
	Available() (ok bool, reason string)
}

// OfflineSynthesisRequest is one offline speech job: the text to read, the
// installed voice ID to read it with, and the WAV file to write.
type OfflineSynthesisRequest struct {
	Text       string
	VoiceID    string
	OutputPath string
}

// OfflineSynthesizer reads text aloud with the installed piper voice.
type OfflineSynthesizer interface {
	Synthesize(ctx context.Context, req OfflineSynthesisRequest) error
}

// OfflineInstaller is the storage side of one offline speech kind: it
// reports what is on disk and performs installs and removals. The
// application owns the catalog choice, the single-flight lock, and the
// progress events; the installer owns paths, downloads, and verification.
type OfflineInstaller interface {
	// EngineInstalled reports whether the managed engine copy is present
	// in the install location — PATH and WHISPER_BIN do not count.
	EngineInstalled() bool
	// Engine is the engine a call would run right now — WHISPER_BIN, the
	// managed copy, or PATH, in that order — and whether it starts.
	Engine() OfflineEngine
	// ModelInstalled reports whether the catalog model's file is on disk.
	ModelInstalled(id string) bool
	// Install downloads the engine when none that starts is there, then
	// model, verifying size and SHA-256 before each file is renamed into
	// place. report may be nil.
	Install(ctx context.Context, model OfflineSpeechModel, report func(OfflineInstallProgress)) error
	// Remove deletes the managed engine and every installed model of the
	// kind. Overrides outside the data directory are left alone.
	Remove(ctx context.Context) error

	// PiperInstalled reports whether the managed piper venv's executable
	// is present in the install location.
	PiperInstalled() bool
	// PiperEngine is the managed piper and whether it starts.
	PiperEngine() OfflineEngine
	// VoiceInstalled reports whether the voice's onnx and config are on
	// disk in the managed location.
	VoiceInstalled(voice OfflineVoice) bool
	// InstallVoice downloads the piper engine when needed, then the
	// voice's files, verifying size and SHA-256 before each lands, and
	// proves the engine speaks. report may be nil.
	InstallVoice(ctx context.Context, voice OfflineVoice, report func(OfflineInstallProgress)) error
	// RemoveVoice deletes the whole TTS state: the piper venv and every
	// catalog voice's files.
	RemoveVoice(voice OfflineVoice) error
	// DetectPython reports the first interpreter version the discovery
	// order finds — supported or not — so status can show what the host
	// offers; found is false when no candidate answers --version with a
	// parseable version.
	DetectPython(ctx context.Context) (version string, found bool)
}
