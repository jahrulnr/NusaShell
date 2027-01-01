package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// isolatePath keeps lookup from finding a real whisper-cli on the
// developer's login PATH — the managed copy under test must be the only
// engine. The fixture deliberately uses the process PATH; production's
// login-PATH lookup is covered by TestEngineFindsALoginOnlyEngine.
func isolatePath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("WHISPER_BIN", "")
	old := lookPath
	lookPath = exec.LookPath
	t.Cleanup(func() { lookPath = old })
}

// testModel is a tiny catalog-shaped entry; the fake server serves exactly
// these bytes so size and SHA-256 verification pass.
func testModel(payload []byte) dservice.OfflineSpeechModel {
	sum := sha256Of(payload)
	return dservice.OfflineSpeechModel{
		ID: "ggml-test", Label: "test", SizeBytes: int64(len(payload)),
		SHA256: sum, File: "ggml-test.bin",
	}
}

func sha256Of(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// engineAssetName is the release archive name this platform's catalog
// entry points at.
func engineAssetName(t *testing.T) (name, kind string) {
	t.Helper()
	a, ok := dservice.OfflineSTTEngineAsset(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("platform has no pinned whisper.cpp asset")
	}
	return a.Name, a.Kind
}

// fakeRelease serves one tar.gz holding whisper-cli at a nested path, the
// layout the real b4938 archives use.
func fakeRelease(t *testing.T, mux *http.ServeMux) {
	fakeReleaseWith(t, mux, "#!/bin/sh\necho fake whisper\n")
}

// fakeReleaseWith is fakeRelease holding body as its whisper-cli.
func fakeReleaseWith(t *testing.T, mux *http.ServeMux, script string) {
	t.Helper()
	name, kind := engineAssetName(t)
	if kind != "tar.gz" {
		t.Skip("test builds a tar.gz; this platform ships a zip")
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte(script)
	if err := tw.WriteHeader(&tar.Header{Name: "whisper.cpp-" + whisperReleaseTag + "/" + engineExecutableName(), Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	mux.HandleFunc("/"+whisperReleaseTag+"/"+name, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
		w.Write(archive)
	})
}

func newFakeServers(t *testing.T, modelPayload []byte) (*Installer, func()) {
	t.Helper()
	mux := http.NewServeMux()
	fakeRelease(t, mux)
	mux.HandleFunc("/ggml-test.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(modelPayload)))
		w.Write(modelPayload)
	})
	srv := httptest.NewServer(mux)
	in := New(t.TempDir(), srv.URL, srv.URL)
	return in, srv.Close
}

func TestEngineFindsALoginOnlyEngine(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "whisper-cli"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("WHISPER_BIN", "")
	if engine := New(t.TempDir(), "", "").Engine(); !engine.Usable() || engine.Path != filepath.Join(bin, "whisper-cli") {
		t.Fatalf("login-only whisper-cli = %+v", engine)
	}
}

func TestInstallSuccess(t *testing.T) {
	isolatePath(t)
	payload := bytes.Repeat([]byte("model-bytes"), 100)
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()

	var phases []string
	err := in.Install(context.Background(), testModel(payload), func(p dservice.OfflineInstallProgress) {
		phases = append(phases, p.Phase)
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !in.EngineInstalled() {
		t.Fatal("engine not installed")
	}
	if !in.ModelInstalled("ggml-test") {
		t.Fatal("model not installed")
	}
	want := []string{dservice.OfflinePhaseEngine, dservice.OfflinePhaseModel, dservice.OfflinePhaseVerify}
	if strings.Join(phases, ",") != strings.Join(want, ",") {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	// The staged engine must be a real file in the managed layout.
	bin := filepath.Join(in.engineDir(), engineExecutableName())
	if fi, err := os.Stat(bin); err != nil || fi.IsDir() {
		t.Fatalf("engine binary missing: %v", err)
	}
}

func TestInstallModelSizeMismatch(t *testing.T) {
	isolatePath(t)
	payload := []byte("short")
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()
	m := testModel(payload)
	m.SizeBytes = int64(len(payload)) + 1

	err := in.Install(context.Background(), m, nil)
	if err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("err = %v, want size mismatch", err)
	}
	if _, err := os.Stat(in.modelPath(m.ID)); !os.IsNotExist(err) {
		t.Fatal("partial model left behind")
	}
	if _, err := os.Stat(in.modelPath(m.ID) + ".download"); !os.IsNotExist(err) {
		t.Fatal(".download temp left behind")
	}
}

func TestInstallModelSHA256Mismatch(t *testing.T) {
	isolatePath(t)
	payload := []byte("model-bytes")
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()
	m := testModel(payload)
	m.SHA256 = strings.Repeat("0", 64)

	err := in.Install(context.Background(), m, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("err = %v, want sha256 mismatch", err)
	}
	if _, err := os.Stat(in.modelPath(m.ID)); !os.IsNotExist(err) {
		t.Fatal("partial model left behind")
	}
}

func TestInstallCancelLeavesNoFile(t *testing.T) {
	isolatePath(t)
	// A slow model endpoint makes the cancel land mid-download.
	mux := http.NewServeMux()
	fakeRelease(t, mux)
	mux.HandleFunc("/ggml-test.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		for range 50 {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			w.Write(bytes.Repeat([]byte("x"), 20000))
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	in := New(t.TempDir(), srv.URL, srv.URL)
	payload := bytes.Repeat([]byte("y"), 1000)
	m := testModel(payload)
	m.File = "ggml-test.bin"

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- in.Install(ctx, m, nil) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled install reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("install did not stop after cancel")
	}
	if _, err := os.Stat(in.modelPath(m.ID)); !os.IsNotExist(err) {
		t.Fatal("partial model left behind after cancel")
	}
	if _, err := os.Stat(in.modelPath(m.ID) + ".download"); !os.IsNotExist(err) {
		t.Fatal(".download temp left behind after cancel")
	}
}

func TestInstallMissingEngineAssetFails(t *testing.T) {
	isolatePath(t)
	mux := http.NewServeMux()
	// No engine route registered — the pinned asset 404s.
	payload := []byte("model")
	mux.HandleFunc("/ggml-test.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	in := New(t.TempDir(), srv.URL, srv.URL)

	err := in.Install(context.Background(), testModel(payload), nil)
	if err == nil || !strings.Contains(err.Error(), "engine download") {
		t.Fatalf("err = %v, want engine download failure", err)
	}
	if in.EngineInstalled() {
		t.Fatal("engine installed despite missing asset")
	}
}

func TestInstallSkipsEngineWhenOneResolves(t *testing.T) {
	isolatePath(t)
	// A whisper-cli on the (isolated) PATH: the engine phase must be
	// skipped entirely — no release fetch happens.
	binDir := t.TempDir()
	bin := filepath.Join(binDir, "whisper-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	var engineFetched bool
	mux := http.NewServeMux()
	name, _ := engineAssetName(t)
	mux.HandleFunc("/"+whisperReleaseTag+"/"+name, func(w http.ResponseWriter, r *http.Request) {
		engineFetched = true
		w.WriteHeader(500)
	})
	payload := []byte("model-bytes")
	mux.HandleFunc("/ggml-test.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	in := New(t.TempDir(), srv.URL, srv.URL)

	var phases []string
	err := in.Install(context.Background(), testModel(payload), func(p dservice.OfflineInstallProgress) {
		phases = append(phases, p.Phase)
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if engineFetched {
		t.Fatal("engine archive fetched although whisper-cli was on PATH")
	}
	if !in.ModelInstalled("ggml-test") {
		t.Fatal("model not installed")
	}
	for _, p := range phases {
		if p == dservice.OfflinePhaseEngine {
			t.Fatal("engine phase reported although engine was skipped")
		}
	}
}

func TestRemove(t *testing.T) {
	isolatePath(t)
	payload := []byte("model-bytes")
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()
	if err := in.Install(context.Background(), testModel(payload), nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := in.Remove(context.Background()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if in.EngineInstalled() || in.ModelInstalled("ggml-test") {
		t.Fatal("files remain after Remove")
	}
}

func TestIncompleteModelRefused(t *testing.T) {
	isolatePath(t)
	in := New(t.TempDir(), "", "")
	if err := in.Install(context.Background(), dservice.OfflineSpeechModel{ID: "nope"}, nil); err == nil {
		t.Fatal("incomplete model entry installed")
	}
}

// pathEngine puts a fake whisper-cli on an isolated PATH and returns its
// path, so tests can tell managed files from outside ones.
func pathEngine(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	bin := filepath.Join(binDir, "whisper-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("WHISPER_BIN", bin)
	return bin
}

func TestEngineInstalledIsManagedOnly(t *testing.T) {
	bin := pathEngine(t)
	in := New(t.TempDir(), "", "")

	if in.EngineInstalled() {
		t.Fatal("PATH/WHISPER_BIN engine reported as installed")
	}
	if !in.Engine().Usable() {
		t.Fatal("PATH/WHISPER_BIN engine must still resolve for a call")
	}
	_ = bin
}

func TestRemoveLeavesOutsideEngine(t *testing.T) {
	bin := pathEngine(t)
	payload := []byte("model-bytes")
	mux := http.NewServeMux()
	mux.HandleFunc("/ggml-test.bin", func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	in := New(t.TempDir(), srv.URL, srv.URL)

	// The PATH engine makes the install skip the engine phase; only the
	// model lands in the managed location.
	if err := in.Install(context.Background(), testModel(payload), nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if in.EngineInstalled() {
		t.Fatal("managed engine reported installed although only PATH has one")
	}
	if err := in.Remove(context.Background()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if in.ModelInstalled("ggml-test") {
		t.Fatal("managed model remains after Remove")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("Remove touched the PATH binary: %v", err)
	}
	if !in.Engine().Usable() {
		t.Fatal("engine must still resolve after Remove")
	}
}

// needsGomp is a whisper-cli on a host without the OpenMP runtime.
const needsGomp = "#!/bin/sh\necho 'whisper-cli: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory' >&2\nexit 127\n"

// An engine this host cannot run is never published, and the model is not
// downloaded for it. The next install starts clean and succeeds once the
// cause is gone.
func TestInstallRefusesAnEngineThatCannotStart(t *testing.T) {
	isolatePath(t)
	payload := []byte("model-bytes")
	script, modelFetched := needsGomp, false
	// The archive is rebuilt per request, so the retry can serve a good one.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ggml-test.bin" {
			modelFetched = true
			_, _ = w.Write(payload)
			return
		}
		mux := http.NewServeMux()
		fakeReleaseWith(t, mux, script)
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()
	engineAssetName(t)
	in := New(t.TempDir(), srv.URL, srv.URL)

	err := in.Install(t.Context(), testModel(payload), nil)
	if err == nil || !strings.Contains(err.Error(), "cannot start on this system: missing system libraries: libgomp.so.1") {
		t.Fatalf("err = %v", err)
	}
	if in.EngineInstalled() || in.Engine().Path != "" || modelFetched {
		t.Fatalf("a broken engine was kept: installed %v, engine %+v, model fetched %v", in.EngineInstalled(), in.Engine(), modelFetched)
	}
	if left, _ := filepath.Glob(filepath.Join(in.dataDir, "whisper", ".engine-*")); len(left) != 0 {
		t.Fatalf("stage left behind: %v", left)
	}
	script = "#!/bin/sh\nexit 0\n"
	if err := in.Install(t.Context(), testModel(payload), nil); err != nil || !in.Engine().Usable() {
		t.Fatalf("retry: %v, engine %+v", err, in.Engine())
	}
}

// A managed engine that stopped starting is reported, and Install replaces it
// although its file is there.
func TestInstallReplacesABrokenManagedEngine(t *testing.T) {
	isolatePath(t)
	payload := []byte("model-bytes")
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()
	if err := in.Install(t.Context(), testModel(payload), nil); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(in.engineDir(), engineExecutableName())
	if err := os.WriteFile(bin, []byte(needsGomp), 0o755); err != nil {
		t.Fatal(err)
	}
	// The model is still good, so the repair must not fetch it again.
	in.modelsBase = "http://127.0.0.1:1"
	if engine := in.Engine(); engine.Usable() || engine.Path != bin || !in.EngineInstalled() {
		t.Fatalf("damaged engine = %+v, installed %v", engine, in.EngineInstalled())
	}
	if err := in.Install(t.Context(), testModel(payload), nil); err != nil {
		t.Fatal(err)
	}
	if engine := in.Engine(); !engine.Usable() {
		t.Fatalf("after the repair = %+v", engine)
	}
}

// WHISPER_BIN outranks the managed copy, so a managed download cannot repair
// it: the install says so before it fetches anything.
func TestInstallNamesABrokenOverride(t *testing.T) {
	isolatePath(t)
	payload := []byte("model-bytes")
	in, closeFn := newFakeServers(t, payload)
	defer closeFn()
	bin := filepath.Join(t.TempDir(), "my-whisper")
	if err := os.WriteFile(bin, []byte(needsGomp), 0o755); err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]string{
		bin:             "WHISPER_BIN names " + bin + ", which cannot start: missing system libraries: libgomp.so.1",
		bin + "-absent": "WHISPER_BIN names " + bin + "-absent, which was not found",
	} {
		t.Setenv("WHISPER_BIN", value)
		if err := in.Install(t.Context(), testModel(payload), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if in.EngineInstalled() {
			t.Fatal("an engine nothing would run was installed")
		}
	}
}
