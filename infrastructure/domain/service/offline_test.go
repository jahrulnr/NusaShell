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

// One-click support and a working engine are separate facts: macOS has no
// asset to install, and a manual engine there still takes a model — but only
// one that starts.
func TestOfflineSTTInstallable(t *testing.T) {
	broken := OfflineEngine{Path: "/w", Reason: "a library it needs did not load: @rpath/libwhisper.1.dylib"}
	for _, tc := range []struct {
		goos, goarch string
		engine       OfflineEngine
		want         bool
	}{
		{"linux", "amd64", OfflineEngine{}, true},
		{"windows", "amd64", broken, true},
		{"darwin", "arm64", OfflineEngine{}, false},
		{"darwin", "arm64", broken, false},
		{"darwin", "arm64", OfflineEngine{Path: "/w"}, true},
	} {
		if got := OfflineSTTInstallable(tc.goos, tc.goarch, tc.engine); got != tc.want {
			t.Errorf("%s/%s %+v = %v, want %v", tc.goos, tc.goarch, tc.engine, got, tc.want)
		}
	}
}

func TestOfflineSTTReady(t *testing.T) {
	starts := OfflineEngine{Path: "/w"}
	installed := map[string]bool{"ggml-tiny": true, "ggml-small": true}
	cases := []struct {
		name          string
		engine        OfflineEngine
		selectedModel string
		installed     map[string]bool
		want          bool
	}{
		{"engine and selected model", starts, "ggml-small", installed, true},
		{"no engine", OfflineEngine{}, "ggml-small", installed, false},
		{"engine found but cannot start", OfflineEngine{Path: "/w", Reason: "needs glibc"}, "ggml-small", installed, false},
		{"selected model not installed", starts, "ggml-base", installed, false},
		{"empty selection", starts, "", installed, false},
		{"nothing installed", OfflineEngine{}, "ggml-small", nil, false},
	}
	for _, tc := range cases {
		if got := OfflineSTTReady(tc.engine, tc.selectedModel, tc.installed); got != tc.want {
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
