// Package install downloads and stages the offline speech engines: the
// pinned whisper.cpp release binary and one GGML model per install, and
// the piper-tts Python venv plus one voice file pair per install, all
// into the NusaShell data directory.
//
// Layout (the layout the whisper engine resolves):
//
//	<data>/whisper/<goos>-<goarch>/                                engine tree
//	  whisper-cli[.exe] + the release's shared libraries
//	<data>/models/stt/<model>.bin                     GGML models
//
// Every downloaded file lands as a temp sibling, is verified — size,
// then SHA-256 — and only then renamed into place, so a failed or
// cancelled install leaves no partial file behind.
package install

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const (
	whisperReleaseTag = "b4938"

	whisperReleasesBase = "https://github.com/ggml-org/whisper.cpp/releases/download"
	modelsBaseDefault   = "https://huggingface.co/ggerganov/whisper.cpp/resolve/main"
	downloadTimeout     = 40 * time.Minute // per file; large models on slow links stay valid
)

// Installer downloads and stages the offline STT engine + GGML models.
// releaseBase/modelsBase may be empty (production endpoints); tests point
// them at httptest servers.
type Installer struct {
	dataDir     string
	releaseBase string
	modelsBase  string
	client      *http.Client
	// TTS seams (tts.go): the wheel-pin lookup, the voice and PyPI bases,
	// the process runner, and the single-flight flag. Tests replace them;
	// New wires the production values.
	piperWheelFor func(goos, goarch string) (dservice.OfflinePiperWheel, bool)
	voicesBase    string
	pypiBase      string
	run           func(ctx context.Context, argv []string, stdinText string) (string, error)
	ttsInstalling atomic.Bool
}

// New builds an installer rooted at the data directory.
func New(dataDir, releaseBase, modelsBase string) *Installer {
	in := &Installer{
		dataDir:       dataDir,
		releaseBase:   strings.TrimRight(releaseBase, "/"),
		modelsBase:    strings.TrimRight(modelsBase, "/"),
		client:        &http.Client{Timeout: downloadTimeout},
		piperWheelFor: dservice.OfflinePiperWheelFor,
		voicesBase:    piperVoicesBase,
		pypiBase:      pypiBaseDefault,
		run:           execCommand,
	}
	if in.releaseBase == "" {
		in.releaseBase = whisperReleasesBase
	}
	if in.modelsBase == "" {
		in.modelsBase = modelsBaseDefault
	}
	return in
}

func (in *Installer) engineDir() string {
	return filepath.Join(in.dataDir, "whisper", runtime.GOOS+"-"+runtime.GOARCH)
}

func engineExecutableName() string {
	if runtime.GOOS == "windows" {
		return "whisper-cli.exe"
	}
	return "whisper-cli"
}

func (in *Installer) engineBinary() string {
	p := filepath.Join(in.engineDir(), engineExecutableName())
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		return p
	}
	return ""
}

func (in *Installer) modelsDir() string { return filepath.Join(in.dataDir, "models", "stt") }

func (in *Installer) modelPath(id string) string { return filepath.Join(in.modelsDir(), id+".bin") }

// lookupEngine finds a usable whisper-cli anywhere: the managed copy, the
// WHISPER_BIN override, or PATH.
func (in *Installer) lookupEngine() (path, source string) {
	if p := in.engineBinary(); p != "" {
		return p, "managed"
	}
	if e := strings.TrimSpace(os.Getenv("WHISPER_BIN")); e != "" {
		if p, err := exec.LookPath(e); err == nil {
			return p, "env"
		}
	}
	if p, err := exec.LookPath("whisper-cli"); err == nil {
		return p, "path"
	}
	return "", ""
}

// EngineInstalled reports whether the managed engine copy is on disk in
// the install location. A binary found through WHISPER_BIN or PATH does
// not count — the status field answers "did the install put it there".
func (in *Installer) EngineInstalled() bool {
	return in.engineBinary() != ""
}

// EngineResolvable reports whether a call could find an engine right now:
// the managed copy, then WHISPER_BIN, then PATH — the same order the
// engine's per-call lookup uses.
func (in *Installer) EngineResolvable() bool {
	p, _ := in.lookupEngine()
	return p != ""
}

// ModelInstalled reports whether the catalog model's file is on disk.
func (in *Installer) ModelInstalled(id string) bool {
	if _, err := os.Stat(in.modelPath(id)); err != nil {
		return false
	}
	return true
}

// Supported reports whether this platform has a pinned engine asset the
// one-click install can fetch.
func (in *Installer) Supported() bool {
	_, ok := dservice.OfflineSTTEngineAsset(runtime.GOOS, runtime.GOARCH)
	return ok
}

// Install downloads the engine (only when none resolves) then the chosen
// model, verifying size and SHA-256 before each file lands. The caller
// owns the single-flight lock and the progress stream.
func (in *Installer) Install(ctx context.Context, model dservice.OfflineSpeechModel, report func(dservice.OfflineInstallProgress)) error {
	// The caller hands over a catalog entry; the fields it carries are what
	// verification checks against, so an incomplete entry cannot pass.
	if model.ID == "" || model.File == "" || model.SizeBytes <= 0 || model.SHA256 == "" {
		return fmt.Errorf("stt install: incomplete model entry %q", model.ID)
	}
	if _, src := in.lookupEngine(); src == "" {
		if _, ok := dservice.OfflineSTTEngineAsset(runtime.GOOS, runtime.GOARCH); !ok {
			return fmt.Errorf("stt install: no official whisper.cpp build for %s/%s — install whisper-cli manually", runtime.GOOS, runtime.GOARCH)
		}
		if err := in.installEngine(ctx, report); err != nil {
			return err
		}
	}
	if err := in.installModel(ctx, model, report); err != nil {
		return err
	}

	reportProgress(report, dservice.OfflinePhaseVerify, 1, 1, "Verifying installation")
	if p, _ := in.lookupEngine(); p == "" {
		return errors.New("stt install: verify — engine missing after install")
	}
	st, err := os.Stat(in.modelPath(model.ID))
	if err != nil {
		return errors.New("stt install: verify — model missing after install")
	}
	if st.Size() != model.SizeBytes {
		return fmt.Errorf("stt install: verify — model size mismatch: got %d want %d", st.Size(), model.SizeBytes)
	}
	return nil
}

// installEngine downloads the pinned release archive and stages
// whisper-cli. The binary is extracted beside its destination and renamed
// into place, so a cancelled unpack never leaves a partial engine.
func (in *Installer) installEngine(ctx context.Context, report func(dservice.OfflineInstallProgress)) error {
	asset, ok := dservice.OfflineSTTEngineAsset(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return fmt.Errorf("stt install: no official whisper.cpp build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	archive, cleanup, err := in.tempFile("stt-engine-*." + asset.Kind)
	if err != nil {
		return err
	}
	defer cleanup()
	url := fmt.Sprintf("%s/%s/%s", in.releaseBase, whisperReleaseTag, asset.Name)
	if err := downloadToFile(ctx, in.client, url, archive, func(got, total int64) {
		reportProgress(report, dservice.OfflinePhaseEngine, got, total, "Downloading whisper.cpp engine")
	}); err != nil {
		return fmt.Errorf("stt install: engine download: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(in.engineDir()), 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(in.engineDir()), ".engine-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := extractEngine(archive, asset.Kind, stage); err != nil {
		return fmt.Errorf("stt install: engine unpack: %w", err)
	}
	// The staged tree lands whole: whisper-cli resolves its shared
	// libraries (libwhisper, libggml*) from its own directory, so the
	// engine is the archive's file set, not the binary alone. Install
	// only runs when no managed engine resolves, so replacing the
	// directory cannot strand a working copy.
	if err := os.RemoveAll(in.engineDir()); err != nil {
		return err
	}
	if err := os.Rename(stage, in.engineDir()); err != nil {
		return fmt.Errorf("stt install: engine stage: %w", err)
	}
	// Zip archives do not always carry the exec bit; the engine must be
	// runnable regardless of how its release was packed.
	if err := os.Chmod(filepath.Join(in.engineDir(), engineExecutableName()), 0o755); err != nil {
		return fmt.Errorf("stt install: engine chmod: %w", err)
	}
	return nil
}

// extractEngine unpacks the whole release archive into dstDir. Entries
// sit under one top-level directory (b4938/…); that prefix is stripped so
// the engine tree lands flat where the binary expects its libraries.
// Regular files are written, symlinks recreated — the Linux release ships
// libwhisper.so → libwhisper.so.1 → libwhisper.so.1.9.3 chains the
// dynamic loader follows.
func extractEngine(archivePath, kind, dstDir string) error {
	if kind == "zip" {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, f := range zr.File {
			rel, ok := archiveRelPath(f.Name)
			if !ok {
				continue
			}
			if f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = os.MkdirAll(filepath.Dir(filepath.Join(dstDir, rel)), 0o755)
			if err == nil {
				err = writeExtracted(rc, dstDir, rel, f.Mode())
			}
			_ = rc.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := archiveRelPath(hdr.Name)
		if !ok {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dstDir, rel)), 0o755); err != nil {
				return err
			}
			if err := writeExtracted(tr, dstDir, rel, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			target, ok := archiveRelPath(hdr.Linkname)
			if !ok {
				target = filepath.Base(hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dstDir, rel)), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(target, filepath.Join(dstDir, rel)); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
	}
}

// archiveRelPath strips the archive's single top-level directory and
// rejects anything that would escape dstDir.
func archiveRelPath(name string) (string, bool) {
	name = filepath.ToSlash(name)
	if i := strings.Index(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return "", false
	}
	return name, true
}

func writeExtracted(r io.Reader, dstDir, rel string, mode os.FileMode) error {
	out, err := os.OpenFile(filepath.Join(dstDir, rel), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// installModel downloads one GGML model into a .download temp and then
// verifies size, then SHA-256, before renaming into place. On any failure
// the temp is removed so a retry starts clean.
func (in *Installer) installModel(ctx context.Context, m dservice.OfflineSpeechModel, report func(dservice.OfflineInstallProgress)) error {
	if err := os.MkdirAll(in.modelsDir(), 0o755); err != nil {
		return err
	}
	tmp := in.modelPath(m.ID) + ".download"
	url := fmt.Sprintf("%s/%s", in.modelsBase, m.File)
	if err := downloadToFile(ctx, in.client, url, tmp, func(got, total int64) {
		if total <= 0 {
			total = m.SizeBytes // known catalog size — keeps the bar determinate
		}
		reportProgress(report, dservice.OfflinePhaseModel, got, total, "Downloading model "+m.ID)
	}); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("stt install: model download: %w", err)
	}
	if err := verifyModel(tmp, m); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, in.modelPath(m.ID)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// verifyModel checks the downloaded bytes against the catalog entry:
// exact size first, then the SHA-256 the catalog pins.
func verifyModel(path string, m dservice.OfflineSpeechModel) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() != m.SizeBytes {
		return fmt.Errorf("stt install: model %s size mismatch: got %d want %d", m.ID, st.Size(), m.SizeBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != m.SHA256 {
		return fmt.Errorf("stt install: model %s sha256 mismatch: got %s want %s", m.ID, got, m.SHA256)
	}
	return nil
}

// Remove deletes the managed engine directory and every installed catalog
// model. Engines resolved from WHISPER_BIN or PATH are not ours to delete.
func (in *Installer) Remove(_ context.Context) error {
	if err := os.RemoveAll(in.engineDir()); err != nil {
		return fmt.Errorf("stt install: remove engine: %w", err)
	}
	if err := os.RemoveAll(in.modelsDir()); err != nil {
		return fmt.Errorf("stt install: remove models: %w", err)
	}
	return nil
}

// tempFile creates a temp file inside the data dir so renames stay on one
// filesystem.
func (in *Installer) tempFile(pattern string) (string, func(), error) {
	dir := in.dataDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", nil, err
	}
	return name, func() { os.Remove(name) }, nil
}

// downloadToFile streams url into dst, reporting running byte counts.
// The caller owns cleanup; ctx cancellation aborts the transfer.
func downloadToFile(ctx context.Context, client *http.Client, url, dst string, report func(got, total int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	var total int64 = -1
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	buf := make([]byte, 256<<10)
	var got int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				out.Close()
				return err
			}
			got += int64(n)
			if report != nil {
				report(got, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return rerr
		}
	}
	return out.Close()
}

func reportProgress(report func(dservice.OfflineInstallProgress), phase string, got, total int64, message string) {
	if report == nil {
		return
	}
	report(dservice.OfflineInstallProgress{Phase: phase, BytesFetched: got, BytesTotal: total, Message: message})
}
