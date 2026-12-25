package service

import "testing"

func TestOfflineSTTModelCatalog(t *testing.T) {
	if len(OfflineSTTModels) != 6 {
		t.Fatalf("catalog has %d models, want 6", len(OfflineSTTModels))
	}
	def, ok := OfflineSTTModelByID(OfflineSTTDefaultModel)
	if !ok || !def.Default {
		t.Fatalf("default model %q missing or not flagged", OfflineSTTDefaultModel)
	}
	for _, m := range OfflineSTTModels {
		if m.ID == "" || m.File == "" || m.SizeBytes <= 0 || len(m.SHA256) != 64 {
			t.Fatalf("model %q has an incomplete catalog entry: %+v", m.ID, m)
		}
		if got, ok := OfflineSTTModelByID(m.ID); !ok || got != m {
			t.Fatalf("OfflineSTTModelByID(%q) = %+v, %v", m.ID, got, ok)
		}
	}
	if _, ok := OfflineSTTModelByID("ggml-tiny.en"); ok {
		t.Fatal(".en variants must not be in the catalog")
	}
}

func TestOfflineSTTReady(t *testing.T) {
	installed := map[string]bool{"ggml-tiny": true, "ggml-small": true}
	cases := []struct {
		name             string
		engineResolvable bool
		selectedModel    string
		installed        map[string]bool
		want             bool
	}{
		{"engine and selected model", true, "ggml-small", installed, true},
		{"no engine", false, "ggml-small", installed, false},
		{"selected model not installed", true, "ggml-base", installed, false},
		{"empty selection", true, "", installed, false},
		{"nothing installed", false, "ggml-small", nil, false},
	}
	for _, tc := range cases {
		if got := OfflineSTTReady(tc.engineResolvable, tc.selectedModel, tc.installed); got != tc.want {
			t.Errorf("%s: OfflineSTTReady = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestResolveSpeechSource(t *testing.T) {
	cases := []struct {
		name          string
		cloudAssigned bool
		offlineReady  bool
		want          SpeechSource
	}{
		{"cloud assigned and offline ready", true, true, SpeechSourceCloud},
		{"cloud assigned only", true, false, SpeechSourceCloud},
		{"offline ready only", false, true, SpeechSourceOffline},
		{"neither", false, false, SpeechSourceUnset},
	}
	for _, tc := range cases {
		if got := ResolveSpeechSource(tc.cloudAssigned, tc.offlineReady); got != tc.want {
			t.Errorf("%s: ResolveSpeechSource = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestOfflinePlatformSupport(t *testing.T) {
	if !OfflineSTTSupported("linux", "amd64") || !OfflineSTTSupported("windows", "386") {
		t.Fatal("catalog platforms must report supported")
	}
	if OfflineSTTSupported("darwin", "arm64") || OfflineSTTSupported("linux", "riscv64") {
		t.Fatal("platforms without a pinned asset must report unsupported")
	}
	if !OfflineTTSSupported("linux", "amd64") || !OfflineTTSSupported("darwin", "arm64") {
		t.Fatal("piper platforms must report supported")
	}
	if OfflineTTSSupported("linux", "riscv64") {
		t.Fatal("unsupported piper platform reported supported")
	}
}
