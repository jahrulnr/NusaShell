package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// voiceFiles lays down the catalog voice's onnx pair under dir.
func voiceFiles(t *testing.T, dir, id string) {
	t.Helper()
	models := ttsModelsDir(dir)
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".onnx", ".onnx.json"} {
		if err := os.WriteFile(filepath.Join(models, id+suffix), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeRun is the injected command runner: it records argv and stdin and
// runs write, which may leave bytes at the -f output path.
type fakeRun struct {
	argv  []string
	stdin string
	err   error
	write []byte
}

func (f *fakeRun) run(_ context.Context, argv []string, stdin string) (string, error) {
	f.argv, f.stdin = argv, stdin
	if f.err != nil {
		return "", f.err
	}
	if f.write != nil {
		out := argv[len(argv)-1]
		if err := os.WriteFile(out, f.write, 0o644); err != nil {
			return "", err
		}
	}
	return "", nil
}

func TestTTSSynthesizerSynthesize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("piper argv layout is POSIX-shaped here")
	}
	dir := t.TempDir()
	voice := dservice.OfflineTTSVoices()[0]
	voiceFiles(t, dir, voice.ID)
	out := filepath.Join(t.TempDir(), "out.wav")

	run := &fakeRun{write: []byte("RIFFfake-wav")}
	s := NewTTSSynthesizer(dir)
	s.run = run.run
	if err := s.Synthesize(context.Background(), dservice.OfflineSynthesisRequest{
		Text: "halo", VoiceID: voice.ID, OutputPath: out,
	}); err != nil {
		t.Fatal(err)
	}
	models := ttsModelsDir(dir)
	want := []string{
		piperExecutable(piperVenvDir(dir)),
		"-m", filepath.Join(models, voice.ID+".onnx"),
		"-c", filepath.Join(models, voice.ID+".onnx.json"),
		"-f", out,
	}
	if len(run.argv) != len(want) {
		t.Fatalf("argv = %v, want %v", run.argv, want)
	}
	for i := range want {
		if run.argv[i] != want[i] {
			t.Fatalf("argv = %v, want %v", run.argv, want)
		}
	}
	if run.stdin != "halo" {
		t.Fatalf("stdin = %q, want the request text", run.stdin)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "RIFFfake-wav" {
		t.Fatalf("output = %q, %v", b, err)
	}
}

func TestTTSSynthesizerSynthesizeFailures(t *testing.T) {
	dir := t.TempDir()
	voice := dservice.OfflineTTSVoices()[0]
	out := filepath.Join(t.TempDir(), "out.wav")
	req := dservice.OfflineSynthesisRequest{Text: "x", VoiceID: voice.ID, OutputPath: out}

	t.Run("unknown voice", func(t *testing.T) {
		s := NewTTSSynthesizer(dir)
		err := s.Synthesize(context.Background(), dservice.OfflineSynthesisRequest{
			Text: "x", VoiceID: "nope", OutputPath: out,
		})
		if err == nil || err.Error() != "unknown voice" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("voice not installed", func(t *testing.T) {
		s := NewTTSSynthesizer(dir)
		err := s.Synthesize(context.Background(), req)
		if err == nil || err.Error() != "voice not installed" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("non-zero exit", func(t *testing.T) {
		voiceFiles(t, dir, voice.ID)
		run := &fakeRun{err: errors.New("piper exited 1")}
		s := NewTTSSynthesizer(dir)
		s.run = run.run
		err := s.Synthesize(context.Background(), req)
		if err == nil || !errors.Is(err, run.err) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("output is not a WAV", func(t *testing.T) {
		run := &fakeRun{write: []byte("NOPE")}
		s := NewTTSSynthesizer(dir)
		s.run = run.run
		err := s.Synthesize(context.Background(), req)
		if err == nil || err.Error() != "offline voice: output is not a WAV file" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no output file", func(t *testing.T) {
		s := NewTTSSynthesizer(dir)
		s.run = (&fakeRun{}).run
		err := s.Synthesize(context.Background(), req)
		if err == nil {
			t.Fatal("expected an error for a missing output")
		}
	})
}

func TestTTSSynthesizerAvailable(t *testing.T) {
	dir := t.TempDir()
	voice := dservice.OfflineTTSVoices()[0]
	s := NewTTSSynthesizer(dir)
	if s.Available() {
		t.Fatal("available with nothing installed")
	}
	voiceFiles(t, dir, voice.ID)
	if s.Available() {
		t.Fatal("available with voices but no engine")
	}
	exe := piperExecutable(piperVenvDir(dir))
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !s.Available() {
		t.Fatal("engine and voice on disk but not available")
	}
}
