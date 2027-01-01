// Offline text-to-speech: the piper1-gpl engine as a Python venv plus one
// voice file pair per install, into the same NusaShell data directory as
// the STT half.
//
// Layout:
//
//	<data>/piper/venv/                     Python environment with piper-tts
//	  bin/piper (Windows: Scripts\piper.exe)
//	<data>/models/tts/<voice>.onnx          voice model
//	<data>/models/tts/<voice>.onnx.json     voice config
//
// The engine is a PyPI wheel, not a binary: install finds a Python 3.11–3.13
// interpreter, creates the venv, installs the pinned wheel --no-deps after
// verifying size and SHA-256, then lets pip resolve onnxruntime and
// pathvalidate as binary wheels. Every downloaded file lands as a temp
// sibling, is verified — size, then SHA-256 — and only then renamed into
// place, same as the STT path.
package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	pypiBaseDefault = "https://pypi.org/pypi"
	// piperVoicesBase is the upstream directory the catalog's voices
	// download from; the voice file names are <ID>.onnx[.json].
	piperVoicesBase = "https://huggingface.co/rhasspy/piper-voices/resolve/main/id/id_ID/news_tts/medium"
)

// Sentinel failures the application layer maps to status codes.
var (
	// ErrTTSPlatformUnsupported reports a GOOS/GOARCH pair with no pinned
	// piper wheel — the install cannot run there.
	ErrTTSPlatformUnsupported = errors.New("platform not supported")
	// ErrTTSInstallRunning reports a second InstallVoice while one runs.
	ErrTTSInstallRunning = errors.New("install already running")
)

// execCommand is the production command runner: it feeds stdinText to the
// process, returns standard output, and reports a non-zero exit or a spawn
// failure as an error carrying stderr.
func execCommand(ctx context.Context, argv []string, stdinText string) (string, error) {
	env := system.LoginEnviron(os.Environ())
	resolved, err := system.LookPathInEnv(argv[0], env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, resolved, argv[1:]...)
	cmd.Env = env
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// venv explains a missing system package on standard output.
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), fmt.Errorf("%w: %s", err, detail)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

// InstallVoice downloads the piper engine (venv + pinned wheel + deps)
// when needed, then the voice's onnx and config, verifies each file's
// size and SHA-256 before it lands, and proves the engine speaks by
// synthesizing a short WAV. One install runs at a time; a second call
// fails with ErrTTSInstallRunning.
func (in *Installer) InstallVoice(ctx context.Context, voice dservice.OfflineVoice, report func(dservice.OfflineInstallProgress)) error {
	if !in.ttsInstalling.CompareAndSwap(false, true) {
		return ErrTTSInstallRunning
	}
	defer in.ttsInstalling.Store(false)

	fail := func(err error) error {
		reportProgress(report, dservice.OfflinePhaseFailed, 0, 0, err.Error())
		return err
	}

	wheel, ok := in.piperWheelFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return fail(ErrTTSPlatformUnsupported)
	}
	if err := in.installPiperEngine(ctx, wheel, report); err != nil {
		return fail(err)
	}
	for _, f := range []struct {
		suffix string
		size   int64
		sha    string
	}{
		{".onnx", voice.SizeBytes, voice.SHA256},
		{".onnx.json", voice.ConfigSizeBytes, voice.ConfigSHA256},
	} {
		if err := in.installVoiceFile(ctx, voice, f.suffix, f.size, f.sha, report); err != nil {
			return fail(err)
		}
	}
	if err := in.verifyVoice(ctx, voice, report); err != nil {
		return fail(err)
	}
	reportProgress(report, dservice.OfflinePhaseDone, 1, 1, "Offline voice ready")
	return nil
}

// installPiperEngine creates <data>/piper/venv with a supported
// interpreter, installs the pinned wheel --no-deps after verifying it,
// then lets pip resolve the runtime dependencies as binary wheels.
func (in *Installer) installPiperEngine(ctx context.Context, wheel dservice.OfflinePiperWheel, report func(dservice.OfflineInstallProgress)) (retErr error) {
	reportProgress(report, dservice.OfflinePhaseEngine, 0, 0, "Looking for Python "+dservice.PiperPythonMin+" to "+dservice.PiperPythonMax)
	pythonArgv, err := in.findPython(ctx)
	if err != nil {
		return err
	}

	// An environment that cannot run piper is rebuilt from nothing: its
	// Python may be gone, and venv keeps what it finds. One that fails
	// halfway is removed for the same reason, so what is on disk afterwards
	// is a piper that starts or none at all, and a retry begins clean. One
	// that works is updated in place.
	venvDir := piperVenvDir(in.dataDir)
	if !in.PiperEngine().Usable() {
		if err := os.RemoveAll(venvDir); err != nil {
			return fmt.Errorf("tts install: replace the old environment: %w", err)
		}
	}
	defer func() {
		if retErr == nil {
			return
		}
		piperStart.Forget(piperExecutable(venvDir))
		if !in.PiperEngine().Usable() {
			retErr = errors.Join(retErr, os.RemoveAll(venvDir))
		}
	}()
	reportProgress(report, dservice.OfflinePhaseEngine, 0, 0, "Creating Python environment")
	if _, err := in.run(ctx, append(append([]string{}, pythonArgv...), "-m", "venv", venvDir), ""); err != nil {
		return fmt.Errorf("tts install: venv: %w", err)
	}
	venvPy := piperVenvPython(venvDir)

	wheelURL, err := in.piperWheelURL(ctx, wheel)
	if err != nil {
		return err
	}
	wheelDir, err := os.MkdirTemp("", "piper-wheel-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(wheelDir)
	wheelPath := filepath.Join(wheelDir, wheel.File)
	if err := download.ToFile(ctx, in.client, wheelURL, wheelPath, func(got, total int64) {
		if total <= 0 {
			total = wheel.SizeBytes
		}
		reportProgress(report, dservice.OfflinePhaseEngine, got, total, "Downloading piper "+dservice.PiperVersion)
	}); err != nil {
		return fmt.Errorf("tts install: engine download: %w", err)
	}
	if err := verifyFile(wheelPath, wheel.SizeBytes, wheel.SHA256, wheel.File); err != nil {
		return err
	}

	reportProgress(report, dservice.OfflinePhaseEngine, 0, 0, "Installing piper "+dservice.PiperVersion)
	if _, err := in.run(ctx, []string{venvPy, "-m", "pip", "install", "--no-deps", wheelPath}, ""); err != nil {
		return fmt.Errorf("tts install: pip install piper: %w", err)
	}
	reportProgress(report, dservice.OfflinePhaseEngine, 0, 0, "Installing speech dependencies")
	if _, err := in.run(ctx, []string{venvPy, "-m", "pip", "install", "--only-binary=:all:", "onnxruntime>=1,<2", "pathvalidate>=3,<4"}, ""); err != nil {
		return fmt.Errorf("tts install: pip install dependencies: %w", err)
	}
	return nil
}

// pythonProbe is one interpreter candidate's --version outcome: the
// argv prefix that ran and the parsed "X.Y.Z" version.
type pythonProbe struct {
	argv    []string
	version string
}

// discoverPython runs --version on each candidate in the contract
// order — python3, python, and on Windows py -3 — and returns the
// probes that produced a parseable version, in order. Candidates that
// do not run or whose output does not parse are absent.
func (in *Installer) discoverPython(ctx context.Context) []pythonProbe {
	candidates := [][]string{{"python3"}, {"python"}}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, []string{"py", "-3"})
	}
	var probes []pythonProbe
	for _, c := range candidates {
		argv := append(append([]string{}, c...), "--version")
		out, err := in.run(ctx, argv, "")
		if err != nil {
			continue
		}
		version, ok := parsePythonVersion(out)
		if !ok {
			continue
		}
		probes = append(probes, pythonProbe{argv: c, version: version})
	}
	return probes
}

// DetectPython reports the first interpreter version the discovery
// order finds — supported or not — so status can show what the host
// offers. found is false when no candidate produced a parseable version.
func (in *Installer) DetectPython(ctx context.Context) (version string, found bool) {
	probes := in.discoverPython(ctx)
	if len(probes) == 0 {
		return "", false
	}
	return probes[0].version, true
}

// findPython discovers the first interpreter in the contract order whose
// --version reports a release inside [PiperPythonMin, PiperPythonMax] and
// that can build the environment: Debian and Ubuntu ship venv's pip half as a
// package of its own, and without it the install would fail halfway.
func (in *Installer) findPython(ctx context.Context) ([]string, error) {
	probes := in.discoverPython(ctx)
	var incomplete *pythonProbe
	for _, p := range probes {
		if !dservice.PiperPythonSupported(p.version) {
			continue
		}
		if _, err := in.run(ctx, append(append([]string{}, p.argv...), "-c", "import venv, ensurepip"), ""); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if incomplete == nil {
				incomplete = &p
			}
			continue
		}
		return p.argv, nil
	}
	if incomplete != nil {
		minor := strings.Join(strings.SplitN(incomplete.version, ".", 3)[:2], ".")
		return nil, fmt.Errorf("Offline voice found Python %s, but it cannot create an environment because its venv or pip module is missing. On Debian or Ubuntu, install python%s-venv, then try again.", incomplete.version, minor)
	}
	if len(probes) == 0 {
		return nil, fmt.Errorf("Offline voice needs Python %s to %s, which was not found. Install one and try again.", dservice.PiperPythonMin, dservice.PiperPythonMax)
	}
	return nil, fmt.Errorf("Offline voice needs Python %s to %s. Found Python %s. Install a supported version and try again.", dservice.PiperPythonMin, dservice.PiperPythonMax, probes[0].version)
}

// parsePythonVersion reads "Python X.Y.Z" from the first line of
// --version output and returns the version token.
func parsePythonVersion(out string) (string, bool) {
	line, _, _ := strings.Cut(out, "\n")
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "Python ") {
		return "", false
	}
	fields := strings.Fields(strings.TrimPrefix(line, "Python "))
	if len(fields) == 0 || fields[0][0] < '0' || fields[0][0] > '9' {
		return "", false
	}
	return fields[0], true
}

// piperWheelURL resolves the pinned wheel's download URL through the
// PyPI JSON API — the files.pythonhosted.org link is never hard-coded.
func (in *Installer) piperWheelURL(ctx context.Context, wheel dservice.OfflinePiperWheel) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.pypiBase+"/piper-tts/"+dservice.PiperVersion+"/json", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	resp, err := in.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("tts install: pypi lookup: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("tts install: pypi lookup: GET %s: %s", req.URL, resp.Status)
	}
	var meta struct {
		URLs []struct {
			Filename string `json:"filename"`
			URL      string `json:"url"`
		} `json:"urls"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", fmt.Errorf("tts install: pypi lookup: %w", err)
	}
	for _, f := range meta.URLs {
		if f.Filename == wheel.File {
			return f.URL, nil
		}
	}
	return "", fmt.Errorf("tts install: pypi has no file %q for piper-tts %s", wheel.File, dservice.PiperVersion)
}

// installVoiceFile downloads one voice file (<ID>.onnx or
// <ID>.onnx.json) to a .part sibling, verifies size then SHA-256, and
// renames it into <data>/models/tts/.
func (in *Installer) installVoiceFile(ctx context.Context, voice dservice.OfflineVoice, suffix string, sizeBytes int64, sha string, report func(dservice.OfflineInstallProgress)) error {
	dir := ttsModelsDir(in.dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, voice.ID+suffix)
	tmp := dst + ".part"
	url := in.voicesBase + "/" + voice.ID + suffix
	name := voice.ID + suffix
	if err := download.ToFile(ctx, in.client, url, tmp, func(got, total int64) {
		if total <= 0 {
			total = sizeBytes
		}
		reportProgress(report, dservice.OfflinePhaseModel, got, total, "Downloading voice "+name)
	}); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("tts install: voice download: %w", err)
	}
	if err := verifyFile(tmp, sizeBytes, sha, name); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// verifyVoice proves the installed engine speaks this voice: it runs
// piper on a short sentence and requires a WAV (RIFF magic) out. The
// temp file is deleted either way.
func (in *Installer) verifyVoice(ctx context.Context, voice dservice.OfflineVoice, report func(dservice.OfflineInstallProgress)) error {
	reportProgress(report, dservice.OfflinePhaseVerify, 0, 0, "Verifying voice "+voice.ID)
	if err := os.MkdirAll(in.dataDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(in.dataDir, "piper-verify-*.wav")
	if err != nil {
		return err
	}
	wavPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		os.Remove(wavPath)
		return err
	}
	os.Remove(wavPath) // piper creates the output itself
	defer os.Remove(wavPath)

	dir := ttsModelsDir(in.dataDir)
	if _, err := in.run(ctx, []string{
		piperExecutable(piperVenvDir(in.dataDir)),
		"-m", filepath.Join(dir, voice.ID+".onnx"),
		"-c", filepath.Join(dir, voice.ID+".onnx.json"),
		"-f", wavPath,
	}, "Selamat pagi.\n"); err != nil {
		return fmt.Errorf("tts install: verify: %w", err)
	}
	ok, err := wavStartsWithRIFF(wavPath)
	if err != nil {
		return fmt.Errorf("tts install: verify: %w", err)
	}
	if !ok {
		return errors.New("tts install: verify: output is not a WAV file")
	}
	return nil
}

// VoiceInstalled reports whether the voice's onnx and config are on
// disk in the managed location.
func (in *Installer) VoiceInstalled(voice dservice.OfflineVoice) bool {
	return voiceFilesExist(ttsModelsDir(in.dataDir), voice.ID)
}

// piperStart asks piper for its help, which imports the speech runtime and
// reads no voice: a moved environment, a Python that is gone, and a runtime
// library that does not load all fail here. The installer and the
// synthesizer share it.
var piperStart = &system.StartCheck{Args: []string{"--help"}, Timeout: 60 * time.Second}

// PiperEngine is the managed piper and whether it starts.
func (in *Installer) PiperEngine() dservice.OfflineEngine {
	if !in.PiperInstalled() {
		return dservice.OfflineEngine{}
	}
	path := piperExecutable(piperVenvDir(in.dataDir))
	return dservice.OfflineEngine{Path: path, Reason: piperStart.Reason(path)}
}

// PiperInstalled reports whether the managed venv's piper executable is
// on disk in the install location.
func (in *Installer) PiperInstalled() bool {
	p := piperExecutable(piperVenvDir(in.dataDir))
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// RemoveVoice deletes the whole TTS state: the <data>/piper venv and
// every catalog voice's files under <data>/models/tts. The voice
// argument is accepted for the caller's symmetry; removal is
// catalog-wide because the contract clears all TTS state.
func (in *Installer) RemoveVoice(_ dservice.OfflineVoice) error {
	if err := os.RemoveAll(filepath.Join(in.dataDir, "piper")); err != nil {
		return fmt.Errorf("tts install: remove engine: %w", err)
	}
	if err := os.RemoveAll(ttsModelsDir(in.dataDir)); err != nil {
		return fmt.Errorf("tts install: remove voices: %w", err)
	}
	return nil
}

// ttsModelsDir is the voice directory under the data dir — one layout
// owner for the installer and the synthesizer.
func ttsModelsDir(dataDir string) string { return filepath.Join(dataDir, "models", "tts") }

// voiceFilesExist reports whether <dir>/<id>.onnx and <id>.onnx.json are
// both on disk — the installed check VoiceInstalled and Synthesize share.
func voiceFilesExist(dir, id string) bool {
	for _, suffix := range []string{".onnx", ".onnx.json"} {
		if _, err := os.Stat(filepath.Join(dir, id+suffix)); err != nil {
			return false
		}
	}
	return true
}

// wavStartsWithRIFF reports whether path opens with the RIFF magic — the
// check a synthesized output must pass to count as a WAV. verifyVoice
// and Synthesize share it.
func wavStartsWithRIFF(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, err
	}
	return string(magic[:]) == "RIFF", nil
}

func piperVenvDir(dataDir string) string { return filepath.Join(dataDir, "piper", "venv") }

func piperVenvPython(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venvDir, "Scripts", "python.exe")
	}
	return filepath.Join(venvDir, "bin", "python")
}

func piperExecutable(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venvDir, "Scripts", "piper.exe")
	}
	return filepath.Join(venvDir, "bin", "piper")
}

// verifyFile checks downloaded bytes against a catalog pin: exact size
// first, then SHA-256 — the same contract verifyModel gives STT models.
func verifyFile(path string, sizeBytes int64, sha256Hex, what string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() != sizeBytes {
		return fmt.Errorf("tts install: %s size mismatch: got %d want %d", what, st.Size(), sizeBytes)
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
	if got := hex.EncodeToString(h.Sum(nil)); got != sha256Hex {
		return fmt.Errorf("tts install: %s sha256 mismatch: got %s want %s", what, got, sha256Hex)
	}
	return nil
}
