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

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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

// startCheck asks whisper-cli for its help: that loads every library the
// program links, reads no model, and exits 0. It is shared by every lookup,
// so the installer, the status, and the per-call source rule agree.
var startCheck = &system.StartCheck{Args: []string{"--help"}, Timeout: 20 * time.Second}

// StartReason answers "" when the whisper-cli at path starts on this host,
// else one plain clause saying why it does not.
func StartReason(path string) string { return startCheck.Reason(path) }

// Engine carries only configuration. Binaries and models are plain
// files; nothing is loaded at construction time, so wiring can never
// fail at startup.
type Engine struct {
	bin      string // optional: absolute path or PATH name privileges over env/managed
	modelDir string // directory holding the GGML models
	prompt   string
	timeout  time.Duration
	lookPath func(string) (string, error)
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
		lookPath: lookPath,
	}
}

// SetPrompt overrides the initial_prompt bias (tests).
func (e *Engine) SetPrompt(p string) { e.prompt = p }

// SetLookPath replaces the host lookup, so the installer's tests can keep a
// system-wide whisper-cli out of theirs.
func (e *Engine) SetLookPath(look func(string) (string, error)) { e.lookPath = look }

// setTimeout overrides the inference bound (tests).
func (e *Engine) setTimeout(d time.Duration) { e.timeout = d }

// Engine is the whisper-cli a call would run right now, and why it cannot
// run when it does not start. A resolved path alone never counts.
func (e *Engine) Engine() dservice.OfflineEngine {
	path, err := e.lookupBinary()
	if err != nil {
		return dservice.OfflineEngine{}
	}
	return dservice.OfflineEngine{Path: path, Reason: StartReason(path)}
}

// Available reports whether a call on model ("" = the first installed one)
// would run now. reason is set only when the engine is there and cannot run.
func (e *Engine) Available(model string) (ok bool, reason string) {
	if _, err := resolveModel(e.modelDir, model); err != nil {
		return false, ""
	}
	engine := e.Engine()
	return engine.Usable(), engine.Reason
}

// lookupBinary resolves whisper-cli for the current platform with the
// instance override taking priority, then WHISPER_BIN, the managed
// one-click-install copy, and finally $PATH. Every step fails softly:
// an unset env var or a missing managed copy simply falls through.
func (e *Engine) lookupBinary() (string, error) {
	if e.bin != "" {
		return e.locateBinary(e.bin)
	}
	if env := strings.TrimSpace(os.Getenv("WHISPER_BIN")); env != "" {
		return e.locateBinary(env)
	}
	if managed := e.managedBinary(); managed != "" {
		return managed, nil
	}
	return e.locateBinary("whisper-cli")
}

// locateBinary accepts a name resolvable on PATH or an existing path.
func (e *Engine) locateBinary(path string) (string, error) {
	if resolved, err := e.lookPath(path); err == nil {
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
