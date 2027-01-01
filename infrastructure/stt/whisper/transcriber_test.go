package whisper

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestTranscriberProbesFillRequest(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "teks")
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("WFAKE_ARGS", argsFile)

	dataDir := t.TempDir()
	models := filepath.Join(dataDir, "models", "stt")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(models, "ggml-small.bin"), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Managed engine layout the Transcriber derives from dataDir.
	engDir := filepath.Join(dataDir, "whisper", "linux-amd64")
	if err := os.MkdirAll(engDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(engDir, "whisper-cli"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = bin // the managed copy wins over PATH anyway; keep a real script? no —
	// the managed file is not executable script content; lookPath only stats.
	// Transcribe would fail on it, so point WHISPER_BIN at the fake instead.
	t.Setenv("WHISPER_BIN", bin)

	tr := NewTranscriber(dataDir,
		func() string { return "ggml-small" },
		func() string { return "id" })

	if ok, reason := tr.Available(); !ok {
		t.Fatalf("not available with engine + model on disk: %q", reason)
	}
	if id := tr.Identity(); id != "offline/whisper/ggml-small/id" {
		t.Fatalf("Identity = %q", id)
	}
	text, err := tr.Transcribe(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{Data: wavFixture(t)},
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "teks" {
		t.Fatalf("text = %q", text)
	}
	raw, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(raw), "-l id") || !strings.Contains(string(raw), "--prompt NusaShell") {
		t.Fatalf("args = %q", raw)
	}
}

func TestTranscriberIdentityAutoLanguage(t *testing.T) {
	tr := NewTranscriber(t.TempDir(), func() string { return "ggml-tiny" }, func() string { return "auto" })
	if id := tr.Identity(); id != "offline/whisper/ggml-tiny" {
		t.Fatalf("Identity = %q", id)
	}
	tr2 := NewTranscriber(t.TempDir(), func() string { return "" }, nil)
	if id := tr2.Identity(); id != "" {
		t.Fatalf("Identity with no model = %q, want empty", id)
	}
}
