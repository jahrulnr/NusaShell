package service

import "testing"

func TestOfflinePiperWheelFor(t *testing.T) {
	cases := []struct {
		goos, goarch, platform string
	}{
		{"linux", "amd64", "linux-amd64"},
		{"linux", "arm64", "linux-arm64"},
		{"darwin", "amd64", "darwin-amd64"},
		{"darwin", "arm64", "darwin-arm64"},
		{"windows", "amd64", "windows-amd64"},
	}
	for _, tc := range cases {
		w, ok := OfflinePiperWheelFor(tc.goos, tc.goarch)
		if !ok {
			t.Fatalf("OfflinePiperWheelFor(%s/%s) not found", tc.goos, tc.goarch)
		}
		if w.Platform != tc.platform || w.File == "" || w.SizeBytes <= 0 || len(w.SHA256) != 64 {
			t.Fatalf("OfflinePiperWheelFor(%s/%s) = %+v", tc.goos, tc.goarch, w)
		}
	}
	for _, pair := range [][2]string{{"linux", "386"}, {"linux", "arm"}, {"linux", "riscv64"}, {"windows", "arm64"}, {"freebsd", "amd64"}} {
		if w, ok := OfflinePiperWheelFor(pair[0], pair[1]); ok {
			t.Fatalf("OfflinePiperWheelFor(%s/%s) = %+v, want unsupported", pair[0], pair[1], w)
		}
	}
}

func TestOfflineTTSVoiceCatalog(t *testing.T) {
	voices := OfflineTTSVoices()
	if len(voices) != 1 {
		t.Fatalf("voice catalog has %d voices, want 1", len(voices))
	}
	v, ok := OfflineTTSVoiceByID("id_ID-news_tts-medium")
	if !ok {
		t.Fatal("catalog voice id_ID-news_tts-medium missing")
	}
	if v.Language != "id_ID" || !v.Default || v.SizeBytes != 63_221_984 || v.ConfigSizeBytes != 6141 {
		t.Fatalf("voice entry incomplete: %+v", v)
	}
	if len(v.SHA256) != 64 || len(v.ConfigSHA256) != 64 {
		t.Fatalf("voice pins are not SHA-256: %+v", v)
	}
	if _, ok := OfflineTTSVoiceByID("en_US-lessac-high"); ok {
		t.Fatal("removed voice must not resolve")
	}
	if _, ok := OfflineTTSVoiceByID(""); ok {
		t.Fatal("empty id must not resolve")
	}
}

func TestPiperPythonSupported(t *testing.T) {
	cases := []struct {
		version string
		want    bool
	}{
		{"3.10.9", false},
		{"3.11.0", true},
		{"3.12.4", true},
		{"3.13.7", true},
		{"3.14.0", false},
		{"2.7.18", false},
		{"", false},
		{"3", false},
		{"3.x", false},
	}
	for _, tc := range cases {
		if got := PiperPythonSupported(tc.version); got != tc.want {
			t.Errorf("PiperPythonSupported(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestOfflineVoiceNeedsConsent(t *testing.T) {
	v, ok := OfflineTTSVoiceByID("id_ID-news_tts-medium")
	if !ok {
		t.Fatal("catalog voice missing")
	}
	if !OfflineVoiceNeedsConsent(v) {
		t.Fatal("licensed voice must need consent")
	}
	if OfflineVoiceNeedsConsent(OfflineVoice{}) {
		t.Fatal("voice without a licence must not need consent")
	}
}
