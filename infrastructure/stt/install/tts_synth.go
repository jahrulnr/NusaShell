package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// TTSSynthesizer reads text aloud with the installed piper voice — the
// OfflineSynthesizer port's adapter. It lives beside the installer so the
// <data>/piper venv and <data>/models/tts layout has one owner.
type TTSSynthesizer struct {
	dataDir string
	run     func(ctx context.Context, argv []string, stdinText string) (string, error)
}

// NewTTSSynthesizer builds the adapter over the same data directory the
// installer manages.
func NewTTSSynthesizer(dataDir string) *TTSSynthesizer {
	return &TTSSynthesizer{dataDir: dataDir, run: execCommand}
}

// Synthesize runs piper on req.Text with the named installed voice and
// writes the WAV to req.OutputPath, which must land as a RIFF file. The
// caller owns the output path — it creates and removes the file.
func (s *TTSSynthesizer) Synthesize(ctx context.Context, req dservice.OfflineSynthesisRequest) error {
	voice, ok := dservice.OfflineTTSVoiceByID(req.VoiceID)
	if !ok {
		return errors.New("unknown voice")
	}
	dir := ttsModelsDir(s.dataDir)
	if !voiceFilesExist(dir, voice.ID) {
		return errors.New("voice not installed")
	}
	piper := piperExecutable(piperVenvDir(s.dataDir))
	if _, err := s.run(ctx, []string{
		piper,
		"-m", filepath.Join(dir, voice.ID+".onnx"),
		"-c", filepath.Join(dir, voice.ID+".onnx.json"),
		"-f", req.OutputPath,
	}, req.Text); err != nil {
		// Readiness must not keep repeating an old pass after this.
		piperStart.Forget(piper)
		return fmt.Errorf("offline voice: %w", err)
	}
	ok, err := wavStartsWithRIFF(req.OutputPath)
	if err != nil {
		return fmt.Errorf("offline voice: %w", err)
	}
	if !ok {
		return errors.New("offline voice: output is not a WAV file")
	}
	return nil
}
