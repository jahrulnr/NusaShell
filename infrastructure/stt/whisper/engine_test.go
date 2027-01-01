package whisper

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// quietEnv isolates the engine from the host: no WHISPER_BIN, no managed
// copy under testdata, and a PATH with nothing on it unless the test
// installs a fake. Lookup intentionally uses the process PATH here so a
// tool installed system-wide cannot leak into the fixture; production uses
// the login PATH, covered by TestLocateBinaryFindsALoginOnlyEngine.
func quietEnv(t *testing.T) {
	t.Helper()
	t.Setenv("WHISPER_BIN", "")
	t.Setenv("PATH", t.TempDir())
	old := lookPath
	lookPath = exec.LookPath
	t.Cleanup(func() { lookPath = old })
}

// fakeWhisper writes a whisper-cli stand-in: it records its argv to
// $WFAKE_ARGS and writes a transcript to the -of target. WFAKE_SLEEP
// stalls before answering (timeout tests); WFAKE_EXIT fails the call.
func fakeWhisper(t *testing.T, transcript string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "whisper-cli")
	script := `#!/bin/sh
if [ "$1" = "--help" ]; then exit 0; fi
echo "$@" > "$WFAKE_ARGS"
if [ -n "$WFAKE_SLEEP" ]; then exec /usr/bin/sleep "$WFAKE_SLEEP"; fi
if [ -n "$WFAKE_EXIT" ]; then echo "fake failure" >&2; exit "$WFAKE_EXIT"; fi
out=""
prev=""
for a in "$@"; do
  if [ "$prev" = "-of" ]; then out="$a"; fi
  prev="$a"
done
echo "` + transcript + `" > "$out.txt"
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// wavFixture is a short 16 kHz mono PCM WAV — the in-process decode path.
func wavFixture(t *testing.T) []byte {
	t.Helper()
	samples := make([]int16, sampleRate/10) // 100 ms of silence
	return encodeWav16(samples)
}

// modelDirWith writes one dummy model file and returns the dir.
func modelDirWith(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ggml-test.bin"), []byte("fake model"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLocateBinaryFindsALoginOnlyEngine(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, "whisper-cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("WHISPER_BIN", "")
	old := lookPath
	lookPath = system.LookPath
	t.Cleanup(func() { lookPath = old })
	got, err := New("", "").locateBinary("whisper-cli")
	if err != nil || got != path {
		t.Fatalf("locateBinary() = %q, %v; want %q", got, err, path)
	}
}

func TestTranscribeRunsWhisperCLI(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "halo dunia")
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("WFAKE_ARGS", argsFile)

	e := New(bin, modelDirWith(t))
	text, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio:    dservice.Media{MediaType: "audio/wav", Data: wavFixture(t)},
		Language: "id",
		Model:    "ggml-test",
	})
	if err != nil {
		t.Fatalf("TranscribeOffline: %v", err)
	}
	if text != "halo dunia" {
		t.Fatalf("text = %q", text)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("fake cli did not record args: %v", err)
	}
	args := string(raw)
	for _, want := range []string{"-m ", "-f ", "-nt", "-of ", "-l id", "--prompt NusaShell"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args %q missing %q", args, want)
		}
	}
	// -l must come before --prompt and name the language hint.
	if strings.Index(args, "-l id") > strings.Index(args, "--prompt") {
		t.Fatalf("-l must precede --prompt: %q", args)
	}
}

func TestTranscribeAutoPassesLanguageAuto(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "teks")
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("WFAKE_ARGS", argsFile)

	e := New(bin, modelDirWith(t))
	for _, lang := range []string{"", "auto"} {
		if _, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
			Audio:    dservice.Media{Data: wavFixture(t)},
			Language: lang,
			Model:    "ggml-test",
		}); err != nil {
			t.Fatalf("lang %q: %v", lang, err)
		}
		raw, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatalf("lang %q: read args: %v", lang, err)
		}
		args := string(raw)
		if !strings.Contains(args, "-l auto") {
			t.Fatalf("lang %q must pass -l auto (whisper-cli defaults to en): %q", lang, args)
		}
		if strings.Index(args, "-l auto") > strings.Index(args, "--prompt") {
			t.Fatalf("lang %q: -l must precede --prompt: %q", lang, args)
		}
	}
}

func TestTranscribeMissingFFmpegError(t *testing.T) {
	quietEnv(t) // PATH empty → no ffmpeg
	bin := fakeWhisper(t, "x")
	e := New(bin, modelDirWith(t))
	_, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{MediaType: "audio/mpeg", Data: []byte("not a wav, not decodable")},
		Model: "ggml-test",
	})
	if err == nil || err.Error() != "Offline transcription needs a WAV recording or ffmpeg on PATH." {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeNonWAVViaFFmpeg(t *testing.T) {
	quietEnv(t)
	// A fake ffmpeg that answers s16le silence on stdout.
	ffmpegDir := t.TempDir()
	ffmpeg := filepath.Join(ffmpegDir, "ffmpeg")
	script := "#!/bin/sh\n/usr/bin/dd if=/dev/zero bs=400 count=1 2>/dev/null\n"
	if err := os.WriteFile(ffmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ffmpegDir)
	bin := fakeWhisper(t, "dari ffmpeg")
	e := New(bin, modelDirWith(t))
	text, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{MediaType: "audio/mpeg", Data: []byte("ID3 fake mp3")},
		Model: "ggml-test",
	})
	if err != nil {
		t.Fatalf("TranscribeOffline via ffmpeg: %v", err)
	}
	if text != "dari ffmpeg" {
		t.Fatalf("text = %q", text)
	}
}

func TestTranscribeTimeout(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "terlalu lambat")
	t.Setenv("WFAKE_ARGS", filepath.Join(t.TempDir(), "args"))
	t.Setenv("WFAKE_SLEEP", "5")
	e := New(bin, modelDirWith(t))
	e.setTimeout(100 * time.Millisecond)
	start := time.Now()
	_, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{Data: wavFixture(t)},
		Model: "ggml-test",
	})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestTranscribeMissingEngine(t *testing.T) {
	quietEnv(t)
	e := New("", modelDirWith(t))
	if ok, reason := e.Available("ggml-test"); ok || reason != "" {
		t.Fatalf("no engine anywhere: %v %q", ok, reason)
	}
	_, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{Data: wavFixture(t)},
		Model: "ggml-test",
	})
	if err == nil || !strings.Contains(err.Error(), "engine not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeMissingModel(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "x")
	dir := t.TempDir() // no ggml-*.bin
	e := New(bin, dir)
	if ok, reason := e.Available("ggml-test"); ok || reason != "" {
		t.Fatalf("no model: %v %q", ok, reason)
	}
	_, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{Data: wavFixture(t)},
		Model: "ggml-test",
	})
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeCLIErrorSurfacesStderr(t *testing.T) {
	quietEnv(t)
	bin := fakeWhisper(t, "x")
	t.Setenv("WFAKE_ARGS", filepath.Join(t.TempDir(), "args"))
	t.Setenv("WFAKE_EXIT", "3")
	e := New(bin, modelDirWith(t))
	_, err := e.TranscribeOffline(context.Background(), dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{Data: wavFixture(t)},
		Model: "ggml-test",
	})
	if err == nil || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("err = %v, want stderr text", err)
	}
}

// A file at the engine's path is not an engine. What the host lacks is the
// reason, and a real run that fails for the same cause says so too.
func TestEngineThatCannotStartIsNotAvailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script engines")
	}
	write := func(body string, mode os.FileMode) string {
		bin := filepath.Join(t.TempDir(), "whisper-cli")
		if err := os.WriteFile(bin, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	for name, tc := range map[string]struct{ bin, want string }{
		"missing library":      {write("#!/bin/sh\necho 'whisper-cli: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory' >&2\nexit 127\n", 0o755), "missing system libraries: libgomp.so.1"},
		"macOS library":        {write("#!/bin/sh\nprintf 'dyld[7]: Library not loaded: @rpath/libwhisper.1.dylib\\n  Referenced from: <X> /x/whisper-cli\\n  Reason: tried: no such file\\n' >&2\nkill -ABRT $$\n", 0o755), "a library it needs did not load: @rpath/libwhisper.1.dylib"},
		"not executable":       {write("#!/bin/sh\nexit 0\n", 0o644), "permission denied"},
		"another architecture": {write("\x7fELF not for this machine", 0o755), "exec format error"},
	} {
		t.Run(name, func(t *testing.T) {
			quietEnv(t)
			e := New(tc.bin, modelDirWith(t))
			if got := e.Engine(); got.Usable() || got.Path != tc.bin || got.Reason != tc.want {
				t.Fatalf("engine = %+v, want reason %q", got, tc.want)
			}
			if ok, reason := e.Available("ggml-test"); ok || reason != tc.want {
				t.Fatalf("available = %v %q", ok, reason)
			}
			_, err := e.TranscribeOffline(t.Context(), dservice.OfflineTranscriptionRequest{
				Audio: dservice.Media{Data: wavFixture(t)}, Model: "ggml-test",
			})
			if err == nil || !strings.Contains(err.Error(), "cannot start: "+tc.want) {
				t.Fatalf("transcribe err = %v", err)
			}
		})
	}
}

// Readiness is about the model a call would use, not about any model.
func TestAvailableAsksForTheSelectedModel(t *testing.T) {
	quietEnv(t)
	e := New(fakeWhisper(t, "x"), modelDirWith(t))
	if ok, _ := e.Available("ggml-test"); !ok {
		t.Fatal("engine and selected model are there")
	}
	if ok, _ := e.Available("ggml-other"); ok {
		t.Fatal("the selected model is not installed")
	}
}
