// Package whisper implements the offline transcription port by shelling
// out to the whisper.cpp whisper-cli binary. There is deliberately no
// CGO — the engine and GGML models are plain release artifacts sitting in
// the data directory.
//
// One whisper-cli process is launched per transcription request. The
// binary and model are re-resolved on every call, so an engine that
// disappears mid-session degrades to a per-call error instead of
// breaking the app, and the app starts with nothing installed.
package whisper

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// lookPath is the host lookup, centralized so a service started with a
// frozen PATH still sees tools a fresh login shell can reach.
var lookPath = system.LookPath

const (
	// defaultPrompt biases decoding toward NusaShell vocabulary.
	defaultPrompt = "NusaShell"

	// inferTimeout bounds one transcription. Tool audio is short; this is
	// a runaway guard, not a UX target.
	inferTimeout = 45 * time.Minute
)

// Engine carries only configuration. Binaries and models are plain
// files; nothing is loaded at construction time, so wiring can never
// fail at startup.
type Engine struct {
	bin      string // optional: absolute path or PATH name privileges over env/managed
	modelDir string // directory holding the GGML models
	prompt   string
	timeout  time.Duration
}

// New builds the engine. binaryPath may be empty (resolve via
// WHISPER_BIN / managed data-dir copy / PATH). modelsDir holds the
// downloaded GGML models.
func New(binaryPath, modelsDir string) *Engine {
	if strings.TrimSpace(modelsDir) == "" {
		modelsDir = "."
	}
	return &Engine{
		bin:      strings.TrimSpace(binaryPath),
		modelDir: modelsDir,
		prompt:   defaultPrompt,
		timeout:  inferTimeout,
	}
}

// SetPrompt overrides the initial_prompt bias (tests).
func (e *Engine) SetPrompt(p string) { e.prompt = p }

// setTimeout overrides the inference bound (tests).
func (e *Engine) setTimeout(d time.Duration) { e.timeout = d }

// Available reports whether the binary and a model are resolvable right
// now. Cheap (LookPath/Stat/Glob only — no process is spawned).
func (e *Engine) Available() bool {
	return e.UnavailableReason() == ""
}

// UnavailableReason names the first missing piece so the caller sees an
// actionable message: engine first, then model.
func (e *Engine) UnavailableReason() string {
	if _, err := e.lookupBinary(); err != nil {
		return err.Error()
	}
	if _, err := resolveModel(e.modelDir, ""); err != nil {
		return err.Error()
	}
	return ""
}

// lookupBinary resolves whisper-cli for the current platform with the
// instance override taking priority, then WHISPER_BIN, the managed
// one-click-install copy, and finally $PATH. Every step fails softly:
// an unset env var or a missing managed copy simply falls through.
func (e *Engine) lookupBinary() (string, error) {
	if e.bin != "" {
		return locateBinary(e.bin)
	}
	if env := strings.TrimSpace(os.Getenv("WHISPER_BIN")); env != "" {
		return locateBinary(env)
	}
	if managed := e.managedBinary(); managed != "" {
		return managed, nil
	}
	return locateBinary("whisper-cli")
}

// locateBinary accepts a name resolvable on PATH or an existing path.
func locateBinary(path string) (string, error) {
	if resolved, err := lookPath(path); err == nil {
		return resolved, nil
	}
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		return path, nil
	}
	return "", fmt.Errorf("whisper.cpp engine not found (%q) — set WHISPER_BIN, add whisper-cli to PATH, or install offline speech in Settings", path)
}

// managedBinary returns the one-click installer copy
// <data>/whisper/<goos>-<goarch>/whisper-cli[.exe], derived from
// modelDir = <data>/models/stt. When modelDir is not the managed layout
// the derived path simply doesn't exist and the caller falls through to
// PATH.
func (e *Engine) managedBinary() string {
	data := filepath.Dir(filepath.Dir(e.modelDir))
	name := "whisper-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(data, "whisper", runtime.GOOS+"-"+runtime.GOARCH, name)
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		return path
	}
	return ""
}

// resolveModel returns the GGML model path inside dir: fileName when
// given (with optional .bin suffix), otherwise the first ggml-*.bin. A
// fileName that is not a bare base name is refused — the model dir is
// the only place a managed model may come from.
func resolveModel(dir, fileName string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	if fileName != "" {
		if filepath.Base(fileName) != fileName {
			return "", fmt.Errorf("whisper: model %q must be a bare file name inside %s", fileName, dir)
		}
		path := fileName
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, fileName)
		}
		if !strings.HasSuffix(path, ".bin") {
			path += ".bin"
		}
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("whisper: model %q not installed in %s", fileName, dir)
		}
		return path, nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "ggml-*.bin"))
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("whisper: model not installed — no ggml-*.bin in %s (install offline speech in Settings)", dir)
	}
	return matches[0], nil
}
