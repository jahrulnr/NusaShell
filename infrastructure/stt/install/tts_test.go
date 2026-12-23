package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// ttsVoice builds a catalog-shaped voice whose pins match the payload
// bytes the fake server will serve.
func ttsVoice(onnx, cfg []byte) dservice.OfflineVoice {
	return dservice.OfflineVoice{
		ID: "test-voice", Label: "test voice", Language: "tst",
		SizeBytes: int64(len(onnx)), SHA256: sha256Of(onnx),
		ConfigSizeBytes: int64(len(cfg)), ConfigSHA256: sha256Of(cfg),
	}
}

// fakeTTSRun answers the install's process calls without running anything:
// --version reports a supported Python, venv and pip are no-ops (pip also
// plants a fake piper executable so PiperInstalled can see it), and the
// verify call writes RIFF bytes to its -f path. calls records argv.
func fakeTTSRun(calls *[][]string) func(ctx context.Context, argv []string, stdinText string) (string, error) {
	return func(_ context.Context, argv []string, stdinText string) (string, error) {
		*calls = append(*calls, argv)
		joined := strings.Join(argv, " ")
		switch {
		case argv[len(argv)-1] == "--version":
			return "Python 3.12.4\n", nil
		case hasArg(argv, "-m") && hasArg(argv, "pip"):
			// Plant the managed executable the verify step would use.
			venvPy := argv[0]
			binDir := filepath.Join(filepath.Dir(filepath.Dir(venvPy)), "bin")
			if runtime.GOOS == "windows" {
				binDir = filepath.Join(filepath.Dir(filepath.Dir(venvPy)), "Scripts")
			}
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				return "", err
			}
			name := "piper"
			if runtime.GOOS == "windows" {
				name = "piper.exe"
			}
			if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				return "", err
			}
			return "", nil
		case hasArg(argv, "-m") && hasArg(argv, "venv"):
			return "", nil
		case isPiperExe(argv[0]):
			wav := argv[len(argv)-1]
			if err := os.WriteFile(wav, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o644); err != nil {
				return "", err
			}
			return "", nil
		}
		return "", fmt.Errorf("unexpected command: %s", joined)
	}
}

func hasArg(argv []string, want string) bool {
	return slices.Contains(argv, want)
}

func isPiperExe(path string) bool {
	base := filepath.Base(path)
	return base == "piper" || base == "piper.exe"
}

// newFakeTTSInstaller serves the PyPI JSON, the wheel, and the voice
// files from one httptest server, and wires the installer seams to it.
// wheelSHA overrides the pin's hash so tests can force a mismatch.
func newFakeTTSInstaller(t *testing.T, wheelBytes, onnx, cfg []byte, wheelSHA string) (*Installer, dservice.OfflineVoice, *[][]string) {
	t.Helper()
	voice := ttsVoice(onnx, cfg)
	pin := dservice.OfflinePiperWheel{
		Platform: "test", File: "piper_tts-test.whl",
		SizeBytes: int64(len(wheelBytes)), SHA256: wheelSHA,
	}
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/piper-tts/"+dservice.PiperVersion+"/json", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"urls": []map[string]string{
				{"filename": pin.File, "url": srv.URL + "/wheel.bin"},
				{"filename": "piper_tts-other.whl", "url": srv.URL + "/other.bin"},
			},
		})
	})
	mux.HandleFunc("/wheel.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(wheelBytes)))
		_, _ = w.Write(wheelBytes)
	})
	mux.HandleFunc("/"+voice.ID+".onnx", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(onnx)))
		_, _ = w.Write(onnx)
	})
	mux.HandleFunc("/"+voice.ID+".onnx.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(cfg)))
		_, _ = w.Write(cfg)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	calls := &[][]string{}
	in := New(t.TempDir(), "", "")
	in.pypiBase = srv.URL
	in.voicesBase = srv.URL
	in.piperWheelFor = func(goos, goarch string) (dservice.OfflinePiperWheel, bool) { return pin, true }
	in.run = fakeTTSRun(calls)
	return in, voice, calls
}

func TestInstallVoiceSuccess(t *testing.T) {
	onnx := []byte("fake-onnx-model-bytes")
	cfg := []byte(`{"piper_version":"1.9.1"}`)
	wheel := []byte("fake-wheel-bytes")
	in, voice, calls := newFakeTTSInstaller(t, wheel, onnx, cfg, sha256Of(wheel))

	var phases []string
	err := in.InstallVoice(context.Background(), voice, func(p dservice.OfflineInstallProgress) {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	})
	if err != nil {
		t.Fatalf("InstallVoice: %v", err)
	}
	if !in.PiperInstalled() {
		t.Fatal("piper executable not planted by fake pip")
	}
	if !in.VoiceInstalled(voice) {
		t.Fatal("voice files not installed")
	}
	want := []string{dservice.OfflinePhaseEngine, dservice.OfflinePhaseModel, dservice.OfflinePhaseVerify, dservice.OfflinePhaseDone}
	if strings.Join(phases, ",") != strings.Join(want, ",") {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	// pip validates the wheel's basename as a wheel filename, so the
	// download must reach it under the pinned name, not a temp name.
	var wheelPath string
	for _, argv := range *calls {
		if hasArg(argv, "--no-deps") {
			wheelPath = argv[len(argv)-1]
		}
	}
	if wheelPath == "" {
		t.Fatal("no pip install --no-deps call recorded")
	}
	if got, want := filepath.Base(wheelPath), "piper_tts-test.whl"; got != want {
		t.Fatalf("wheel path base = %q, want %q", got, want)
	}
	// The verify WAV temp must be gone.
	entries, err := os.ReadDir(in.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "piper-verify-") {
			t.Fatalf("verify temp left behind: %s", e.Name())
		}
	}
}

func TestInstallVoiceWheelSHA256Mismatch(t *testing.T) {
	onnx := []byte("fake-onnx-model-bytes")
	cfg := []byte("{}")
	wheel := []byte("fake-wheel-bytes")
	in, voice, _ := newFakeTTSInstaller(t, wheel, onnx, cfg, strings.Repeat("0", 64))

	err := in.InstallVoice(context.Background(), voice, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("err = %v, want sha256 mismatch", err)
	}
	if in.PiperInstalled() || in.VoiceInstalled(voice) {
		t.Fatal("state installed despite wheel verification failure")
	}
	if _, err := os.Stat(ttsModelsDir(in.dataDir)); !os.IsNotExist(err) {
		t.Fatal("voice files landed despite wheel failure")
	}
	// The wheel temp must be cleaned up.
	matches, _ := filepath.Glob(filepath.Join(in.dataDir, "piper-wheel-*"))
	if len(matches) != 0 {
		t.Fatalf("wheel temp left behind: %v", matches)
	}
}

func TestInstallVoicePlatformUnsupported(t *testing.T) {
	in := New(t.TempDir(), "", "")
	in.piperWheelFor = func(goos, goarch string) (dservice.OfflinePiperWheel, bool) {
		return dservice.OfflinePiperWheel{}, false
	}
	voice := ttsVoice([]byte("a"), []byte("b"))
	err := in.InstallVoice(context.Background(), voice, nil)
	if !errors.Is(err, ErrTTSPlatformUnsupported) {
		t.Fatalf("err = %v, want ErrTTSPlatformUnsupported", err)
	}
}

func TestInstallVoiceSingleFlight(t *testing.T) {
	onnx := []byte("fake-onnx-model-bytes")
	cfg := []byte("{}")
	wheel := []byte("fake-wheel-bytes")
	in, voice, _ := newFakeTTSInstaller(t, wheel, onnx, cfg, sha256Of(wheel))

	// Park the first install inside the venv step until released.
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	base := in.run
	in.run = func(ctx context.Context, argv []string, stdinText string) (string, error) {
		if hasArg(argv, "-m") && hasArg(argv, "venv") {
			once.Do(func() { close(entered) })
			<-release
		}
		return base(ctx, argv, stdinText)
	}

	done := make(chan error, 1)
	go func() { done <- in.InstallVoice(context.Background(), voice, nil) }()
	<-entered

	err := in.InstallVoice(context.Background(), voice, nil)
	if !errors.Is(err, ErrTTSInstallRunning) {
		t.Fatalf("second install err = %v, want ErrTTSInstallRunning", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first install: %v", err)
	}
}

func TestFindPythonDiscovery(t *testing.T) {
	ctx := context.Background()

	t.Run("no candidate found", func(t *testing.T) {
		in := New(t.TempDir(), "", "")
		in.run = func(_ context.Context, argv []string, _ string) (string, error) {
			return "", errors.New("executable file not found")
		}
		_, err := in.findPython(ctx)
		want := "Offline voice needs Python 3.11 to 3.13, which was not found. Install one and try again."
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("skips out-of-range for in-range", func(t *testing.T) {
		in := New(t.TempDir(), "", "")
		in.run = func(_ context.Context, argv []string, _ string) (string, error) {
			switch argv[0] {
			case "python3":
				return "Python 3.10.9\n", nil
			case "python":
				return "Python 3.12.4\n", nil
			}
			return "", errors.New("unexpected")
		}
		argv, err := in.findPython(ctx)
		if err != nil {
			t.Fatalf("findPython: %v", err)
		}
		if len(argv) != 1 || argv[0] != "python" {
			t.Fatalf("chose %v, want [python]", argv)
		}
	})

	t.Run("first candidate in range wins", func(t *testing.T) {
		in := New(t.TempDir(), "", "")
		in.run = func(_ context.Context, argv []string, _ string) (string, error) {
			if argv[0] == "python3" {
				return "Python 3.11.2\n", nil
			}
			return "", errors.New("unexpected")
		}
		argv, err := in.findPython(ctx)
		if err != nil {
			t.Fatalf("findPython: %v", err)
		}
		if len(argv) != 1 || argv[0] != "python3" {
			t.Fatalf("chose %v, want [python3]", argv)
		}
	})

	t.Run("found but out of range", func(t *testing.T) {
		in := New(t.TempDir(), "", "")
		in.run = func(_ context.Context, argv []string, _ string) (string, error) {
			if argv[0] == "python3" {
				return "Python 3.14.0\n", nil
			}
			return "", errors.New("executable file not found")
		}
		_, err := in.findPython(ctx)
		want := "Offline voice needs Python 3.11 to 3.13. Found Python 3.14.0. Install a supported version and try again."
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("unparseable output is not a candidate", func(t *testing.T) {
		in := New(t.TempDir(), "", "")
		in.run = func(_ context.Context, argv []string, _ string) (string, error) {
			if argv[0] == "python" {
				return "Python 3.13.1\n", nil
			}
			return "garbage, not a version\n", nil
		}
		argv, err := in.findPython(ctx)
		if err != nil {
			t.Fatalf("findPython: %v", err)
		}
		if len(argv) != 1 || argv[0] != "python" {
			t.Fatalf("chose %v, want [python]", argv)
		}
	})
}

func TestVoiceInstalledAndRemoveVoice(t *testing.T) {
	in := New(t.TempDir(), "", "")
	voice := ttsVoice([]byte("onnx"), []byte("cfg"))
	if in.VoiceInstalled(voice) || in.PiperInstalled() {
		t.Fatal("empty data dir reports installed state")
	}

	dir := ttsModelsDir(in.dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".onnx", ".onnx.json"} {
		if err := os.WriteFile(filepath.Join(dir, voice.ID+suffix), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	venvBin := filepath.Join(piperVenvDir(in.dataDir), "bin")
	if runtime.GOOS == "windows" {
		venvBin = filepath.Join(piperVenvDir(in.dataDir), "Scripts")
	}
	if err := os.MkdirAll(venvBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venvBin, "piper"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	if !in.VoiceInstalled(voice) {
		t.Fatal("voice files on disk must report installed")
	}
	if !in.PiperInstalled() {
		t.Fatal("venv piper on disk must report installed")
	}
	if err := in.RemoveVoice(voice); err != nil {
		t.Fatalf("RemoveVoice: %v", err)
	}
	if in.VoiceInstalled(voice) || in.PiperInstalled() {
		t.Fatal("state remains after RemoveVoice")
	}
	if _, err := os.Stat(filepath.Join(in.dataDir, "piper")); !os.IsNotExist(err) {
		t.Fatal("<data>/piper remains after RemoveVoice")
	}
}
